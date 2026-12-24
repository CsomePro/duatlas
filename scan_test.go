package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fixture(t *testing.T) (string, *os.Root) {
	t.Helper()
	path := t.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return path, root
}

func snapshotFor(t *testing.T, root *os.Root) *snapshot {
	t.Helper()
	p := &progress{started: time.Now()}
	tree, err := scan(root, false, p, 4)
	if err != nil {
		t.Fatal(err)
	}
	if count, _ := p.frame(false); tree.errors != 0 || count != len(tree.entries) {
		t.Fatalf("scan failed: %v", tree.issues)
	}
	return tree
}

func makeFile(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

func TestScanAccounting(t *testing.T) {
	path, root := fixture(t)
	sub := filepath.Join(path, "子目录")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	makeFile(t, filepath.Join(path, "sparse"), 1<<32)
	if err := os.WriteFile(filepath.Join(sub, "original"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(sub, "original"), filepath.Join(path, "second")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("..", filepath.Join(sub, "loop")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	makeFile(t, filepath.Join(outside, "secret"), 1234)
	if err := os.Symlink(outside, filepath.Join(path, "outside")); err != nil {
		t.Fatal(err)
	}
	tree := snapshotFor(t, root)
	top := tree.entries[0]
	if top.dirs != 1 || top.files != 5 || top.apparent != (1<<32)+4+2+int64(len(outside)) {
		t.Fatalf("unexpected totals: %+v", top)
	}
	var disk int64
	for _, p := range []string{path, sub, sub + "/original", sub + "/loop", path + "/outside", path + "/sparse"} {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		disk += fi.Sys().(*syscall.Stat_t).Blocks * 512
	}
	if top.disk != disk {
		t.Errorf("disk = %d, want %d", top.disk, disk)
	}
	duplicates := 0
	for i, n := range tree.entries {
		if n.id != i || n.name == "secret" {
			t.Fatalf("invalid index at %d: %+v", i, n)
		}
		if n.kind == "hardlink" {
			duplicates++
		}
		if n.kind == "dir" {
			for _, child := range tree.entries[i+1 : i+1+n.files+n.dirs] {
				if !strings.HasPrefix(child.path(), n.path()+"/") {
					t.Errorf("invalid subtree for %s", n.path())
				}
			}
		}
	}
	if duplicates != 1 {
		t.Errorf("got %d duplicate links", duplicates)
	}
}

func TestPreviewBoundAndTotals(t *testing.T) {
	n := &entry{kind: "dir"}
	for i := 0; i < 4000; i++ {
		child := &entry{id: i + 1, parent: n, name: fmt.Sprint(i), disk: int64(4000 - i), apparent: int64(i)}
		n.children = append(n.children, child)
		n.disk += child.disk
		n.apparent += child.apparent
	}
	for _, logical := range []bool{false, true} {
		items := preview(n, logical, 3, 2000)
		if len(items) != 101 || items[100].Count != 3900 || items[100].Kind != "more" {
			t.Fatal("unexpected preview grouping")
		}
		var disk, apparent int64
		for _, i := range items {
			disk += i.Disk
			apparent += i.Apparent
		}
		if n.disk != disk || n.apparent != apparent {
			t.Fatal("preview lost bytes")
		}
		if (logical && items[0].ID != 4000) || (!logical && items[0].ID != 1) {
			t.Fatal("wrong sort")
		}
	}
	if n.children[0].id != 1 {
		t.Error("preview mutated snapshot")
	}
}
