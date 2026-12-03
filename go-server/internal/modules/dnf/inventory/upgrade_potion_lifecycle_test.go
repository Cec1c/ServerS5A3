package inventory

import (
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestUpgradePotionExactDeadlineAndMode(t *testing.T) {
	t.Setenv(UpgradeRateBuffBoostEnv, "")
	now := time.Unix(1800000000, 750000000)
	for _, mode := range []string{"reinforce", "amplify"} {
		c := repo.CharacterRecord{}
		recordUpgradeRateBuff(&c, rateBuffResolution(123, mode, 10000, 30000), 123, now)
		for _, tc := range []struct {
			offset time.Duration
			want   int
		}{{0, 10000}, {30*time.Second - time.Millisecond, 10000}, {30 * time.Second, 0}} {
			if got, _ := upgradeRateBuffActiveBonus(c, mode, now.Add(tc.offset)); got != tc.want {
				t.Fatalf("%s at %v: bonus %d want %d", mode, tc.offset, got, tc.want)
			}
		}
	}
}

func TestUpgradePotionPersistedSourceAffectsOp50(t *testing.T) {
	t.Setenv(UpgradeRateBuffBoostEnv, "")
	for _, mode := range []string{"reinforce", "amplify"} {
		c := repo.CharacterRecord{}
		recordUpgradeRateBuff(&c, rateBuffResolution(123, mode, 10000, 180000), 123, time.Now())
		_, _, result := runRateBuffUpgrade(t, rateBuffUpgradeCase{mode: mode, baseWeight: 13000, stats: c.Stats})
		if result.UpgradeSuccessWeight != 14300 {
			t.Fatalf("%s roll weight %d", mode, result.UpgradeSuccessWeight)
		}
	}
}

func TestUpgradePotionLegacySourceFallsBackAfterShorterStrongerUse(t *testing.T) {
	t.Setenv(UpgradeRateBuffBoostEnv, "")
	now := time.Unix(1800000000, 0)
	c := repo.CharacterRecord{Stats: map[string]int64{
		"upgrade_rate_buff_reinforce_item_id":    2600025,
		"upgrade_rate_buff_reinforce_until_unix": now.Unix() + 600,
		"upgrade_rate_buff_reinforce_bonus":      5000,
	}}
	recordUpgradeRateBuff(&c, rateBuffResolution(10007343, "reinforce", 10000, 30000), 10007343, now)
	expiry := now.Add(30 * time.Second)
	rows, stale := UpgradePotionDeadlines(c, now)
	if stale || len(rows) != 1 || !rows[10007343].Equal(expiry) {
		t.Fatalf("stronger source %v, stale=%t", rows, stale)
	}
	if !PruneExpiredUpgradePotions(c, expiry) {
		t.Fatal("short source not pruned")
	}
	rows, stale = UpgradePotionDeadlines(c, expiry)
	if stale || len(rows) != 1 || !rows[2600025].Equal(now.Add(10*time.Minute)) {
		t.Fatalf("fallback %v, stale=%t", rows, stale)
	}
	if b, _ := upgradeRateBuffActiveBonus(c, "reinforce", expiry); b != 5000 {
		t.Fatalf("fallback bonus=%d", b)
	}
}
