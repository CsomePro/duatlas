package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

type edit struct {
	parent, old, next *entry
}

type dirEdit struct {
	node            *entry
	delta, modified int64
}

type updates struct {
	files []edit
	dirs  []dirEdit
}

const structural = syscall.IN_CREATE | syscall.IN_MOVED_FROM | syscall.IN_MOVED_TO | syscall.IN_DELETE

// Moves may be split across reads. Reconcile both names against the actual
// filesystem instead of relying on the order or pairing of rename cookies.
func (w *watcher) dirtyNames(batch map[eventKey]uint32) map[*entry]map[string]uint32 {
	dirty := make(map[*entry]map[string]uint32)
	for k, mask := range batch {
		parent := w.byWD[k.wd]
		if parent == nil {
			continue
		} // A watch retired by the previous batch.
		name := k.name
		if name == "" && mask&(syscall.IN_IGNORED|syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF) != 0 {
			if parent.parent == nil {
				w.warn(errors.New("扫描根目录已被移动或删除，请重新启动并选择目录"))
				return nil
			}
			name, parent = parent.name, parent.parent
			mask |= syscall.IN_DELETE
		}
		if dirty[parent] == nil {
			dirty[parent] = make(map[string]uint32)
		}
		if name != "" {
			dirty[parent][name] |= mask
		}
	}
	// Descendants of a replaced directory are covered by its new scan.
	for d := range dirty {
		for n := d; n.parent != nil; n = n.parent {
			if dirty[n.parent][n.name]&structural != 0 {
				delete(dirty, d)
				break
			}
		}
	}
	return dirty
}

func openWatched(root *os.Root, n *entry, info dirWatch) (*os.File, syscall.Stat_t, error) {
	var st syscall.Stat_t
	rel, err := filepath.Rel(root.Name(), n.path())
	if err != nil {
		return nil, st, err
	}
	dir, err := root.OpenFile(rel, dirFlags, 0)
	if err != nil {
		return nil, st, err
	}
	err = syscall.Fstat(int(dir.Fd()), &st)
	if err != nil || info.key != (inode{st.Dev, st.Ino}) {
		dir.Close()
		return nil, st, errCheck
	}
	return dir, st, nil
}

func (w *watcher) prepare(s *server, batch map[eventKey]uint32) (updates, error) {
	var u updates
	dirty := w.dirtyNames(batch)
	for parent, names := range dirty {
		if err := w.inspect(s, parent, names, &u); err != nil {
			return u, err
		}
	}
	// Retire all old watches before adding any moved-in subtrees. The same
	// inode would otherwise receive the same inotify watch descriptor.
	for _, e := range u.files {
		if e.old != nil && e.old.kind == "dir" {
			if err := w.retire(e.old); err != nil {
				return u, err
			}
		}
	}
	for i, e := range u.files {
		if e.next == nil || e.next.kind != "dir" {
			continue
		}
		n, err := w.subtree(s, e.parent, e.next.name)
		if err != nil {
			return u, err
		}
		u.files[i].next = n
	}
	return u, nil
}

func (w *watcher) inspect(s *server, parent *entry, names map[string]uint32, u *updates) error {
	info := w.dirs[parent]
	dir, st, err := openWatched(s.root, parent, info)
	if err != nil {
		return err
	}
	defer dir.Close()
	if delta := st.Blocks*512 - info.blocks; delta != 0 || st.Mtim.Sec != parent.modified {
		u.dirs = append(u.dirs, dirEdit{parent, delta, st.Mtim.Sec})
		info.blocks = st.Blocks * 512
		w.dirs[parent] = info
	}
	previous := make(map[string]*entry, len(names))
	for _, n := range parent.children {
		if _, ok := names[n.name]; ok {
			previous[n.name] = n
		}
	}
	for name, mask := range names {
		old := previous[name]
		var meta syscall.Stat_t
		err := lstatAt(int(dir.Fd()), name, &meta)
		if err != nil && !errors.Is(err, syscall.ENOENT) {
			return err
		}
		var next *entry
		if err == nil && (s.cross || st.Dev == meta.Dev) {
			if meta.Mode&syscall.S_IFMT == syscall.S_IFDIR {
				if s.cross && parent.parent == nil && parent.name == "/" && (name == "dev" || name == "proc" || name == "sys") {
					continue
				}
				if old != nil && old.kind == "dir" && mask&structural == 0 && w.dirs[old].key == (inode{meta.Dev, meta.Ino}) {
					continue
				}
				next = &entry{name: name, kind: "dir"}
			} else {
				if meta.Nlink > 1 {
					// A write through any hard link changes the single accounted
					// owner, even if the notification names a zero-size alias.
					owner := w.linked[old]
					if owner == nil || mask&structural != 0 {
						return errCheck
					}
					if owner != old {
						u.files = append(u.files, edit{owner.parent, owner, makeEntry(owner.parent, owner.name, &meta)})
						next = &entry{parent: parent, name: name, kind: "hardlink", modified: meta.Mtim.Sec}
					}
				}
				if next == nil {
					next = makeEntry(parent, name, &meta)
				}
			}
		}
		if w.linked[old] != nil && (next == nil || next.kind == "dir" || meta.Nlink <= 1 || mask&structural != 0) {
			return errCheck
		}
		if old == nil && next == nil {
			continue
		}
		if old != nil && next != nil && old.kind != "dir" && old.kind == next.kind &&
			old.disk == next.disk && old.apparent == next.apparent && old.modified == next.modified {
			continue
		}
		u.files = append(u.files, edit{parent, old, next})
	}
	return nil
}

