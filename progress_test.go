package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLivePreviewBoundary(t *testing.T) {
	_, root := fixture(t)
	p := &progress{started: time.Now()}
	top := &entry{name: root.Name(), kind: "dir", disk: 4096}
	p.begin(top)
	s := &server{root: root, key: "private-key", job: p}
	h := s.handler()
	const url = "/api/status?preview=1"
	if w := request(h, "GET", url, ""); w.Code != 401 || strings.Contains(w.Body.String(), root.Name()) {
		t.Fatal("unauthenticated preview")
	}
	if w := request(h, "GET", "/api/status", s.key); strings.Contains(w.Body.String(), `"live"`) {
		t.Fatal("ordinary status included the tree")
	}
	sub := &entry{name: "sub", kind: "dir", disk: 4096, parent: top}
	p.publish(top, []*entry{sub})
	read := func() liveFrame {
		t.Helper()
		var v struct {
			Scanning       bool
			Version, Count int
			Live           liveFrame
		}
		w := request(h, "GET", url, s.key)
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		if !v.Scanning || v.Version != 0 || v.Count != v.Live.Dirs+v.Live.Files+1 {
			t.Fatalf("invalid live status: %+v", v)
		}
		return v.Live
	}
	before := read()
	p.publish(sub, []*entry{{name: "new", kind: "file", disk: 8192, apparent: 7000, parent: sub}})
	after := read()
	if before.Disk != 8192 || after.Disk != 16384 || after.Apparent != 7000 ||
		after.Files != 1 || after.Dirs != 1 || after.Path != sub.path() || after.Nodes[0].Children[0].Name != "new" {
		t.Fatalf("unexpected change: %+v -> %+v", before, after)
	}
	if w := request(h, "GET", "/api/view?v=0&id=0", s.key); w.Code != 409 {
		t.Fatal("incomplete tree exposed as a browseable snapshot")
	}
}

func TestGrowingDirectoryEntersLivePreview(t *testing.T) {
	p := new(progress)
	root := &entry{kind: "dir"}
	p.begin(root)
	var dirs []*entry
	for i := 0; i < 4*liveWidth; i++ {
		dirs = append(dirs, &entry{name: fmt.Sprint(i), kind: "dir", disk: int64(i + 1), parent: root})
	}
	p.publish(root, dirs)
	_, before := p.frame(true)
	for i, d := range dirs {
		children := make([]*entry, 80)
		for j := range children {
			children[j] = &entry{parent: d, kind: "file", disk: int64(len(dirs) - i), apparent: int64(j)}
		}
		p.publish(d, children)
	}
	_, after := p.frame(true)
	if before.Nodes[0].Name != dirs[len(dirs)-1].name || after.Nodes[0].Name != "0" {
		t.Fatal("the live leaders did not follow the changing sizes")
	}
	var tiles int
	var check func([]liveTile, int)
	check = func(nodes []liveTile, depth int) {
		if depth > liveDepth && len(nodes) > 0 {
			t.Fatal("too many levels")
		}
		tiles += len(nodes)
		for _, n := range nodes {
			check(n.Children, depth+1)
		}
	}
	check(after.Nodes, 1)
	if tiles > liveBudget || len(after.Nodes) != liveWidth+1 || after.Nodes[liveWidth].Count != len(dirs)-liveWidth {
		t.Fatalf("preview exceeded its budget: %d tiles", tiles)
	}
	var disk, apparent int64
	for i, n := range after.Nodes {
		if i < liveWidth && n.Name != fmt.Sprint(i) {
			t.Fatalf("unexpected top item %d: %s", i, n.Name)
		}
		disk += n.Disk
		apparent += n.Apparent
	}
	if disk != root.disk || apparent != root.apparent {
		t.Fatal("folding lost bytes")
	}
}

func TestConcurrentScanAndPreview(t *testing.T) {
	path, root := fixture(t)
	for i := range batchSize*3 + 1 {
		makeFile(t, fmt.Sprintf("%s/f-%d", path, i), int64(i+1))
	}
	for i := range 12 {
		dir := fmt.Sprintf("%s/d-%d", path, i)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(path+"/f-0", dir+"/hardlink"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("..", dir+"/up"); err != nil {
			t.Fatal(err)
		}
		makeFile(t, dir+"/plain", 123)
	}
	serial, err := scan(root, false, &progress{started: time.Now()}, 1)
	if err != nil {
		t.Fatal(err)
	}
	p := &progress{started: time.Now()}
	finished := make(chan struct{})
	var parallel *snapshot
	go func() {
		parallel, err = scan(root, false, p, 8)
		close(finished)
	}()
	lastCount := 0
	lastDisk := int64(0)
	for {
		n, f := p.frame(true)
		if n < lastCount || f.Disk < lastDisk || (n != 0 && n != 1+f.Files+f.Dirs) {
			t.Fatalf("inconsistent frame: %d items, %d bytes", n, f.Disk)
		}
		lastCount, lastDisk = n, f.Disk
		select {
		case <-finished:
			if err != nil {
				t.Fatal(err)
			}
			a, b := serial.entries[0], parallel.entries[0]
			count, final := p.frame(true)
			if parallel.errors != 0 || a.disk != b.disk || a.apparent != b.apparent || a.files != b.files ||
				a.dirs != b.dirs || b.dirs != 12 || b.files != batchSize*3+1+12*3 ||
				count != len(parallel.entries) || final.Disk != b.disk || final.Apparent != b.apparent {
				t.Fatal("serial, parallel and live totals differ")
			}
			for i, node := range parallel.entries {
				if node.id != i || !slices.IsSortedFunc(node.children, bySize(false)) {
					t.Fatal("broken final index")
				}
				for _, desc := range parallel.entries[i+1 : i+1+node.files+node.dirs] {
					if !strings.HasPrefix(desc.path(), node.path()+"/") {
						t.Fatal("non-contiguous subtree")
					}
				}
			}
			return
		case <-time.After(100 * time.Microsecond):
		}
	}
}

func BenchmarkScan(b *testing.B) {
	path := os.Getenv("DUATLAS_BENCH_ROOT")
	if path == "" {
		b.Skip("set DUATLAS_BENCH_ROOT to a test directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		b.Fatal(err)
	}
	defer root.Close()
	for _, workers := range []int{1, 4, 8, 16} {
		b.Run(fmt.Sprintf("workers-%d", workers), func(b *testing.B) {
			for b.Loop() {
				tree, err := scan(root, false, &progress{started: time.Now()}, workers)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(len(tree.entries)), "entries/op")
			}
		})
	}
}
