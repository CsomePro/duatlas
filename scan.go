package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A full scan assigns preorder IDs. Subsequent watch updates preserve IDs
// and leave deleted slots empty until the next full scan.
type entry struct {
	name                     string
	parent                   *entry
	children                 []*entry
	disk, apparent, modified int64
	id, files, dirs          int
	kind                     string
}

func (e *entry) size(logical bool) int64 {
	if logical {
		return e.apparent
	}
	return e.disk
}

func (e *entry) path() string {
	parts := []string{}
	for n := e; n != nil; n = n.parent {
		parts = append(parts, n.name)
	}
	slices.Reverse(parts)
	return filepath.Join(parts...)
}

type snapshot struct {
	entries  []*entry
	skipped  int
	errors   int
	issues   []string
	finished time.Time
	elapsed  int64
}

type inode struct{ dev, ino uint64 }

type scanner struct {
	mu    sync.Mutex
	slots chan struct{}
	*snapshot
	progress *progress
	seen     map[inode]*entry
	cross    bool
	dev      uint64
}

func scan(root *os.Root, cross bool, p *progress, workers int) (*snapshot, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return scanOpened(dir, root.Name(), cross, p, workers)
}

func scanOpened(dir *os.File, name string, cross bool, p *progress, workers int) (*snapshot, error) {
	info, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	s := scanner{
		snapshot: &snapshot{}, slots: make(chan struct{}, max(0, workers-1)),
		progress: p, cross: cross, seen: make(map[inode]*entry), dev: st.Dev,
	}
	top := s.add(nil, name, st)
	p.begin(top)
	s.walk(dir, top)
	p.detach()
	s.entries = make([]*entry, 0, top.dirs+top.files+1)
	s.index(top)
	s.finished = time.Now()
	s.elapsed = s.finished.Sub(p.started).Milliseconds()
	return s.snapshot, nil
}

func (s *scanner) issue(n *entry, name string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errors++
	if len(s.issues) < 20 {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		s.issues = append(s.issues, filepath.Join(n.path(), name)+" — "+err.Error())
	}
}

func makeEntry(parent *entry, name string, st *syscall.Stat_t) *entry {
	mode := st.Mode & syscall.S_IFMT
	e := &entry{name: name, parent: parent, modified: st.Mtim.Sec,
		disk: st.Blocks * 512, apparent: st.Size, kind: "file"}
	switch {
	case mode == syscall.S_IFDIR:
		e.kind = "dir"
		e.apparent = 0 // Directory metadata contributes only to allocated space.
	case mode == syscall.S_IFLNK:
		e.kind = "link"
	case mode != syscall.S_IFREG:
		e.kind = "special"
		e.apparent = 0
	}
	return e
}

func (s *scanner) add(parent *entry, name string, st *syscall.Stat_t) *entry {
	mode := st.Mode & syscall.S_IFMT
	if !s.cross && s.dev != st.Dev {
		s.mu.Lock()
		s.skipped++
		s.mu.Unlock()
		return nil
	}
	e := makeEntry(parent, name, st)
	// Also guard against repeated directories through bind mounts.
	if mode == syscall.S_IFDIR || st.Nlink > 1 {
		s.mu.Lock()
		defer s.mu.Unlock()
		key := inode{st.Dev, st.Ino}
		owner, duplicate := s.seen[key]
		if duplicate {
			if mode == syscall.S_IFDIR {
				s.skipped++
				return nil
			}
			e.disk, e.apparent, e.kind = 0, 0, "hardlink"
		}
		if !duplicate {
			owner = e
			s.seen[key] = e
		}
		if w := s.progress.monitor; w != nil && e.kind != "dir" {
			w.mu.Lock()
			w.linked[e] = owner
			w.mu.Unlock()
		}
	}
	return e
}

// Run work inline when all slots are busy. A worker never waits for a
// slot while holding a directory descriptor or another slot.
func (s *scanner) run(wg *sync.WaitGroup, work func()) {
	select {
	case s.slots <- struct{}{}:
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-s.slots }()
			work()
		}()
	default:
		work()
	}
}

const batchSize = 256
const dirFlags = syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_RDONLY | syscall.O_CLOEXEC

func (s *scanner) walk(f *os.File, n *entry) {
	fd := int(f.Fd())
	if w := s.progress.monitor; w != nil {
		w.attach(fd, n)
	}
	var batches sync.WaitGroup
	for {
		names, readErr := f.Readdirnames(batchSize)
		if len(names) == batchSize {
			s.run(&batches, func() { s.batch(fd, n, names) })
		} else if len(names) > 0 {
			s.batch(fd, n, names)
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				s.issue(n, "", readErr)
			}
			break
		}
	}
	batches.Wait()
}

func (s *scanner) batch(fd int, n *entry, names []string) {
	batch := make([]*entry, 0, len(names))
	// A batch on a remote filesystem can take seconds. Publish partial
	// results there while still taking the lock only once for fast batches.
	published, last := 0, time.Now()
	for _, name := range names {
		var st syscall.Stat_t
		if err := lstatAt(fd, name, &st); err != nil {
			s.issue(n, name, err)
			continue
		}
		if s.cross && n.parent == nil && n.name == "/" && st.Mode&syscall.S_IFMT == syscall.S_IFDIR && (name == "proc" || name == "sys" || name == "dev") {
			s.mu.Lock()
			s.skipped++
			s.mu.Unlock()
			continue
		}
		if child := s.add(n, name, &st); child != nil {
			batch = append(batch, child)
		}
		if len(batch) > published && time.Since(last) >= 100*time.Millisecond {
			s.progress.publish(n, batch[published:])
			published, last = len(batch), time.Now()
		}
	}
	if published < len(batch) {
		s.progress.publish(n, batch[published:])
	}
	var children sync.WaitGroup
	for _, child := range batch {
		if child.kind != "dir" {
			continue
		}
		s.run(&children, func() {
			// Each name is one component returned by Readdirnames. Refuse
			// symlinks even if a directory is replaced between stat and open.
			subfd, err := syscall.Openat(fd, child.name, dirFlags, 0)
			if err != nil {
				s.issue(n, child.name, err)
				return
			}
			sub := os.NewFile(uintptr(subfd), child.name)
			defer sub.Close()
			s.walk(sub, child)
		})
	}
	children.Wait()
}

// Assign contiguous preorder IDs only after all workers have finished.
// No temporary ID from a live frame can be mistaken for a snapshot ID.
func (s *snapshot) index(n *entry) {
	n.id = len(s.entries)
	s.entries = append(s.entries, n)
	slices.SortFunc(n.children, bySize(false))
	for _, child := range n.children {
		s.index(child)
	}
}

func bySize(logical bool) func(a, b *entry) int {
	return func(a, b *entry) int {
		if a.size(logical) > b.size(logical) {
			return -1
		}
		if a.size(logical) < b.size(logical) {
			return 1
		}
		return strings.Compare(a.name, b.name)
	}
}
