// Per-call-site LRU storing the previous call's block hashes. The prompt
// analyzer uses it to derive cache-prefix-stable signals without letting raw
// hashes leave the process.
//
// Go calls are concurrent, so every operation takes the mutex; the LRU lives in
// the customer's process, so it is always bounded.

package frugal

import (
	"container/list"
	"sync"
	"sync/atomic"
)

// defaultBlockHashCapacity matches the default call-site cardinality cap. It is
// also the capacity used when FRUGAL_MAX_CALL_SITES=0 ("do not cap the label
// cardinality"), which is no permission to grow a process-local map forever.
const defaultBlockHashCapacity = DefaultMaxCallSites

// blockHashes are the previous call's block hashes at one call site. An empty
// string means the call had no such block.
type blockHashes struct {
	system string
	user   string
	tools  string
	schema string
}

// blockHashEntry is a list element: the key is kept so eviction can delete the
// map entry.
type blockHashEntry struct {
	site   string
	hashes blockHashes
}

// blockHashLRU is a mutex-guarded least-recently-used map from call site to the
// last block hashes seen there.
type blockHashLRU struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	items    map[string]*list.Element
}

// newBlockHashLRU builds an LRU; a non-positive capacity means the default.
func newBlockHashLRU(capacity int) *blockHashLRU {
	if capacity <= 0 {
		capacity = defaultBlockHashCapacity
	}
	return &blockHashLRU{
		capacity: capacity,
		order:    list.New(),
		items:    make(map[string]*list.Element),
	}
}

// get returns the stored hashes for a call site and marks it most recent.
func (l *blockHashLRU) get(site string) (blockHashes, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	element, ok := l.items[site]
	if !ok {
		return blockHashes{}, false
	}
	l.order.MoveToFront(element)
	return element.Value.(*blockHashEntry).hashes, true
}

// set stores the hashes for a call site, evicting the least recent entry when
// the LRU is full.
func (l *blockHashLRU) set(site string, hashes blockHashes) {
	l.swap(site, hashes)
}

// swap returns the previous hashes for a call site and stores the new ones in
// one critical section, so concurrent calls at one site each compare against
// exactly one predecessor.
func (l *blockHashLRU) swap(site string, hashes blockHashes) (previous blockHashes, had bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if element, ok := l.items[site]; ok {
		entry := element.Value.(*blockHashEntry)
		previous, had = entry.hashes, true
		entry.hashes = hashes
		l.order.MoveToFront(element)
		return previous, had
	}
	l.items[site] = l.order.PushFront(&blockHashEntry{site: site, hashes: hashes})
	for l.order.Len() > l.capacity {
		oldest := l.order.Back()
		l.order.Remove(oldest)
		delete(l.items, oldest.Value.(*blockHashEntry).site)
	}
	return blockHashes{}, false
}

// size is the number of call sites currently tracked.
func (l *blockHashLRU) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.order.Len()
}

// clear drops every entry.
func (l *blockHashLRU) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.order.Init()
	l.items = make(map[string]*list.Element)
}

var (
	sharedBlockHashLRU   atomic.Pointer[blockHashLRU]
	sharedBlockHashLRUMu sync.Mutex
)

// getSharedBlockHashLRU returns the process-wide LRU, creating it on first use
// with the given capacity (non-positive means the default). The capacity of a
// later call is ignored, as in the siblings.
func getSharedBlockHashLRU(capacity int) *blockHashLRU {
	if existing := sharedBlockHashLRU.Load(); existing != nil {
		return existing
	}
	sharedBlockHashLRUMu.Lock()
	defer sharedBlockHashLRUMu.Unlock()
	if existing := sharedBlockHashLRU.Load(); existing != nil {
		return existing
	}
	created := newBlockHashLRU(capacity)
	sharedBlockHashLRU.Store(created)
	return created
}

// resetSharedBlockHashLRU drops the shared LRU. A goroutine already holding the
// old one keeps using it safely; the next lookup builds a fresh one.
func resetSharedBlockHashLRU() {
	sharedBlockHashLRUMu.Lock()
	defer sharedBlockHashLRUMu.Unlock()
	sharedBlockHashLRU.Store(nil)
}
