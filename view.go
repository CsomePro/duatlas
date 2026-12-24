package main

import (
	"cmp"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

type item struct {
	ID       int    `json:"id"`
	Branch   int    `json:"branchID,omitempty"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Disk     int64  `json:"disk"`
	Apparent int64  `json:"apparent"`
	Modified int64  `json:"modified"`
	Files    int    `json:"files"`
	Dirs     int    `json:"dirs"`
	Count    int    `json:"count"`
	Parent   int    `json:"parent"`
	Path     string `json:"path,omitempty"`
	Children []item `json:"children,omitempty"`
}

func describe(n *entry) item {
	i := item{ID: n.id, Name: n.name, Kind: n.kind, Disk: n.disk, Apparent: n.apparent,
		Modified: n.modified, Files: n.files, Dirs: n.dirs, Count: len(n.children), Parent: -1}
	if n.parent != nil {
		i.Parent = n.parent.id
	}
	return i
}

// Copy the requested view under the read lock. A slow network client must
// never hold up an inotify commit while the response is encoded or sent.
func (s *server) readTree(build func(*snapshot, *entry, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		id, err := strconv.Atoi(q.Get("id"))
		s.mu.RLock()
		t := s.tree
		if t == nil || strconv.Itoa(s.version) != q.Get("v") {
			s.mu.RUnlock()
			http.Error(w, "stale snapshot", 409)
			return
		}
		if err != nil || id < 0 || id >= len(t.entries) || t.entries[id] == nil || t.entries[id].kind != "dir" {
			s.mu.RUnlock()
			http.Error(w, "invalid directory", 400)
			return
		}
		data, err := build(t, t.entries[id], r)
		s.mu.RUnlock()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if data != nil {
			send(w, data)
		}
	}
}

func branchID(n, scope *entry) int {
	for n != nil && n.parent != scope {
		n = n.parent
	}
	if n == nil {
		return -1
	}
	return n.id
}

func ordered(items []*entry, logical bool, order string, reverse bool) []*entry {
	compare := bySize(logical)
	switch order {
	case "name":
		compare = func(a, b *entry) int { return strings.Compare(a.name, b.name) }
	case "time":
		compare = func(a, b *entry) int { return cmp.Compare(b.modified, a.modified) }
	default:
		if !logical && !reverse {
			return items
		}
	}
	out := slices.Clone(items)
	slices.SortStableFunc(out, compare)
	if reverse {
		slices.Reverse(out)
	}
	return out
}

// Split a fixed preview budget proportionally. Full directory listings are
// paginated separately, including zero-byte files and all folded entries.
func preview(n *entry, logical bool, depth, budget int) []item {
	if depth <= 0 || len(n.children) == 0 || budget < 2 {
		return nil
	}
	nodes := ordered(n.children, logical, "size", false)
	limit := min(len(nodes), budget/2, 100)
	result := make([]item, 0, limit+1)
	remaining := budget - limit - 1
	for idx, c := range nodes {
		if idx == limit {
			more := item{ID: -1, Parent: n.id, Kind: "more", Count: len(nodes) - idx}
			for _, rest := range nodes[idx:] {
				more.Disk += rest.disk
				more.Apparent += rest.apparent
			}
			result = append(result, more)
			break
		}
		it := describe(c)
		subBudget := int(float64(remaining) * float64(c.size(logical)) / float64(max(1, n.size(logical))))
		it.Children = preview(c, logical, depth-1, subBudget)
		result = append(result, it)
	}
	return result
}

func view(t *snapshot, n *entry, r *http.Request) (any, error) {
	q := r.URL.Query()
	// After a rescan IDs may change. Resolve the old breadcrumb only inside
	// the new in-memory tree, stopping at the nearest surviving directory.
	if rel := q.Get("restore"); rel != "" {
		for _, name := range strings.Split(rel, "/") {
			i := slices.IndexFunc(n.children, func(c *entry) bool { return c.kind == "dir" && c.name == name })
			if i < 0 {
				break
			}
			n = n.children[i]
		}
	}
	var crumbs []item
	for p := n; p != nil; p = p.parent {
		crumbs = append(crumbs, describe(p))
	}
	slices.Reverse(crumbs)
	logical := q.Get("metric") == "apparent"
	depth, _ := strconv.Atoi(q.Get("depth"))
	result := map[string]any{"crumbs": crumbs}
	if id, err := strconv.Atoi(q.Get("selected")); err == nil && id > 0 && id < len(t.entries) {
		node := t.entries[id]
		if branch := branchID(node, n); branch >= 0 {
			it := describe(node)
			it.Path = node.path()
			it.Branch = branch
			result["selected"] = it
		}
	}
	if q.Has("sort") {
		nodes := ordered(n.children, logical, q.Get("sort"), q.Get("reverse") == "1")
		const pageSize = 100
		page, _ := strconv.Atoi(q.Get("page"))
		if target, err := strconv.Atoi(q.Get("locate")); err == nil {
			idx := slices.IndexFunc(nodes, func(c *entry) bool { return c.id == target })
			if idx < 0 {
				return nil, errors.New("entry is not a child of this directory")
			}
			page = idx / pageSize
		}
		page = max(0, min(page, (len(nodes)-1)/pageSize))
		start := page * pageSize
		list := make([]item, 0, pageSize)
		for _, c := range nodes[start:min(start+pageSize, len(nodes))] {
			list = append(list, describe(c))
		}
		result["list"], result["page"], result["pageSize"] = list, page, pageSize
	}
	result["nodes"] = preview(n, logical, max(1, min(5, depth)), 2000)
	return result, nil
}

func search(_ *snapshot, scope *entry, r *http.Request) (any, error) {
	q := r.URL.Query()
	query := strings.ToLower(strings.TrimSpace(q.Get("q")))
	largest := q.Get("largest") == "1"
	if (!largest && len(query) == 0) || len(query) > 1024 {
		return nil, errors.New("invalid query")
	}
	logical := q.Get("metric") == "apparent"
	compare := bySize(logical)
	const limit = 50
	top := make([]*entry, 0, limit+1)
	count := 0
	var visited int
	var visit func(*entry) bool
	visit = func(parent *entry) bool {
		for _, n := range parent.children {
			visited++
			if visited%1024 == 0 && r.Context().Err() != nil {
				return false
			}
			if len(n.children) > 0 && !visit(n) {
				return false
			}
			if (largest && n.kind != "file") || (!largest && !strings.Contains(strings.ToLower(n.name), query)) {
				continue
			}
			count++
			if len(top) == limit && compare(n, top[limit-1]) >= 0 {
				continue
			}
			idx, _ := slices.BinarySearchFunc(top, n, compare)
			top = slices.Insert(top, idx, n)
			if len(top) > limit {
				top = top[:limit]
			}
		}
		return true
	}
	if !visit(scope) {
		return nil, nil
	}
	matches := make([]item, 0, len(top))
	for _, n := range top {
		item := describe(n)
		item.Path = n.path()
		item.Branch = branchID(n, scope)
		matches = append(matches, item)
	}
	return map[string]any{"count": count, "matches": matches}, nil
}
