package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func request(handler http.Handler, method, path, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func TestWebBoundary(t *testing.T) {
	rootPath, root := fixture(t)
	makeFile(t, rootPath+"/private-name", 5)
	s := &server{root: root, key: "private-key", version: 1, tree: snapshotFor(t, root)}
	handler := s.handler()
	for _, c := range []struct {
		method, path, key string
		code              int
	}{
		{"GET", "/", "", 200},
		{"GET", "/app.js", "", 200},
		{"GET", "/private-name", s.key, 404},
		{"GET", "/api/status", "", 401},
		{"GET", "/api/view?id=0&v=1", "wrong", 401},
		{"GET", "/api/search?id=0&q=secret&v=1", "", 401},
		{"POST", "/api/rescan", "", 401},
		{"GET", "/api/rescan", s.key, 405},
		{"GET", "/api/view?id=0&v=99", s.key, 409},
		{"GET", "/api/view?id=-1&v=1", s.key, 400},
		{"GET", "/api/view?id=1&v=1", s.key, 400},
		{"GET", "/api/view?id=0&v=1&sort=size&locate=999", s.key, 400},
		{"GET", "/api/search?id=0&q=&v=1", s.key, 400},
		{"GET", "/api/view?id=0&v=1&restore=..%2F..", s.key, 200},
	} {
		w := request(handler, c.method, c.path, c.key)
		if w.Code != c.code {
			t.Errorf("%s %s got %d, want %d", c.method, c.path, w.Code, c.code)
		}
		if strings.Contains(w.Body.String(), s.key) || (c.key != s.key && strings.Contains(w.Body.String(), rootPath)) {
			t.Fatal("unexpected private data")
		}
	}
}

func TestSearchLocateAndPagination(t *testing.T) {
	path, root := fixture(t)
	if err := root.Mkdir("nested", 0700); err != nil {
		t.Fatal(err)
	}
	makeFile(t, path+"/outside", 10000)
	for i := 0; i < 250; i++ {
		makeFile(t, fmt.Sprintf("%s/nested/test%03d", path, i), int64(i))
	}
	makeFile(t, path+"/nested/特殊 <>& file", 0)
	s := &server{root: root, key: "test", version: 1, tree: snapshotFor(t, root)}
	h := s.handler()
	fetch := func(q string, dst any) {
		t.Helper()
		w := request(h, "GET", q+"&v=1&metric=apparent", s.key)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
	var list struct {
		Crumbs, Nodes, List []item
		Page                int
	}
	fetch("/api/view?id=0&restore=nested/missing", &list)
	if len(list.Crumbs) != 2 || list.Crumbs[1].Name != "nested" {
		t.Fatal("failed to restore closest ancestor")
	}
	id := list.Crumbs[1].ID
	var matches struct {
		Count   int
		Matches []item
	}
	fetch(fmt.Sprintf("/api/search?id=%d&largest=1", id), &matches)
	if matches.Count != 251 || len(matches.Matches) != 50 || matches.Matches[0].Name != "test249" {
		t.Fatal("invalid largest files")
	}
	fetch("/api/search?id=0&q="+url.QueryEscape("特殊 <>& FILE"), &matches)
	if matches.Count != 1 || matches.Matches[0].Parent != id || matches.Matches[0].Path != path+"/nested/特殊 <>& file" {
		t.Fatal("invalid search result")
	}
	fetch(fmt.Sprintf("/api/view?id=%d&sort=size&locate=%d", id, matches.Matches[0].ID), &list)
	if list.Page != 2 || len(list.List) != 51 || list.List[50].ID != matches.Matches[0].ID {
		t.Fatal("failed to locate result")
	}
}

func TestRescan(t *testing.T) {
	path, root := fixture(t)
	s := &server{root: root, key: "test", version: 1, tree: snapshotFor(t, root)}
	h := s.handler()
	makeFile(t, path+"/new", 1000)
	if w := request(h, "POST", "/api/rescan", s.key); w.Code != 202 {
		t.Fatal(w.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var state struct{ Version, Count int }
		w := request(h, "GET", "/api/status", s.key)
		if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		if state.Version == 2 && state.Count == 2 {
			if w := request(h, "GET", "/api/view?id=0&v=1", s.key); w.Code != 409 {
				t.Fatal("stale ID accepted")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("scan did not finish")
}

func TestAbsoluteLifetime(t *testing.T) {
	_, root := fixture(t)
	s := server{root: root, key: "test-key", deadline: time.Now().Add(6 * time.Hour)}
	h := s.handler()
	checkStatus := func() {
		t.Helper()
		w := request(h, "GET", "/api/status", s.key)
		var got struct {
			ExpiresAt     int64
			RemainingMs   int64
			TokenRequired bool
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !got.TokenRequired || got.ExpiresAt != s.deadline.UnixMilli() || got.RemainingMs <= 0 || got.RemainingMs > (6*time.Hour).Milliseconds() {
			t.Fatalf("unexpected metadata: %+v", got)
		}
	}
	checkStatus()
	until := s.deadline
	w := request(h, "POST", "/api/rescan", s.key)
	if w.Code != http.StatusAccepted {
		t.Fatal(w.Code)
	}
	checkStatus()
	if !s.deadline.Equal(until) {
		t.Fatal("rescan extended service lifetime")
	}
}

func TestExpiredRequests(t *testing.T) {
	s := server{key: "test-key", deadline: time.Now().Add(-time.Second)}
	h := s.handler()
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/status"}, {"GET", "/api/view?id=0&v=1"}, {"GET", "/api/search?id=0&q=test&v=1"}, {"POST", "/api/rescan"},
	} {
		if w := request(h, tc.method, tc.path, s.key); w.Code != http.StatusGone {
			t.Errorf("expired %s got %d", tc.path, w.Code)
		}
	}
}

func TestTimedServerClosesListener(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := server{key: "test-key", deadline: time.Now().Add(80 * time.Millisecond)}
	done := make(chan error, 1)
	go func() { done <- s.serve(ln) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		if time.Now().Before(s.deadline) {
			t.Fatal("exited early")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server outlived deadline")
	}
	reopened, err := net.Listen("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	reopened.Close()
}
