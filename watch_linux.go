package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const (
	watchInterval = 250 * time.Millisecond
	maxPending    = 32768
	watchMask     = syscall.IN_ONLYDIR | syscall.IN_CREATE | syscall.IN_DELETE |
		syscall.IN_MOVED_FROM | syscall.IN_MOVED_TO | syscall.IN_MODIFY |
		syscall.IN_ATTRIB | syscall.IN_CLOSE_WRITE | syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF
)

type eventKey struct {
	wd   int
	name string
}

type dirWatch struct {
	wd     int
	key    inode
	blocks int64
}

// Each scan owns its own inotify instance. Events are drained and coalesced
// even while the initial enumeration (or a new subtree scan) is running.
type watcher struct {
	file    *os.File
	stop    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	pending map[eventKey]uint32
	lost    bool
	warning string
	byWD    map[int]*entry
	dirs    map[*entry]dirWatch
	linked  map[*entry]*entry
}

func newWatcher() *watcher {
	w := &watcher{stop: make(chan struct{}), pending: make(map[eventKey]uint32),
		byWD: make(map[int]*entry), dirs: make(map[*entry]dirWatch), linked: make(map[*entry]*entry)}
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		w.warn(err)
		return w
	}
	w.file = os.NewFile(uintptr(fd), "inotify")
	go w.read()
	return w
}

func (w *watcher) close() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		close(w.stop)
		if w.file != nil {
			w.file.Close()
		}
	})
}

func (w *watcher) warn(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.warning != "" {
		return
	}
	w.warning = "无法完整监听目录，60 秒后重新扫描。" + err.Error()
	if errors.Is(err, syscall.ENOSPC) {
		w.warning = "inotify 监听数量达到上限，60 秒后重新扫描。请检查 fs.inotify.max_user_watches。"
	}
	log.Print(w.warning)
}

func (w *watcher) state() (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.byWD), w.warning
}

// Register the actual directory descriptor before the first readdir. This
// avoids reopening a pathname which could have been swapped for a symlink.
func (w *watcher) attach(fd int, n *entry) {
	if _, warning := w.state(); warning != "" {
		return
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		w.warn(err)
		return
	}
	raw, err := w.file.SyscallConn()
	if err != nil {
		w.warn(err)
		return
	}
	var wd int
	var addErr error
	err = raw.Control(func(infd uintptr) {
		wd, addErr = syscall.InotifyAddWatch(int(infd), "/proc/self/fd/"+strconv.Itoa(fd), watchMask)
	})
	if err == nil {
		err = addErr
	}
	if err != nil {
		w.warn(err)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.byWD[wd] != nil {
		w.lost = true
		return
	}
	w.byWD[wd] = n
	w.dirs[n] = dirWatch{wd, inode{st.Dev, st.Ino}, n.disk}
}

func (w *watcher) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := w.file.Read(buf)
		if err != nil {
			if !errors.Is(err, os.ErrClosed) {
				w.warn(err)
			}
			return
		}
		w.record(buf[:n])
	}
}

func (w *watcher) record(buf []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(buf) > 0 && !w.lost {
		if len(buf) < syscall.SizeofInotifyEvent {
			w.lost = true
			return
		}
		mask := binary.NativeEndian.Uint32(buf[4:])
		end := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(buf[12:]))
		if mask&(syscall.IN_Q_OVERFLOW|syscall.IN_UNMOUNT) != 0 || end > len(buf) {
			w.lost = true
			return
		}
		name := string(bytes.TrimRight(buf[syscall.SizeofInotifyEvent:end], "\x00"))
		key := eventKey{int(int32(binary.NativeEndian.Uint32(buf))), name}
		w.pending[key] |= mask
		if len(w.pending) > maxPending {
			w.lost = true
		}
		buf = buf[end:]
	}
}

func (w *watcher) take() (map[eventKey]uint32, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	batch := w.pending
	if len(batch) > 0 {
		w.pending = make(map[eventKey]uint32)
	}
	return batch, w.lost
}

// Only one loop writes each finished tree. Filesystem access happens before
// the short commit under the server lock. A rescan retires this generation.
func (w *watcher) run(s *server, t *snapshot) {
	ticker := time.NewTicker(watchInterval)
	defer ticker.Stop()
	var retry time.Time
	for {
		select {
		case <-w.stop:
			return
		case now := <-ticker.C:
			if _, warning := w.state(); warning != "" {
				if retry.IsZero() {
					retry = now.Add(time.Minute)
					s.notifyWatch(w)
				}
				if now.Before(retry) {
					continue
				}
				s.resync(w, "重新尝试建立目录监听")
				return
			}
			batch, lost := w.take()
			if lost {
				s.resync(w, "文件事件队列溢出或监听失效")
				return
			}
			if len(batch) == 0 {
				continue
			}
			changes, err := w.prepare(s, batch)
			if err != nil {
				s.resync(w, err.Error())
				return
			}
			s.mu.Lock()
			if s.monitor != w || s.tree != t {
				s.mu.Unlock()
				return
			}
			if changes.apply(t) {
				s.revision++
				// Bound the ID table on servers which rotate or create many files.
				if root := t.entries[0]; len(t.entries) > 2*(root.files+root.dirs+1)+maxPending {
					t.entries = make([]*entry, 0, root.files+root.dirs+1)
					t.insert(root)
					s.version++
					s.revision = 0
				}
				s.updated = time.Now()
				s.signal()
			}
			s.mu.Unlock()
		}
	}
}

func (s *server) notifyWatch(w *watcher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.monitor == w {
		s.signal()
	}
}

func (s *server) resync(w *watcher, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.monitor != w || s.job != nil {
		return
	}
	// Avoid back-to-back full scans on very busy filesystems.
	if delay := 5*time.Second - time.Since(s.lastRecovery); delay > 0 {
		w.mu.Lock()
		w.warning = "短时间内文件变化较多，正在等待重新校验。"
		w.mu.Unlock()
		s.signal()
		time.AfterFunc(delay, func() { s.resync(w, reason) })
		return
	}
	s.lastRecovery = time.Now()
	log.Printf("正在重新校验扫描结果 (%s)", reason)
	s.startLocked()
}

var errCheck = errors.New("目录结构或硬链接关系发生变化")
