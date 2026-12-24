package main

import (
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
)

//go:embed web
var assets embed.FS

type server struct {
	root         *os.Root
	host, key    string
	deadline     time.Time
	tail         *tailnet
	network      *subnet
	cross        bool
	workers      int
	watch        bool
	monitor      *watcher
	revision     int
	updated      time.Time
	lastRecovery time.Time
	changed      chan struct{}
	mu           sync.RWMutex
	tree         *snapshot
	job          *progress
	version      int
	lastError    string
}

func (s *server) start() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		return false
	}
	s.startLocked()
	return true
}

// signal wakes authenticated status requests waiting for the next change.
func (s *server) signal() {
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
}

func (s *server) startLocked() {
	if s.watch {
		s.monitor.close()
		s.monitor = newWatcher()
	}
	s.signal()
	p := &progress{started: time.Now(), monitor: s.monitor}
	s.job, s.lastError = p, ""
	go func() {
		tree, err := scan(s.root, s.cross, p, s.workers)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.job = nil
		s.signal()
		if err != nil {
			p.monitor.close()
			s.monitor = nil
			s.lastError = err.Error()
			return
		}
		s.tree = tree
		s.version++
		s.revision = 0
		s.updated = time.Time{}
		if p.monitor != nil && s.monitor == p.monitor {
			go p.monitor.run(s, tree)
		}
	}()
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.RLock()
	if s.watch && s.job == nil && s.monitor != nil && q.Get("wait") == "1" &&
		q.Get("v") == strconv.Itoa(s.version) && q.Get("rev") == strconv.Itoa(s.revision) {
		change := s.changed
		s.mu.RUnlock()
		select {
		case <-r.Context().Done():
			return
		case <-change:
		case <-time.After(5 * time.Second):
		}
		s.mu.RLock()
	}
	result := map[string]any{
		"version": s.version, "host": s.host, "root": s.root.Name(), "scanning": s.job != nil,
		"error": s.lastError, "workers": s.workers, "cross": s.cross, "tailnet": s.tail != nil, "tokenRequired": true,
	}
	if s.watch {
		result["watch"], result["revision"] = true, s.revision
		if s.monitor != nil {
			result["watchedDirs"], result["watchWarning"] = s.monitor.state()
		}
		if !s.updated.IsZero() {
			result["updated"] = s.updated.UnixMilli()
		}
	}
	if !s.deadline.IsZero() {
		result["remainingMs"] = max(0, time.Until(s.deadline).Milliseconds())
		result["expiresAt"] = s.deadline.UnixMilli()
	}
	if s.network != nil {
		result["cidr"] = s.network.prefix.String()
	}
	if t := s.tree; t != nil && s.job == nil {
		result["count"], result["elapsed"], result["finished"] = 1+t.entries[0].files+t.entries[0].dirs, t.elapsed, t.finished.Unix()
		result["errors"], result["issues"], result["skipped"] = t.errors, t.issues, t.skipped
	}
	p := s.job
	s.mu.RUnlock()
	if p != nil {
		preview := r.URL.Query().Get("preview") == "1"
		count, frame := p.frame(preview)
		result["count"], result["elapsed"] = count, time.Since(p.started).Milliseconds()
		if preview {
			result["live"] = frame
		}
	}
	send(w, result)
}

func send(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(data)
}

