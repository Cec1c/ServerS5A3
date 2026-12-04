package dnfbridge

import "time"

const partyLoadingCycleRetention = 5 * time.Minute

// Called under the manager's exact membership snapshot. Only a survivor that
// already reported readiness needs the old coordinator to finish activation.
func (s *Service) retireSingletonPartyLoadingCycle(partyID, survivor uint16) {
	s.partyDungeonLoadingMu.Lock()
	defer s.partyDungeonLoadingMu.Unlock()
	cycle := s.partyDungeonLoadingCycles[partyID]
	if cycle != nil && cycle.snapshotFinished[survivor] {
		s.retirePartyDungeonLoadingCycleLocked(partyID)
		return
	}
	if cycle != nil && (cycle.expiring || !cycle.activationScheduled && cycle.Ready[survivor] ||
		cycle.preparing[survivor] != nil && !cycle.snapshotFinished[survivor]) {
		cycle.retireAfterActivation = true
		// Arrive marks Released before the asynchronous dispatcher builds
		// preparing. Keep that ready survivor, but remove departed owners so
		// the dispatcher's older member list cannot add them back later.
		for id := range cycle.owners {
			if id != survivor {
				delete(cycle.owners, id)
				delete(cycle.Ready, id)
			}
		}
		for id := range cycle.preparing {
			if id != survivor {
				delete(cycle.preparing, id)
			}
		}
		return
	}
	s.retirePartyDungeonLoadingCycleLocked(partyID)
}

// A successful final membership removal has no survivor to activate. The
// cycle was captured at that mutation; a late exit must not retire its replacement.
func (s *Service) retireDisbandedPartyLoadingCycle(partyID uint16, expected *partyDungeonLoadingCycle) {
	s.partyDungeonLoadingMu.Lock()
	defer s.partyDungeonLoadingMu.Unlock()
	if expected != nil && s.partyDungeonLoadingCycles[partyID] == expected {
		s.retirePartyDungeonLoadingCycleLocked(partyID)
	}
}

// Called after releasing binding/party locks. Never acquire s.mu or a dungeon
// mutex beneath partyDungeonLoadingMu (admission uses the opposite order).
func (s *Service) retirePartyDungeonLoadingCycle(partyID uint16) {
	if s == nil {
		return
	}
	s.partyDungeonLoadingMu.Lock()
	defer s.partyDungeonLoadingMu.Unlock()
	if cycle := s.partyDungeonLoadingCycles[partyID]; cycle != nil && cycle.expiring {
		// Deadline isolation is still removing a slow member. Its healthy
		// survivor needs this exact cycle to finish activation before retirement.
		cycle.retireAfterActivation = true
		return
	}
	s.retirePartyDungeonLoadingCycleLocked(partyID)
}

func (s *Service) retirePartyDungeonLoadingCycleLocked(partyID uint16) {
	cycle := s.partyDungeonLoadingCycles[partyID]
	if cycle == nil {
		return
	}
	if cycle.Timer != nil {
		cycle.Timer.Stop()
		cycle.Timer = nil
	}
	for _, admission := range cycle.admissions {
		if admission.timer != nil {
			admission.timer.Stop()
		}
	}
	clearPartyLoadingSnapshotLocked(cycle)
	cycle.preparing = nil
	cycle.snapshotFinished = nil
	cycle.admissions = nil
	cycle.owners = nil
	cycle.membersAt = nil
	cycle.Ready = nil
	delete(s.partyDungeonLoadingCycles, partyID)
}

func clearPartyLoadingSnapshotLocked(cycle *partyDungeonLoadingCycle) {
	if cache := cycle.snapshots; cache != nil {
		for owner := range cache.owners {
			owner.partyLoadingSnapshots.CompareAndSwap(cache, nil)
		}
	}
	cycle.snapshots = nil
}
