package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type watchStatus struct {
	Watch, Scanning                       bool
	Count, Version, Revision, WatchedDirs int
	WatchWarning                          string
	ExpiresAt                             int64
}

func watchRequest(t *testing.T, h http.Handler, path string, out any) {
	t.Helper()
	w := request(h, "GET", "/api/"+path, "test")
	if w.Code != 200 {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

func waitWatch(t *testing.T, h http.Handler, ok func(watchStatus) bool) watchStatus {
	t.Helper()
	var got watchStatus
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		got = watchStatus{}
		watchRequest(t, h, "status", &got)
		if got.Watch && !got.Scanning && ok(got) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("watch did not converge: %+v", got)
	return got
}

func startWatching(t *testing.T, root *os.Root) (*server, http.Handler) {
	t.Helper()
	s := &server{root: root, watch: true, workers: 4, key: "test", deadline: time.Now().Add(time.Hour)}
	s.start()
	t.Cleanup(func() {
		s.mu.Lock()
		s.monitor.close()
		s.monitor = nil
		s.mu.Unlock()
	})
	h := s.handler()
	got := waitWatch(t, h, func(v watchStatus) bool { return v.Version == 1 })
	if got.WatchWarning != "" || got.WatchedDirs == 0 {
		t.Fatalf("watch unavailable: %+v", got)
	}
	return s, h
}

func TestWatchIncremental(t *testing.T) {
	path, root := fixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(root.Mkdir("logs", 0700))
	must(root.Mkdir("archive", 0700))
	f, err := root.Create("logs/app.log")
	must(err)
	defer f.Close()
	s, h := startWatching(t, root)
	if w := request(h, "GET", "/api/status?wait=1&v=1&rev=0", ""); w.Code != 401 {
		t.Fatal("watch bypassed authorization")
	}
	var revision int
	check := func(dirs int) {
		t.Helper()
		got := waitWatch(t, h, func(v watchStatus) bool { return v.Revision > revision && v.WatchedDirs == dirs })
		if got.Version != 1 || got.ExpiresAt != s.deadline.UnixMilli() {
			t.Fatalf("unexpected rescan or renewed deadline: %+v", got)
		}
		revision = got.Revision
		fresh := snapshotFor(t, root)
		s.mu.RLock()
		defer s.mu.RUnlock()
		live := s.tree
		if got.Count != len(fresh.entries) {
			t.Fatalf("count=%d want %d", got.Count, len(fresh.entries))
		}
		expected := make(map[string]*entry)
		for _, n := range fresh.entries {
			expected[n.path()] = n
		}
		for i, n := range live.entries {
			if n == nil {
				continue
			}
			want := expected[n.path()]
			if want == nil || n.id != i || n.apparent != want.apparent || n.disk != want.disk ||
				n.kind != want.kind || n.files != want.files || n.dirs != want.dirs {
				t.Fatalf("bad incremental entry %s: %+v vs %+v", n.path(), n, want)
			}
			delete(expected, n.path())
		}
		if len(expected) != 0 {
			t.Fatalf("missing entries %v", expected)
		}
	}
	// A waiting browser must wake on IN_MODIFY, before the writer closes.
	reply := make(chan string, 1)
	go func() {
		reply <- request(h, "GET", "/api/status?wait=1&v=1&rev=0", "test").Body.String()
	}()
	for range 50 {
		_, err = f.WriteString(strings.Repeat("a", 100))
		must(err)
	}
	select {
	case body := <-reply:
		var v watchStatus
		must(json.Unmarshal([]byte(body), &v))
		if v.Revision != 1 || v.Version != 1 {
			t.Fatalf("unexpected wakeup: %s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change notification")
	}
	check(3)
	must(f.Truncate(111))
	check(3)
	must(os.Rename(path+"/logs/app.log", path+"/archive/moved"))
	check(3)
	must(os.MkdirAll(filepath.Join(path, "logs/new/sub"), 0700))
	makeFile(t, path+"/logs/new/sub/test", 123456)
	check(5)
	must(os.Rename(path+"/logs/new", path+"/archive/nested"))
	check(5)
	makeFile(t, path+"/archive/nested/sub/test", 123)
	check(5)
	var view struct{ Crumbs []item }
	watchRequest(t, h, "view?v=1&id=0&restore=archive", &view)
	var result struct {
		Count   int
		Matches []item
	}
	id := view.Crumbs[1].ID
	watchRequest(t, h, fmt.Sprintf("search?v=1&id=%d&largest=1&metric=apparent", id), &result)
	if result.Count != 2 || result.Matches[0].Name != "test" || result.Matches[0].Branch <= 0 {
		t.Fatal("invalid search after move")
	}
	must(os.RemoveAll(path + "/archive/nested"))
	must(root.Remove("archive/moved"))
	must(os.Symlink(t.TempDir(), path+"/archive/outside"))
	check(3)
	if w := request(h, "GET", fmt.Sprintf("/api/view?v=1&id=%d", result.Matches[0].Branch), "test"); w.Code != 400 {
		t.Fatal("deleted directory ID reused")
	}
}

func TestWatchOverflowRescan(t *testing.T) {
	path, root := fixture(t)
	s, h := startWatching(t, root)
	s.mu.RLock()
	w := s.monitor
	s.mu.RUnlock()
	var msg [syscall.SizeofInotifyEvent]byte
	binary.NativeEndian.PutUint32(msg[4:], syscall.IN_Q_OVERFLOW)
	w.record(msg[:])
	makeFile(t, path+"/after", 123)
	v := waitWatch(t, h, func(v watchStatus) bool { return v.Version == 2 && v.Count == 2 })
	if v.ExpiresAt != s.deadline.UnixMilli() {
		t.Fatal("recovery extended the session")
	}
	select {
	case <-w.stop:
	default:
		t.Fatal("old watcher not closed")
	}
	makeFile(t, path+"/still-watching", 234)
	waitWatch(t, h, func(v watchStatus) bool { return v.Version == 2 && v.Count == 3 })
}

func TestWatchLimits(t *testing.T) {
	_, root := fixture(t)
	s, h := startWatching(t, root)
	s.mu.RLock()
	w := s.monitor
	s.mu.RUnlock()
	w.warn(syscall.ENOSPC)
	waitWatch(t, h, func(v watchStatus) bool { return strings.Contains(v.WatchWarning, "max_user_watches") })
	if !s.start() {
		t.Fatal("manual retry failed")
	}
	waitWatch(t, h, func(v watchStatus) bool { return v.Version == 2 && v.WatchWarning == "" })
}

func TestWatchHardlinks(t *testing.T) {
	path, root := fixture(t)
	makeFile(t, path+"/data", 45)
	if err := os.Link(path+"/data", path+"/alias"); err != nil {
		t.Fatal(err)
	}
	s, h := startWatching(t, root)
	s.mu.RLock()
	var alias string
	for _, n := range s.tree.entries {
		if n.kind == "hardlink" {
			alias = n.name
		}
	}
	s.mu.RUnlock()
	makeFile(t, path+"/"+alias, 1234)
	waitWatch(t, h, func(v watchStatus) bool { return v.Revision > 0 && v.Version == 1 })
	var got struct{ Crumbs []item }
	watchRequest(t, h, "view?v=1&id=0", &got)
	if got.Crumbs[0].Apparent != 1234 {
		t.Fatal("hardlink counted incorrectly")
	}
	if err := root.Remove(alias); err != nil {
		t.Fatal(err)
	}
	waitWatch(t, h, func(v watchStatus) bool { return v.Version == 2 && v.Count == 2 })
}
