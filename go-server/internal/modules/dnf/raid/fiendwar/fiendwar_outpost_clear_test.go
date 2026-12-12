package fiendwar

import (
	"os"
	"testing"
	"time"

	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestFiendWarClearOutpostCancelsStaleOutpostSpawnTimers(t *testing.T) {
	pvfPath := os.Getenv("DNF_FIENDWAR_REAL_PVF")
	if pvfPath == "" {
		pvfPath = os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	}
	if pvfPath == "" {
		t.Skip("real PVF path env not set")
	}
	archive, err := platformpvf.Open(pvfPath)
	if err != nil {
		t.Fatalf("open PVF: %v", err)
	}
	cfg, err := LoadFiendWarConfig(archive)
	if err != nil {
		t.Fatalf("load fiendwar config: %v", err)
	}

	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	b, err := NewFiendWarBattle(cfg.Battle)
	if err != nil {
		t.Fatalf("new fiendwar battle: %v", err)
	}
	if err := b.Apply(FiendWarEvent{}, now); err != nil {
		t.Fatalf("init fiendwar battle: %v", err)
	}

	// 验证真实 PVF 的商人持续时间为分钟级（30m 或 60m），开团 2 分钟后仍然有效
	if b.MerchantArea == 0 {
		t.Fatal("real PVF fiendwar init did not spawn merchant")
	}
	if b.MerchantDuration != 30*time.Minute && b.MerchantDuration != 60*time.Minute {
		t.Fatalf("real PVF merchant duration=%v, want 30m or 60m", b.MerchantDuration)
	}
	if !now.Add(2 * time.Minute).Before(b.MerchantExpiresAt) {
		t.Fatalf("real PVF merchant expired too early: expires=%v now=%v", b.MerchantExpiresAt, now)
	}

	// 验证上/中/下三路前哨拆除后，前哨自身遗留的 create_enemy / warning_enemy 计时器必须被清除，
	// 不再向前方 14/16/18 区域刷新可移动怪物。
	cases := []struct {
		lane          string
		outpostArea   int
		outpostDung   int
		frontArea     int
		cmdCenterArea int
		cmdFrontArea  int
	}{
		{"top", 19, 4967, 14, 27, 24},
		{"mid", 21, 4969, 16, 28, 25},
		{"bot", 23, 4971, 18, 29, 26},
	}

	for _, tc := range cases {
		t.Run(tc.lane, func(t *testing.T) {
			battle, err := NewFiendWarBattle(cfg.Battle)
			if err != nil {
				t.Fatalf("new battle: %v", err)
			}
			if err := battle.Apply(FiendWarEvent{}, now); err != nil {
				t.Fatalf("init battle: %v", err)
			}
			// 清理初始 14/16/18 的守军并模拟前哨正在 300s 产怪倒计时中且前方已预警
			front := battle.Areas[tc.frontArea]
			front.Enemy = FiendWarUnit{}
			front.Warning = true
			battle.updateArea(tc.frontArea, front)
			battle.Timers[FiendWarTimerKey{tc.outpostArea, tc.lane + "_create_enemy"}] = FiendWarTimer{
				StartedAt: now,
				Deadline:  now.Add(15 * time.Second),
			}
			battle.Timers[FiendWarTimerKey{tc.outpostArea, "warning_enemy"}] = FiendWarTimer{
				StartedAt: now,
				Deadline:  now.Add(10 * time.Second),
			}
			battle.set(tc.lane+" creating enemy", 1)

			// 模拟先进入并拆除该路前哨
			battle.GroupAreas[1] = tc.outpostArea
			if err := battle.Enter(1, tc.outpostDung, now.Add(time.Second)); err != nil {
				t.Fatalf("enter outpost %d: %v", tc.outpostDung, err)
			}
			clearAt := now.Add(5 * time.Second)
			if err := battle.Clear(tc.outpostDung, clearAt); err != nil {
				t.Fatalf("clear outpost %d: %v", tc.outpostDung, err)
			}

			// 前哨自身的产怪与预警计时器必须已被移除，前方区域的旧预警必须清空
			if _, exists := battle.Timers[FiendWarTimerKey{tc.outpostArea, tc.lane + "_create_enemy"}]; exists {
				t.Fatalf("stale outpost %d create_enemy timer survived clear", tc.outpostArea)
			}
			if _, exists := battle.Timers[FiendWarTimerKey{tc.outpostArea, "warning_enemy"}]; exists {
				t.Fatalf("stale outpost %d warning_enemy timer survived clear", tc.outpostArea)
			}
			if battle.Areas[tc.frontArea].Warning {
				t.Fatalf("stale warning on front area %d survived outpost clear", tc.frontArea)
			}

			// 推进超过原前哨 15s 产怪时间，前哨前方 14/16/18 绝对不能刷出可移动怪物
			if err := battle.Tick(now.Add(60 * time.Second)); err != nil {
				t.Fatalf("tick after outpost clear: %v", err)
			}
			if battle.Areas[tc.frontArea].Enemy.ID != 0 {
				t.Fatalf("cleared outpost %d spawned enemy in front area %d", tc.outpostArea, tc.frontArea)
			}

			// 若该路兵营仍存活，PVF 官方 300s 兵营反扑计时器应正常挂在兵营 27/28/29 上
			if _, exists := battle.Timers[FiendWarTimerKey{tc.cmdCenterArea, tc.lane + "_create_enemy"}]; !exists {
				t.Fatalf("live command center %d counter-attack timer missing after outpost clear", tc.cmdCenterArea)
			}
		})
	}
}
