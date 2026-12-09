package frugal_test

import (
	"strconv"
	"sync"
	"testing"

	frugal "github.com/frugalco/frugal-sdk-go"
)

var (
	hashesA = frugal.BlockHashesForTests{System: "a", User: "a"}
	hashesB = frugal.BlockHashesForTests{System: "b", User: "b"}
)

func TestBlockHashLRUUnknownSite(t *testing.T) {
	lru := frugal.NewBlockHashLRUForTests(10)
	if _, ok := lru.Get("nope"); ok {
		t.Error("Get on an unknown call site reported a hit")
	}
}

func TestBlockHashLRUStoresMostRecentPerSite(t *testing.T) {
	lru := frugal.NewBlockHashLRUForTests(10)
	lru.Set("site/a", hashesA)
	if got, _ := lru.Get("site/a"); got != hashesA {
		t.Errorf("Get = %+v, want %+v", got, hashesA)
	}
	lru.Set("site/a", hashesB)
	if got, _ := lru.Get("site/a"); got != hashesB {
		t.Errorf("Get = %+v, want %+v", got, hashesB)
	}
	if lru.Size() != 1 {
		t.Errorf("Size = %d, want 1", lru.Size())
	}
}

func TestBlockHashLRUEvictsOldestAtCapacity(t *testing.T) {
	lru := frugal.NewBlockHashLRUForTests(2)
	lru.Set("site/a", hashesA)
	lru.Set("site/b", hashesA)
	lru.Set("site/c", hashesA)
	if _, ok := lru.Get("site/a"); ok {
		t.Error("the oldest entry survived eviction")
	}
	if _, ok := lru.Get("site/b"); !ok {
		t.Error("site/b was evicted")
	}
	if _, ok := lru.Get("site/c"); !ok {
		t.Error("site/c was evicted")
	}
}

func TestBlockHashLRUGetPromotesEntry(t *testing.T) {
	lru := frugal.NewBlockHashLRUForTests(2)
	lru.Set("site/a", hashesA)
	lru.Set("site/b", hashesA)
	lru.Get("site/a")
	lru.Set("site/c", hashesA)
	if _, ok := lru.Get("site/a"); !ok {
		t.Error("a promoted entry was evicted")
	}
	if _, ok := lru.Get("site/b"); ok {
		t.Error("the least recent entry survived")
	}
}

// A capacity of 0 reaches the LRU from FRUGAL_MAX_CALL_SITES, where it means
// "do not cap the call-site label". This map is process memory, not label
// cardinality, so it must still evict.
func TestBlockHashLRUNonPositiveCapacityMeansDefault(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		t.Run(strconv.Itoa(capacity), func(t *testing.T) {
			lru := frugal.NewBlockHashLRUForTests(capacity)
			for i := 0; i < 600; i++ {
				lru.Set("site/"+strconv.Itoa(i), hashesA)
			}
			if lru.Size() != 500 {
				t.Errorf("Size = %d, want 500", lru.Size())
			}
			if _, ok := lru.Get("site/0"); ok {
				t.Error("site/0 should have been evicted")
			}
			if _, ok := lru.Get("site/599"); !ok {
				t.Error("site/599 should be present")
			}
		})
	}
}

func TestBlockHashLRUSharedInstanceStillEvictsWhenUncapped(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	lru := frugal.SharedBlockHashLRUForTests(0)
	for i := 0; i < 600; i++ {
		lru.Set("site/"+strconv.Itoa(i), hashesA)
	}
	if lru.Size() != 500 {
		t.Errorf("Size = %d, want 500", lru.Size())
	}
}

func TestBlockHashLRUSharedSingletonAndReset(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	a := frugal.SharedBlockHashLRUForTests(10)
	b := frugal.SharedBlockHashLRUForTests(99)
	if !a.Same(b) {
		t.Error("the shared LRU is not a singleton")
	}
	a.Set("site/a", hashesA)
	frugal.ResetPromptStateForTests()
	c := frugal.SharedBlockHashLRUForTests(10)
	if c.Same(a) {
		t.Error("reset did not drop the shared LRU")
	}
	if _, ok := c.Get("site/a"); ok {
		t.Error("state survived the reset")
	}
}

func TestBlockHashLRUSwapReturnsPrevious(t *testing.T) {
	lru := frugal.NewBlockHashLRUForTests(10)
	if _, had := lru.Swap("site/a", hashesA); had {
		t.Error("first Swap reported a previous entry")
	}
	prev, had := lru.Swap("site/a", hashesB)
	if !had || prev != hashesA {
		t.Errorf("Swap = %+v/%v, want %+v/true", prev, had, hashesA)
	}
}

func TestBlockHashLRUConcurrent(t *testing.T) {
	frugal.ResetAllForTests()
	t.Cleanup(frugal.ResetAllForTests)
	const capacity = 50
	lru := frugal.NewBlockHashLRUForTests(capacity)
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				site := "site/" + strconv.Itoa((g*7+i)%300)
				switch i % 4 {
				case 0:
					lru.Set(site, hashesA)
				case 1:
					lru.Get(site)
				case 2:
					lru.Swap(site, hashesB)
				default:
					lru.Size()
				}
			}
		}()
	}
	// Resetting the shared singleton while it is being used must be race-free.
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				frugal.SharedBlockHashLRUForTests(capacity).Set("shared/"+strconv.Itoa(i%70), hashesA)
				if i%50 == 0 {
					frugal.ResetPromptStateForTests()
				}
			}
		}()
	}
	wg.Wait()
	if lru.Size() > capacity {
		t.Errorf("Size = %d, want at most %d", lru.Size(), capacity)
	}
}

func TestBlockHashLRUConcurrentSwapFormsOneChain(t *testing.T) {
	const n = 32
	lru := frugal.NewBlockHashLRUForTests(10)
	inserted := make([]frugal.BlockHashesForTests, n)
	previous := make([]frugal.BlockHashesForTests, n)
	had := make([]bool, n)
	var wg sync.WaitGroup
	for g := 0; g < n; g++ {
		inserted[g] = frugal.BlockHashesForTests{System: strconv.Itoa(g)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			previous[g], had[g] = lru.Swap("site", inserted[g])
		}()
	}
	wg.Wait()
	received := map[frugal.BlockHashesForTests]bool{}
	empty := 0
	for g := 0; g < n; g++ {
		if !had[g] {
			empty++
			continue
		}
		if received[previous[g]] || previous[g] == inserted[g] {
			t.Errorf("predecessor %+v was received twice or by its own inserter", previous[g])
		}
		received[previous[g]] = true
	}
	if empty != 1 {
		t.Errorf("%d goroutines saw no predecessor, want exactly 1", empty)
	}
	var last []frugal.BlockHashesForTests
	for _, v := range inserted {
		if !received[v] {
			last = append(last, v)
		}
	}
	final, _ := lru.Get("site")
	if len(last) != 1 || final != last[0] {
		t.Errorf("final value %+v, never-received values %+v", final, last)
	}
}