func (w *watcher) retire(n *entry) error {
	if w.linked[n] != nil {
		return errCheck
	}
	if n.kind != "dir" {
		return nil
	}
	for _, c := range n.children {
		if err := w.retire(c); err != nil {
			return err
		}
	}
	w.mu.Lock()
	info, ok := w.dirs[n]
	if ok {
		delete(w.dirs, n)
		delete(w.byWD, info.wd)
	}
	w.mu.Unlock()
	if !ok {
		return nil
	}
	raw, err := w.file.SyscallConn()
	if err != nil {
		return err
	}
	return raw.Control(func(fd uintptr) { syscall.InotifyRmWatch(int(fd), uint32(info.wd)) })
}

func (w *watcher) subtree(s *server, parent *entry, name string) (*entry, error) {
	dir, _, err := openWatched(s.root, parent, w.dirs[parent])
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := syscall.Openat(int(dir.Fd()), name, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	sub := os.NewFile(uintptr(fd), name)
	defer sub.Close()
	p := &progress{started: time.Now(), monitor: w}
	tree, err := scanOpened(sub, name, s.cross, p, s.workers)
	if err != nil {
		return nil, err
	}
	n := tree.entries[0]
	if tree.errors != 0 || tree.skipped != 0 || (!s.cross && w.dirs[n].key.dev != w.dirs[parent].key.dev) {
		return nil, errCheck
	}
	for _, child := range tree.entries {
		if w.linked[child] != nil {
			return nil, errCheck
		}
	}
	return n, nil
}

// Commit only the affected branches. IDs are never reassigned within one
// generation, so a stale click cannot navigate to an unrelated file.
func (u updates) apply(t *snapshot) bool {
	changed := make(map[*entry]bool)
	adjust := func(p *entry, disk, apparent int64, files, dirs int) {
		for n := p; n != nil; n = n.parent {
			n.disk += disk
			n.apparent += apparent
			n.files += files
			n.dirs += dirs
			changed[n] = true
		}
	}
	for _, d := range u.dirs {
		d.node.modified = d.modified
		adjust(d.node, d.delta, 0, 0, 0)
	}
	for _, e := range u.files {
		old, next := e.old, e.next
		if old != nil && next != nil && old.kind != "dir" && next.kind != "dir" {
			adjust(e.parent, next.disk-old.disk, next.apparent-old.apparent, 0, 0)
			next.id = old.id
			*old = *next
			continue
		}
		if old != nil {
			f, d := counts(old)
			adjust(e.parent, -old.disk, -old.apparent, -f, -d)
			t.drop(old)
		}
		if next != nil {
			f, d := counts(next)
			adjust(e.parent, next.disk, next.apparent, f, d)
			next.parent = e.parent
			e.parent.children = append(e.parent.children, next)
			t.insert(next)
		}
	}
	for n := range changed {
		n.children = slices.DeleteFunc(n.children, func(c *entry) bool { return t.entries[c.id] == nil })
		slices.SortFunc(n.children, bySize(false))
	}
	return len(changed) > 0
}

func counts(n *entry) (int, int) {
	if n.kind == "dir" {
		return n.files, n.dirs + 1
	}
	return 1, 0
}

func (t *snapshot) drop(n *entry) {
	t.entries[n.id] = nil
	for _, c := range n.children {
		t.drop(c)
	}
}

func (t *snapshot) insert(n *entry) {
	n.id = len(t.entries)
	t.entries = append(t.entries, n)
	for _, c := range n.children {
		t.insert(c)
	}
}
