package analysis

import (
	"container/list"
	"sync"

	"lwclangd/internal/model"
)

// CallHierarchyCache is the bounded, generation-keyed cache for call
// hierarchy resolutions. An app adapter creates one and shares it across
// requests so repeated layers hit the cache; every key still carries the
// index generation so a newer generation can never reuse a stale answer.
// Overlay files bypass the cache entirely.
type CallHierarchyCache struct {
	edges *callEdgeCache
	pairs *callPairCache
}

// NewCallHierarchyCache constructs a cache with the design's default bounds
// (256 edge entries, 128 recursion pairs).
func NewCallHierarchyCache() *CallHierarchyCache {
	return &CallHierarchyCache{
		edges: newCallEdgeCache(defaultCallEdgeCacheSize),
		pairs: newCallPairCache(defaultCallPairCacheSize),
	}
}

// SetCallHierarchyCache makes the engine use a shared cache. A nil cache or a
// partially built one is ignored, leaving the engine's own caches in place.
func (e *Engine) SetCallHierarchyCache(c *CallHierarchyCache) {
	if c == nil || c.edges == nil || c.pairs == nil {
		return
	}
	e.callEdges = c.edges
	e.callPairs = c.pairs
}

const (
	// defaultCallEdgeCacheSize bounds the resolved call-edge cache (design
	// B.4: 256 entries).
	defaultCallEdgeCacheSize = 256
	// defaultCallPairCacheSize bounds the mutual-recursion pair cache (128).
	defaultCallPairCacheSize = 128
)

// callEdgeKey identifies a resolved call site. The generation is part of the
// key, so a new index generation can never hit a stale answer (D37/D74).
type callEdgeKey struct {
	file       model.FileID
	start      uint32
	end        uint32
	name       string
	ns         model.NameSpace
	kind       model.OccurrenceKind
	args       uint16
	generation uint64
}

type callEdgeEntry struct {
	key   callEdgeKey
	value callResolution
}

// callEdgeCache is a small mutex-protected LRU of resolved call sites.
type callEdgeCache struct {
	mu      sync.Mutex
	cap     int
	order   *list.List
	entries map[callEdgeKey]*list.Element

	hits   int
	misses int
}

func newCallEdgeCache(capacity int) *callEdgeCache {
	if capacity <= 0 {
		capacity = defaultCallEdgeCacheSize
	}
	return &callEdgeCache{
		cap:     capacity,
		order:   list.New(),
		entries: make(map[callEdgeKey]*list.Element),
	}
}

func (c *callEdgeCache) get(key callEdgeKey) (callResolution, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		c.misses++
		return callResolution{}, false
	}
	c.order.MoveToFront(elem)
	c.hits++
	return elem.Value.(*callEdgeEntry).value, true
}

func (c *callEdgeCache) put(key callEdgeKey, value callResolution) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		elem.Value.(*callEdgeEntry).value = value
		c.order.MoveToFront(elem)
		return
	}
	entry := &callEdgeEntry{key: key, value: value}
	elem := c.order.PushFront(entry)
	c.entries[key] = elem
	for c.order.Len() > c.cap {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.entries, back.Value.(*callEdgeEntry).key)
	}
}

func (c *callEdgeCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// callPairKey identifies a directed "from calls to?" question for mutual
// recursion detection, also generation-keyed.
type callPairKey struct {
	from       model.SymbolID
	to         model.SymbolID
	generation uint64
}

type callPairEntry struct {
	key   callPairKey
	value bool
}

// callPairCache is the bounded LRU for mutual-recursion answers.
type callPairCache struct {
	mu      sync.Mutex
	cap     int
	order   *list.List
	entries map[callPairKey]*list.Element
}

func newCallPairCache(capacity int) *callPairCache {
	if capacity <= 0 {
		capacity = defaultCallPairCacheSize
	}
	return &callPairCache{
		cap:     capacity,
		order:   list.New(),
		entries: make(map[callPairKey]*list.Element),
	}
}

func (c *callPairCache) get(key callPairKey) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return false, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(*callPairEntry).value, true
}

func (c *callPairCache) put(key callPairKey, value bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		elem.Value.(*callPairEntry).value = value
		c.order.MoveToFront(elem)
		return
	}
	entry := &callPairEntry{key: key, value: value}
	elem := c.order.PushFront(entry)
	c.entries[key] = elem
	for c.order.Len() > c.cap {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.entries, back.Value.(*callPairEntry).key)
	}
}