func (s *server) handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/status", s.status)
	api.HandleFunc("GET /api/view", s.readTree(view))
	api.HandleFunc("GET /api/search", s.readTree(search))
	api.HandleFunc("POST /api/rescan", func(w http.ResponseWriter, r *http.Request) {
		if !s.start() {
			http.Error(w, "scan in progress", 409)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux := http.NewServeMux()
	mux.Handle("/api/", s.authorize(api))
	static, _ := fs.Sub(assets, "web")
	mux.Handle("/", http.FileServerFS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		if !s.deadline.IsZero() && !time.Now().Before(s.deadline) {
			http.Error(w, "session expired", http.StatusGone)
			return
		}
		if s.network != nil && !s.network.permits(r) {
			http.Error(w, "network access denied", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Stop the process on a fixed deadline, even during a scan or an active request.
// A normal return also keeps systemd Restart=on-failure from renewing the session.
func (s *server) serve(listener net.Listener) error {
	httpServer := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	timer := time.AfterFunc(time.Until(s.deadline), func() { httpServer.Close() })
	defer timer.Stop()
	err := httpServer.Serve(listener)
	s.mu.Lock()
	s.monitor.close()
	s.monitor = nil
	s.mu.Unlock()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	log.SetFlags(0)
	addr := flag.String("addr", "", "监听 IP:端口，普通模式默认 127.0.0.1:8787")
	cidr := flag.String("cidr", "", "仅允许指定网段内持有密钥的设备访问，例如 100.64.0.0/10")
	tailMode := flag.Bool("tailnet", false, "仅监听 tailscale0，默认只允许同一 Tailscale 账号的其他设备")
	port := flag.Int("port", 8788, "-cidr 或 -tailnet 的端口，0 表示自动分配")
	allow := flag.String("allow", "", "Tailnet 个人登录名白名单，多个用逗号隔开，替换默认的同账号规则")
	tokenFile := flag.String("token-file", "", "从私有文件读取固定密钥，替代每次启动生成的随机密钥")
	timeout := flag.Duration("timeout", 6*time.Hour, "从启动到自动退出的时长，例如 30m、2h 或 1h30m")
	workers := flag.Int("workers", min(8, runtime.GOMAXPROCS(0)), "并发扫描数，范围 1 到 64")
	watch := flag.Bool("watch", false, "持续监听文件变化，每 250 毫秒合并更新")
	cross := flag.Bool("cross-fs", false, "允许跨文件系统扫描")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "用法: duatlas [选项] [扫描目录]  (默认当前目录)")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *workers < 1 || *workers > 64 {
		log.Fatal("-workers 必须在 1 到 64 之间")
	}
	if *timeout <= 0 {
		log.Fatal("-timeout 必须大于 0，例如 30m 或 6h")
	}
	deadline := time.Now().Add(*timeout)
	flag.Visit(func(f *flag.Flag) {
		if *tailMode && (f.Name == "addr" || f.Name == "cidr") {
			log.Fatalf("-tailnet 不能与 -%s 同用", f.Name)
		}
		if f.Name == "port" && ((!*tailMode && *cidr == "") || *addr != "") {
			log.Fatal("-port 需配合 -tailnet 或 -cidr 使用，不能与 -addr 同用")
		}
		if !*tailMode && f.Name == "allow" {
			log.Fatalf("-%s 需要 -tailnet", f.Name)
		}
		if f.Value.String() == "" {
			log.Fatalf("-%s 不能为空", f.Name)
		}
	})
	if flag.NArg() > 1 {
		flag.Usage()
		os.Exit(2)
	}
	path, err := filepath.Abs(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		log.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		log.Fatal(err)
	}
	if !fi.IsDir() {
		log.Fatalf("请指定目录: %s", path)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		log.Fatal(err)
	}
	defer root.Close()

	host, _ := os.Hostname()
	s := &server{root: root, host: host, cross: *cross, watch: *watch, workers: *workers, deadline: deadline}
	if *tokenFile == "" {
		s.key = rand.Text()
	} else {
		s.key, err = readToken(*tokenFile)
		if err != nil {
			log.Fatal(err)
		}
	}
	var listener net.Listener
	if *tailMode {
		s.tail, err = discoverTailnet(newLocalAPI("/var/run/tailscale/tailscaled.sock"), *allow)
		if err != nil {
			log.Fatal(err)
		}
		listener, err = s.tail.listen(*port)
	} else if *cidr != "" {
		var bindPort int
		s.network, bindPort, err = discoverSubnet(*cidr, *addr, *port)
		if err != nil {
			log.Fatal(err)
		}
		listener, err = listenOnDevice(s.network.device, s.network.ip, bindPort)
	} else {
		if *addr == "" {
			*addr = "127.0.0.1:8787"
		}
		listener, err = net.Listen("tcp", *addr)
	}
	if err != nil {
		log.Fatal(err)
	}
	if s.tail == nil && !listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		log.Print("警告: 正在使用非回环地址，HTTP 未加密。请仅在可信网络内使用。")
	}
	s.start()
	fmt.Printf("DuAtlas · 只读扫描 %q\n", path)
	if s.network != nil {
		fmt.Printf("允许来源 %s · 监听网卡 %s\n", s.network.prefix, s.network.device)
	}
	if s.watch {
		fmt.Println("实时监听已启用 · inotify · 每 250 毫秒合并更新")
	}
	fmt.Printf("自动退出时间 %s\n", s.deadline.Format("2006-01-02 15:04:05 MST"))
	fragment := ""
	if *tokenFile == "" {
		fragment = "#" + s.key
		fmt.Println("请使用以下带密钥的完整链接，重启后密钥会更新")
	} else {
		fmt.Println("请在页面输入密钥文件中的访问密钥")
	}
	if s.tail != nil {
		if s.tail.logins == nil {
			fmt.Println("Tailnet · 仅限同一账号的其他设备")
		} else {
			fmt.Printf("Tailnet · 仅限指定的 %d 个账号\n", len(s.tail.logins))
		}
		if s.tail.dns != "" {
			fmt.Printf("MagicDNS  http://%s:%d/%s\n", s.tail.dns, listener.Addr().(*net.TCPAddr).Port, fragment)
		}
	}
	fmt.Printf("http://%s/%s\n", listener.Addr(), fragment)
	if err := s.serve(listener); err != nil {
		log.Fatal(err)
	}
	log.Print("已达到运行时限，服务已关闭")
}
