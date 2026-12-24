package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
)

// A CIDR selects a local address and also limits the source address of each
// request. No Tailscale daemon or proxy-supplied identity is involved.
type subnet struct {
	prefix netip.Prefix
	ip     netip.Addr
	device string
}

func discoverSubnet(cidr, addr string, port int) (*subnet, int, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || prefix.Addr().Is4In6() || prefix.Bits() == 0 {
		return nil, 0, fmt.Errorf("请指定有效的 IPv4 或 IPv6 网段（不接受 /0），例如 -cidr 100.64.0.0/10")
	}
	var selected netip.Addr
	if addr != "" {
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || !prefix.Contains(ap.Addr()) || ap.Addr().IsUnspecified() {
			return nil, 0, fmt.Errorf("-addr 必须是 %s 内的具体本机 IP 和端口", prefix.Masked())
		}
		selected, port = ap.Addr(), int(ap.Port())
	}
	devices, err := net.Interfaces()
	if err != nil {
		return nil, 0, err
	}
	var matches []subnet
	for _, dev := range devices {
		if dev.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := dev.Addrs()
		if err != nil {
			return nil, 0, err
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := p.Addr()
			if !prefix.Contains(ip) || (selected.IsValid() && selected != ip) {
				continue
			}
			if !ip.IsGlobalUnicast() && !ip.IsLoopback() && !(ip.Is4() && ip.IsLinkLocalUnicast()) {
				continue
			}
			matches = append(matches, subnet{prefix.Masked(), ip, dev.Name})
		}
	}
	switch len(matches) {
	case 0:
		return nil, 0, fmt.Errorf("没有启用的网卡匹配 %s，请检查 -cidr 和 -addr", prefix.Masked())
	case 1:
		return &matches[0], port, nil
	default:
		return nil, 0, fmt.Errorf("网段 %s 匹配多个本机地址，请缩小网段或指定 -addr IP:端口", prefix.Masked())
	}
}

// Linux otherwise accepts connections to the selected IP via other devices.
func listenOnDevice(device string, ip netip.Addr, port int) (net.Listener, error) {
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("-port 需要 0 到 65535 之间的整数")
	}
	cfg := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var bindErr error
			if err := c.Control(func(fd uintptr) {
				bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, device)
			}); err != nil {
				return err
			}
			return bindErr
		},
	}
	network := "tcp4"
	if ip.Is6() {
		network = "tcp6"
	}
	return cfg.Listen(context.Background(), network, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
}

func (n *subnet) permits(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !n.prefix.Contains(peer.Addr().Unmap()) {
		return false
	}
	// An IP literal prevents hostile DNS names from rebinding to this server.
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	return err == nil && ip == n.ip
}
