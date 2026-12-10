---
category: 功能修复
---

# 2018远古之神的试炼（太阳之城）阶段 B：双阶段进度、每日次数、均衡迷宫与选图布局优化

## 变更

- 在 `internal/modules/dnf/dungeon/bastet_ordeal.go` 与 `settlement_owner.go` 实现账号级两阶段进度与每日次数账本（`account.Metadata["bastet_ordeal_state_v1"]`）：
  - 阶段 1（引导地下城 1~7 层，`4979..4985`）：按顺序逐层通关解锁（2 层王室陵墓 + 5 层巴斯泰托的试炼），默认不设每日上限便于连续体验（可通过 `DNFBRIDGE_BASTET_TUTORIAL_DAILY_LIMIT` 按需开启原版每日 2 次限制）。
  - 阶段 2（反复地下城 `4986` 王室陵墓 / `4987` 巴斯泰托的试炼）：通关全部 7 层引导后解锁，两图共享账号每日 1 次通关奖励上限（06:00 UTC+8 重置，失败重开不扣次数；可通过 `DNFBRIDGE_BASTET_REPEAT_DAILY_LIMIT` 调整或设为 `0` 无限，可通过 `DNFBRIDGE_BASTET_UNLOCK_ALL=1` 开启自由选图模式）。
  - 结算在 `CommitSettlement` 原事务内与幂等收据原子提交，重放 `op46` 不会重复累加次数。
- 在 `internal/services/dnfbridge/bastet_ordeal_maze.go` 与 `dungeon_runtime_state.go` 接入 `4986`/`4987` 动态均衡房间分配器：严格还原原版 `[bastet ordeal map info]` 比例（`4986` 每局 3 火炉 / 3 地图 / 3 陷阱 / 6 普通；`4987` 每局 3 火炉 / 5 地图 / 7 陷阱 / 18 普通），保留起点、Boss 与斯芬克斯固定房，组队时由队长冻结分发保证全队一致。
- 在 `internal/services/dnfbridge/bastet_ordeal_progress.go`、`dungeon_navigation_runtime.go`、`dungeon_settlement_reward_owner.go` 与 `game_enter_select_dungeon.go` 接入清晰的系统聊天栏提示：进入太阳之城选图界面播报当前进度/剩余次数，未解锁或次数耗尽时回发标准拒绝包并提示下一层或重置时间，通关时播报解锁与进度更新。
- 更新 `go-server/cmd/scratch/pvfbastetordeal`：将 `worldmap/ui/chn_proga.xui` 全部 9 个 `168x73` 选图按钮重排为 3 列无重叠布局（左列 4979/4980/4986、中列 4981/4982/4983、右列 4984/4985/4987），并在自检中自动校验 9 按钮包围盒零重叠。

## 验证

- `gofmt` 与 `go vet ./internal/modules/dnf/dungeon/... ./internal/services/dnfbridge ./cmd/scratch/pvfbastetordeal` 通过。
- `go test ./internal/modules/dnf/dungeon/...` 与 `dnfbridge` 阶段 B 单元测试（顺序解锁、每日重置、拒绝码映射、系统提示格式化、合成与真实 PVF 全 9 套迷宫均衡比例）全部通过。
- `pvfbastetordeal` 基于备份原始 PVF 重新生成 `Script.bastet-stageB.pvf`（SHA256 `1a4e71c5eb81c463e306de512484995b6d112c26784f2f3852db20f174c5a896`），校验 1,169,987 个未改动文件逐字节保留且 9 按钮零重叠。
