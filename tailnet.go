package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// The local daemon is the only source of Tailscale identities. Use the
// status-without-peers and WhoIs endpoints over its Unix socket.
type localAPI struct{ client *http.Client }

func newLocalAPI(socket string) localAPI {
	return localAPI{&http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
			IdleConnTimeout: 30 * time.Second,
		},
	}}
}

func (a localAPI) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/"+path, nil)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tailscaled: %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst)
}

type tailnet struct {
	api    localAPI
	ip     netip.Addr
	dns    string
	owner  uint64
	logins map[string]bool
}

func discoverTailnet(api localAPI, allow string) (*tailnet, error) {
	var status struct {
		BackendState   string
		CurrentTailnet struct{ MagicDNSEnabled bool }
		Self           struct {
			UserID       uint64
			DNSName      string
			TailscaleIPs []netip.Addr
			Tags         []string
		}
	}
	if err := api.get(context.Background(), "status?peers=false", &status); err != nil {
		return nil, fmt.Errorf("无法连接本机 tailscaled，请检查服务和 Unix 套接字: %w", err)
	}
	if status.BackendState != "Running" {
		return nil, errors.New("Tailscale 尚未连接，请检查 tailscale status")
	}
	t := &tailnet{api: api, owner: status.Self.UserID}
	for _, ip := range status.Self.TailscaleIPs {
		if ip.Is4() && ip.IsGlobalUnicast() {
			t.ip = ip
			break
		}
	}
	if !t.ip.IsValid() {
		return nil, errors.New("当前节点没有 Tailscale IPv4 地址")
	}
	if status.CurrentTailnet.MagicDNSEnabled {
		t.dns = strings.TrimSuffix(strings.ToLower(status.Self.DNSName), ".")
	}
	if allow == "" {
		if t.owner == 0 || len(status.Self.Tags) > 0 {
			return nil, errors.New("此节点没有个人所有者，请用 -allow 指定 Tailscale 登录名")
		}
	} else {
		t.logins = make(map[string]bool)
		for _, login := range strings.Split(allow, ",") {
			login = strings.ToLower(strings.TrimSpace(login))
			if login == "" || strings.ContainsAny(login, "*? \t\r\n") || strings.HasPrefix(login, "tag:") {
				return nil, errors.New("-allow 需要逗号分隔的完整 Tailscale 个人登录名")
			}
			t.logins[login] = true
		}
	}
	return t, nil
}

func (t *tailnet) listen(port int) (net.Listener, error) {
	dev, err := net.InterfaceByName("tailscale0")
	if err != nil {
		return nil, errors.New("找不到 tailscale0，-tailnet 需要 Linux 内核网络模式")
	}
	addrs, err := dev.Addrs()
	if err != nil {
		return nil, err
	}
	found := false
	for _, a := range addrs {
		if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr() == t.ip {
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("tailscale0 上找不到 tailscaled 报告的 IPv4 地址")
	}
	return listenOnDevice(dev.Name, t.ip, port)
}

func (t *tailnet) validHost(authority string) bool {
	host, _, err := net.SplitHostPort(authority)
	if err != nil {
		host = authority
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	short, _, _ := strings.Cut(t.dns, ".")
	return host == t.ip.String() || (host != "" && (host == t.dns || host == short))
}

func (t *tailnet) permits(r *http.Request) bool {
	// Reject DNS rebinding and require a non-simple, same-origin API request.
	if !t.validHost(r.Host) || !sameOriginAPI(r) {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Is4() || peer.Addr() == t.ip {
		return false
	}
	var who struct {
		Node struct {
			User      uint64
			Tags      []string
			Addresses []netip.Prefix
			Expired   bool
		}
		UserProfile struct {
			ID        uint64
			LoginName string
		}
	}
	// Ignore proxy and identity headers. A routed subnet is not a node identity.
	if err := t.api.get(r.Context(), "whois?addr="+url.QueryEscape(peer.String()), &who); err != nil {
		return false
	}
	u, n := who.UserProfile, who.Node
	if n.Expired || len(n.Tags) != 0 || u.ID == 0 || u.ID != n.User || u.LoginName == "" {
		return false
	}
	for _, prefix := range n.Addresses {
		if prefix.IsSingleIP() && prefix.Addr() == peer.Addr() {
			if t.logins != nil {
				return t.logins[strings.ToLower(u.LoginName)]
			}
			return u.ID == t.owner
		}
	}
	return false
}
