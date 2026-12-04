package dnfbridge

import (
	"testing"
	"time"
)

func TestRaidWeeklyAndAntonRewardTerminalRetention(t *testing.T) {
	now := time.Now()
	old := now.Add(-31 * time.Minute)
	for _, guard := range []string{"expired", "active", "pending", "recent", "break", "weekly_worker", "reward_worker", "intent_running"} {
		t.Run(guard, func(t *testing.T) {
			f := &currentAntonRewardFlow{InstanceID: "run", RaidKey: 1, FinishedAt: old}
			i := &currentRaidWeeklyIntent{Committed: true, CommittedAt: old}
			s := &Service{options: options{currentClientVersion: "official-24.9"}, antonRewardFlows: map[string]*currentAntonRewardFlow{"flow": f}, raidWeeklyIntents: map[string]*currentRaidWeeklyIntent{"run": i}}
			switch guard {
			case "active":
				s.raids = map[uint32]*runtimeRaidState{1: {Battle: &runtimeRaidBattle{InstanceID: "run"}}}
			case "pending":
				f.FinishedAt = time.Time{}
				i.Committed = false
			case "recent":
				f.FinishedAt = now
				i.CommittedAt = now
			case "break":
				f.BreakUntil = now.Add(time.Minute)
			case "weekly_worker":
				s.raidWeeklyWorkRunning = true
			case "reward_worker":
				s.antonRewardWorkRunning = true
			case "intent_running":
				i.Running = true
			}
			// Exact-instance diagnostics must not run global cleanup.
			s.advanceCurrentRaidClocksMatching(now, 99, "unrelated")
			if len(s.antonRewardFlows) != 1 {
				t.Fatal("diagnostic cleaned unrelated state")
			}
			s.advanceCurrentRaidClocks(now)
			wantFlow := guard != "expired" && guard != "intent_running"
			if (len(s.antonRewardFlows) == 1) != wantFlow || (len(s.raidWeeklyIntents) == 1) != (guard != "expired") {
				t.Fatal("terminal/pending retention", guard, len(s.antonRewardFlows), len(s.raidWeeklyIntents))
			}
		})
	}
}
