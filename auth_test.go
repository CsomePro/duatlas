package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Exercise the real Unix-socket transport without requiring a tailnet in CI.
func mockDaemon(t *testing.T, backend, who string) localAPI {
	t.Helper()
	socket := t.TempDir() + "/daemon.sock"
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "local-tailscaled.sock" || r.Method != "GET" {
			t.Errorf("unexpected local API request")
		}
		switch r.URL.Path {
		case "/localapi/v0/status":
			if r.URL.Query().Get("peers") != "false" {
				t.Error("unexpected peer enumeration")
			}
			fmt.Fprint(w, backend)
		case "/localapi/v0/whois":
			if r.URL.Query().Get("addr") != "100.64.0.2:54555" {
				t.Errorf("incorrect whois address")
			}
			if who == "" {
				http.Error(w, "unknown node", 404)
				return
			}
			fmt.Fprint(w, who)
		default:
			http.NotFound(w, r)
		}
	})
	srv := http.Server{Handler: handler}
	go srv.Serve(ln)
	api := newLocalAPI(socket)
	t.Cleanup(func() { api.client.CloseIdleConnections(); srv.Close() })
	return api
}

const daemonStatus = `{"BackendState":"Running","Self":{"UserID":12,"DNSName":"storage.sample.ts.net.","TailscaleIPs":["100.64.0.1"]},"CurrentTailnet":{"MagicDNSEnabled":true}}`
const ownerPeer = `{"Node":{"User":12,"Addresses":["100.64.0.2/32"]},"UserProfile":{"ID":12,"LoginName":"alex@example.com"}}`

func TestTailnetIdentity(t *testing.T) {
	_, root := fixture(t)
	for _, tc := range []struct {
		name, who, allow, presented, host, origin string
		code                                      int
	}{
		{name: "same user", who: ownerPeer, presented: "secret", code: 200},
		{name: "wrong key", who: ownerPeer, presented: "wrong", code: 401},
		{name: "identity denied even with correct key", who: ownerPeer, allow: "other@example.com", presented: "secret", code: 403},
		{name: "other user", who: strings.ReplaceAll(ownerPeer, "12", "99"), code: 403},
		{name: "explicit account", who: strings.ReplaceAll(ownerPeer, "12", "99"), allow: "test@example.com, Alex@example.com", host: "storage.sample.ts.net", presented: "secret", code: 200},
		{name: "tagged peer", who: strings.Replace(ownerPeer, `"User":12`, `"User":12,"Tags":["tag:db"]`, 1), allow: "alex@example.com", code: 403},
		{name: "routed subnet", who: strings.Replace(ownerPeer, "100.64.0.2/32", "100.64.0.0/16", 1), code: 403},
		{name: "wrong ip", who: strings.Replace(ownerPeer, "100.64.0.2", "100.64.0.3", 1), code: 403},
		{name: "daemon failure", code: 403},
		{name: "malformed", who: "{", code: 403},
		{name: "empty response", who: "{}", code: 403},
		{name: "missing required token", who: ownerPeer, code: 401},
		{name: "both factors", who: ownerPeer, presented: "secret", host: "100.64.0.1", code: 200},
		{name: "unrelated host", who: ownerPeer, host: "somewhere.example.org", code: 403},
		{name: "bad origin", who: ownerPeer, origin: "http://other.example.org", code: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tail, err := discoverTailnet(mockDaemon(t, daemonStatus, tc.who), tc.allow)
			if err != nil {
				t.Fatal(err)
			}
			s := server{root: root, tail: tail, key: "secret"}
			req := httptest.NewRequest("GET", "/api/status", nil)
			host := tc.host
			if host == "" {
				host = "storage"
			}
			req.Host = host + ":8788"
			req.RemoteAddr = "100.64.0.2:54555"
			req.Header.Set("X-DuAtlas", "1")
			req.Header.Set("X-Forwarded-For", "100.64.0.3")
			req.Header.Set("Tailscale-User-Login", "other@example.com")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.presented != "" {
				req.Header.Set("Authorization", "Bearer "+tc.presented)
			}
			out := httptest.NewRecorder()
			s.handler().ServeHTTP(out, req)
			if out.Code != tc.code {
				t.Fatalf("got %d, want %d", out.Code, tc.code)
			}
			if tc.code != 200 && strings.Contains(out.Body.String(), root.Name()) {
				t.Error("disclosed path")
			}
		})
	}
}

func TestDenyUnsafeConfiguration(t *testing.T) {
	tagged := strings.Replace(daemonStatus, `"UserID":12`, `"UserID":12,"Tags":["tag:server"]`, 1)
	for _, status := range []string{tagged, strings.Replace(daemonStatus, "Running", "Stopped", 1), `{"BackendState":"Running"}`} {
		if _, err := discoverTailnet(mockDaemon(t, status, ownerPeer), ""); err == nil {
			t.Error("invalid daemon state accepted")
		}
	}
	api := mockDaemon(t, tagged, ownerPeer)
	for _, allow := range []string{"*", "tag:db", " ", "alex@example.com,"} {
		if _, err := discoverTailnet(api, allow); err == nil {
			t.Error("unsafe account list accepted")
		}
	}
	tail, err := discoverTailnet(api, "alex@example.com")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "http://storage:8788/api/rescan", nil)
	req.RemoteAddr = "100.64.0.2:54555"
	if tail.permits(req) {
		t.Error("cross-site form allowed")
	}
	req.Header.Set("X-DuAtlas", "1")
	req.RemoteAddr = "100.64.0.1:54555"
	if tail.permits(req) {
		t.Error("local user inherited server identity")
	}
	if w := request((&server{}).handler(), "GET", "/api/status", ""); w.Code != 403 {
		t.Fatal("missing authentication allowed")
	}
}

func TestTokenFile(t *testing.T) {
	token := strings.Repeat("test", 8)
	path := t.TempDir() + "/token"
	for _, c := range []struct {
		raw  string
		mode os.FileMode
		ok   bool
	}{
		{token + "\n", 0600, true}, {token + "\r\n", 0400, true}, {token, 0644, false}, {"short", 0600, false}, {token + "\n" + token, 0600, false}, {strings.Repeat("x", 1100), 0600, false},
	} {
		if err := os.Chmod(path, 0600); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(c.raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, c.mode); err != nil {
			t.Fatal(err)
		}
		got, err := readToken(path)
		if (err == nil) != c.ok || (c.ok && got != token) {
			t.Error("incorrect token file handling")
		}
	}
}
