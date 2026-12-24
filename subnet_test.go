package main

import (
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestDiscoverSubnet(t *testing.T) {
	for _, tc := range []struct {
		cidr, addr string
		port       int
		ok         bool
	}{
		{"127.0.0.0/8", "", 8788, true},
		{"127.0.0.1/8", "127.0.0.1:9090", 9090, true},
		{"127.0.0.1/32", "127.0.0.1:0", 0, true},
		{"127.0.0.0/33", "", 0, false},
		{"127.0.0.1", "", 0, false},
		{"0.0.0.0/0", "", 0, false},
		{"::/0", "", 0, false},
		{"127.0.0.0/8", "0.0.0.0:8788", 0, false},
		{"127.0.0.0/8", "192.168.0.12:8788", 0, false},
		{"127.0.0.0/8", "localhost:8788", 0, false},
		{"224.0.0.0/4", "", 0, false},
	} {
		n, port, err := discoverSubnet(tc.cidr, tc.addr, 8788)
		if tc.ok != (err == nil) {
			t.Errorf("%q %q: %v", tc.cidr, tc.addr, err)
			continue
		}
		if tc.ok && (port != tc.port || n.ip.String() != "127.0.0.1" || n.device == "" || !n.prefix.Contains(n.ip)) {
			t.Errorf("wrong binding: %+v port %d", n, port)
		}
	}
}

func TestSubnetAccess(t *testing.T) {
	_, root := fixture(t)
	network := &subnet{prefix: netip.MustParsePrefix("100.64.0.0/10"), ip: netip.MustParseAddr("100.64.0.1")}
	s := server{root: root, network: network, key: "correct"}
	h := s.handler()
	for _, tc := range []struct {
		name, remote, path, host, origin, key string
		code                                  int
	}{
		{name: "inside", remote: "100.127.255.254:56", key: "correct", code: 200},
		{name: "below", remote: "100.63.255.255:56", code: 403},
		{name: "above", remote: "100.128.0.0:56", code: 403},
		{name: "invalid", remote: "missing", code: 403},
		{name: "static outside", remote: "192.168.1.22:56", path: "/", code: 403},
		{name: "static inside", remote: "100.64.0.2:56", path: "/", code: 200},
		{name: "foreign host", remote: "100.64.0.2:56", host: "outside.example", code: 403},
		{name: "cross-site", remote: "100.64.0.2:56", origin: "http://outside.example", code: 403},
		{name: "missing token", remote: "100.64.0.2:56", code: 401},
		{name: "invalid token", remote: "100.64.0.2:56", key: "wrong", code: 401},
		{name: "token does not bypass subnet", remote: "10.0.0.3:56", key: "correct", code: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.path
			if path == "" {
				path = "/api/status"
			}
			req := httptest.NewRequest("GET", path, nil)
			req.RemoteAddr = tc.remote
			req.Host = "100.64.0.1:8788"
			if tc.host != "" {
				req.Host = tc.host
			}
			req.Header.Set("X-DuAtlas", "1")
			req.Header.Set("X-Forwarded-For", "100.64.0.2")
			req.Header.Set("X-Real-IP", "100.64.0.2")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.key != "" {
				req.Header.Set("Authorization", "Bearer "+tc.key)
			}
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			if out.Code != tc.code {
				t.Fatalf("got %d, want %d", out.Code, tc.code)
			}
			if tc.code != 200 && strings.Contains(out.Body.String(), root.Name()) {
				t.Fatal("exposed path")
			}
		})
	}
}

func TestSubnetIPv6(t *testing.T) {
	n := subnet{prefix: netip.MustParsePrefix("fd00:1::/64"), ip: netip.MustParseAddr("fd00:1::10")}
	r := httptest.NewRequest("GET", "http://[fd00:1::10]:8788/", nil)
	r.RemoteAddr = "[fd00:1::2]:4567"
	if !n.permits(r) {
		t.Fatal("IPv6 peer rejected")
	}
	r.RemoteAddr = "[fd00:2::2]:4567"
	if n.permits(r) {
		t.Fatal("outside IPv6 peer allowed")
	}
}
