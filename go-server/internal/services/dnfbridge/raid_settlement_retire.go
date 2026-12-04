package dnfbridge

import "time"

const raidSettlementRetention = 30 * time.Minute

// Caller holds raidMu. Durable idempotency receipts remain in the repository.
// Pending work and current battles retain their in-memory replay state.
func (s *Service) retireCurrentRaidSettlementsLocked(now time.Time) {
	if s.raidWeeklyWorkRunning || s.antonRewardWorkRunning {
		return
	}
	active := make(map[string]bool)
	for _, state := range s.raids {
		if state != nil && state.Battle != nil {
			active[state.Battle.InstanceID] = true
		}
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
}
