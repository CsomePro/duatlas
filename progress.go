package main

import (
	"sync"
	"time"
)

// Only publish complete batches. The progress lock protects the unfinished
// tree, never directory I/O. After detach only the indexer may touch it.
type progress struct {
	monitor *watcher
	started time.Time
	mu      sync.Mutex
	root    *entry
	last    *entry
	final   *liveFrame
}

type liveFrame struct {
	Indexing bool       `json:"indexing,omitempty"`
	Path     string     `json:"path,omitempty"`
	Disk     int64      `json:"disk"`
	Apparent int64      `json:"apparent"`
	Files    int        `json:"files"`
	Dirs     int        `json:"dirs"`
	Nodes    []liveTile `json:"nodes,omitempty"`
}

type liveTile struct {
	Name     string     `json:"name,omitempty"`
	Kind     string     `json:"kind"`
	Disk     int64      `json:"disk"`
	Apparent int64      `json:"apparent"`
	Count    int        `json:"count,omitempty"`
	Children []liveTile `json:"children,omitempty"`
}

func (p *progress) begin(root *entry) {
	p.mu.Lock()
	p.root = root
	p.mu.Unlock()
}

const (
	liveDepth  = 3
	liveWidth  = 64
	liveBudget = 384
)

// During scanning id holds a sibling position, never exposed to clients.
// Sizes only grow. Move an updated directory (or a new file) up into the
// sorted prefix without walking or sorting a huge directory on every poll.
func promote(n *entry) {
	children := n.parent.children
	i := n.id
	if i >= liveWidth {
		if n.disk <= children[liveWidth-1].disk {
			return
		}
		children[i] = children[liveWidth-1]
		children[i].id = i
		i = liveWidth - 1
	}
	for i > 0 && children[i-1].disk < n.disk {
		children[i] = children[i-1]
		children[i].id = i
		i--
	}
	children[i] = n
	n.id = i
}

func visibleParent(n *entry) bool {
	for range liveDepth {
		if n.parent == nil {
			return true
		}
		n = n.parent
	}
	return false
}

func (p *progress) publish(parent *entry, batch []*entry) {
	var files, dirs int
	var disk, apparent int64
	for _, n := range batch {
		if n.kind == "dir" {
			dirs++
		} else {
			files++
		}
		disk += n.disk
		apparent += n.apparent
	}
	p.mu.Lock()
	p.last = parent
	base := len(parent.children)
	parent.children = append(parent.children, batch...)
	if visibleParent(parent) {
		for i, c := range batch {
			c.id = base + i
			promote(c)
		}
	}
	for n := parent; n != nil; n = n.parent {
		n.disk += disk
		n.apparent += apparent
		n.files += files
		n.dirs += dirs
		if n.parent != nil && visibleParent(n.parent) {
			promote(n)
		}
	}
	p.mu.Unlock()
}

// Bound both the work under the lock and the response, even for millions
// of siblings. The overflow tile includes the directory's own blocks.
func liveTiles(n *entry, depth, budget int) []liveTile {
	if depth == 0 || budget < 2 || len(n.children) == 0 {
		return nil
	}
	limit := min(len(n.children), liveWidth, budget/2)
	tiles := make([]liveTile, 0, limit+1)
	rest := liveTile{Kind: "more", Count: len(n.children) - limit, Disk: n.disk, Apparent: n.apparent}
	for _, c := range n.children[:limit] {
		sub := int(float64(budget-limit-1) * float64(c.disk) / float64(max(1, n.disk)))
		tiles = append(tiles, liveTile{Name: c.name, Kind: c.kind, Disk: c.disk, Apparent: c.apparent,
			Children: liveTiles(c, depth-1, sub)})
		rest.Disk -= c.disk
		rest.Apparent -= c.apparent
	}
	if rest.Count > 0 {
		tiles = append(tiles, rest)
	}
	return tiles
}

func (p *progress) frame(preview bool) (int, liveFrame) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.root == nil {
		if p.final == nil {
			return 0, liveFrame{}
		}
		return p.final.Files + p.final.Dirs + 1, *p.final
	}
	f := p.capture(preview)
	return f.Files + f.Dirs + 1, f
}

func (p *progress) capture(preview bool) liveFrame {
	r := p.root
	f := liveFrame{Disk: r.disk, Apparent: r.apparent, Files: r.files, Dirs: r.dirs}
	if preview {
		f.Nodes = liveTiles(r, liveDepth, liveBudget)
		if p.last != nil {
			f.Path = p.last.path()
		}
	}
	return f
}

func (p *progress) detach() {
	p.mu.Lock()
	f := p.capture(true)
	f.Indexing = true
	p.final = &f
	p.root, p.last = nil, nil
	p.mu.Unlock()
}
