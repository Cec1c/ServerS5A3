package timequeue

import (
	"container/heap"
	"testing"
	"time"
)

func TestCompactLockedClearsFilteredTaskReferences(t *testing.T) {
	q := New(Options{Now: time.Now, StaleThreshold: 1})
	if _, err := q.ScheduleAfter("old", time.Hour, func(time.Time) {}); err != nil {
		t.Fatal(err)
	}
	if !q.Cancel("old") {
		t.Fatal("old task was not cancelled")
	}
	if _, err := q.ScheduleAfter("new", time.Hour, func(time.Time) {}); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) != 1 || q.items[0].name != "new" {
		t.Fatalf("items after compaction = %#v", q.items)
	}
	all := q.items[:cap(q.items)]
	for i, item := range all[len(q.items):] {
		if item != nil {
			t.Fatalf("stale task at backing slot %d: %#v", i+len(q.items), item)
		}
	}
}

func TestTaskHeapPopClearsBackingSlot(t *testing.T) {
	h := taskHeap{
		&task{name: "one", due: time.Now()},
		&task{name: "two", due: time.Now().Add(time.Second)},
	}
	item := heap.Pop(&h).(*task)
	if item == nil || len(h) != 1 {
		t.Fatalf("pop result=%#v len=%d", item, len(h))
	}
	all := h[:cap(h)]
	if all[len(h)] != nil {
		t.Fatalf("popped backing slot retained %#v", all[len(h)])
	}
}
