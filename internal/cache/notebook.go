package cache

import "container/heap"

type notebookLine struct {
	key   string
	count uint64
	index int
}

type lineHeap []*notebookLine

func (h lineHeap) Len() int           { return len(h) }
func (h lineHeap) Less(i, j int) bool { return h[i].count < h[j].count }
func (h lineHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *lineHeap) Push(x any) {
	line := x.(*notebookLine)
	line.index = len(*h)
	*h = append(*h, line)
}

func (h *lineHeap) Pop() any {
	old := *h
	n := len(old)
	line := old[n-1]
	old[n-1] = nil
	line.index = -1
	*h = old[:n-1]
	return line
}

type Notebook struct {
	capacity int
	lines    lineHeap
	byKey    map[string]*notebookLine
}

func NewNotebook(capacity int) *Notebook {
	if capacity < 1 {
		capacity = 1
	}
	return &Notebook{
		capacity: capacity,
		byKey:    make(map[string]*notebookLine, capacity),
	}
}

func (n *Notebook) Hit(key string) {
	if line, ok := n.byKey[key]; ok {
		line.count++
		heap.Fix(&n.lines, line.index)
		return
	}
	if len(n.lines) < n.capacity {
		line := &notebookLine{key: key, count: 1}
		heap.Push(&n.lines, line)
		n.byKey[key] = line
		return
	}
	victim := n.lines[0]
	delete(n.byKey, victim.key)
	victim.key = key
	victim.count++
	n.byKey[key] = victim
	heap.Fix(&n.lines, victim.index)
}

func (n *Notebook) Halve() {
	for _, line := range n.lines {
		line.count /= 2
	}
}

func (n *Notebook) HotSet(share float64, total uint64) []string {
	if total == 0 || share <= 0 {
		return nil
	}
	threshold := uint64(share * float64(total))
	var hot []string
	for _, line := range n.lines {
		if line.count >= threshold {
			hot = append(hot, line.key)
		}
	}
	return hot
}

func (n *Notebook) Count(key string) uint64 {
	if line, ok := n.byKey[key]; ok {
		return line.count
	}
	return 0
}

func (n *Notebook) Keys() []string {
	out := make([]string, len(n.lines))
	for i, line := range n.lines {
		out[i] = line.key
	}
	return out
}

func (n *Notebook) Len() int {
	return len(n.lines)
}
