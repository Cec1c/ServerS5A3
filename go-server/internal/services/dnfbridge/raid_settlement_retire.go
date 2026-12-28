package dnfbridge

import "time"

const raidSettlementRetention = 30 * time.Minute

// Caller holds raidMu. Durable idempotency receipts remain in the repository.
// Pending work and current battles retain their in-memory replay state; empty
// terminal raid tombstones retire once all settlement work has finished and
// aged past raidSettlementRetention.
func (s *Service) retireCurrentRaidSettlementsLocked(now time.Time) {
	if s.raidWeeklyWorkRunning || s.antonRewardWorkRunning {
		return
	}
	active := make(map[string]bool)
	retirableEmptyRaids := make([]uint32, 0)
	for raidKey, state := range s.raids {
		if state == nil || state.Battle == nil {
			continue
		}
		endedAt := currentRaidBattleTerminalTime(state.Battle)
		if len(state.Members) == 0 && !state.Starting && !endedAt.IsZero() && now.Sub(endedAt) > raidSettlementRetention {
			retirableEmptyRaids = append(retirableEmptyRaids, raidKey)
			continue
		}
		active[state.Battle.InstanceID] = true
	}
	retainedFlows := make(map[string]bool)
	for key, f := range s.antonRewardFlows {
		if f == nil {
			delete(s.antonRewardFlows, key)
			continue
		}
		if !f.FinishedAt.IsZero() && now.Sub(f.FinishedAt) > raidSettlementRetention && !now.Before(f.BreakUntil) && !active[f.InstanceID] {
			delete(s.antonRewardFlows, key)
		} else {
			retainedFlows[f.InstanceID] = true
		}
	}
	for key, intent := range s.raidWeeklyIntents {
		if intent != nil && intent.Committed && !intent.Running && !intent.CommittedAt.IsZero() &&
			now.Sub(intent.CommittedAt) > raidSettlementRetention && !active[key] && !retainedFlows[key] {
			delete(s.raidWeeklyIntents, key)
		}
	}
	for _, raidKey := range retirableEmptyRaids {
		state := s.raids[raidKey]
		if state == nil || state.Battle == nil || len(state.Members) != 0 || state.Starting {
			continue
		}
		instanceID := state.Battle.InstanceID
		if active[instanceID] || retainedFlows[instanceID] || s.raidWeeklyIntents[instanceID] != nil {
			continue
		}
		delete(s.raids, raidKey)
	}
}
