package dnfbridge

import (
	"sync"
	"sync/atomic"
)

type mutationStabilitySnapshot struct {
	valid bool
	epoch uint64
}

// mutationStabilityGate proves whether any guarded DB mutation could have been
// in-flight across or committed during a reader's REPEATABLE READ snapshot
// through final authorization or cache publication.
//
// Writer protocol:
//
//	end := gate.Begin() // strictly BEFORE starting DB transaction
//	defer end()         // strictly AFTER DB commit/return and cache invalidation
//
// In end() (idempotent via sync.Once):
//  1. epoch.Add(1)     // invalidate any snapshot taken before commit
//  2. inFlight.Add(-1) // allow new stable snapshots only after epoch advanced
//
// Reader protocol:
//
//	snap := gate.Snapshot()        // strictly BEFORE opening WithinGuildRead
//	... read RR snapshot ...
//	stable := gate.IsStable(snap)  // after read AND at final admission / publish
type mutationStabilityGate struct {
	inFlight atomic.Int64
	epoch    atomic.Uint64
}

func (g *mutationStabilityGate) Begin() func() {
	if g == nil {
		return func() {}
	}
	g.inFlight.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			g.epoch.Add(1)
			g.inFlight.Add(-1)
		})
	}
}

func (g *mutationStabilityGate) MarkMutated() {
	if g == nil {
		return
	}
	g.epoch.Add(1)
}

func (g *mutationStabilityGate) Snapshot() mutationStabilitySnapshot {
	if g == nil {
		return mutationStabilitySnapshot{valid: true}
	}
	if g.inFlight.Load() != 0 {
		return mutationStabilitySnapshot{}
	}
	e := g.epoch.Load()
	if g.inFlight.Load() != 0 || g.epoch.Load() != e {
		return mutationStabilitySnapshot{}
	}
	return mutationStabilitySnapshot{valid: true, epoch: e}
}

func (g *mutationStabilityGate) IsStable(snap mutationStabilitySnapshot) bool {
	if g == nil {
		return snap.valid
	}
	if !snap.valid {
		return false
	}
	return g.inFlight.Load() == 0 && g.epoch.Load() == snap.epoch
}
