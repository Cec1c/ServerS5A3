---
category: 功能修复
---

# 通关回城后在角色重建后补发配对 Buff 投影（修复回城后"未设置"显示）

## 变更

- `go-server/internal/services/dnfbridge/dungeon_return_town.go`：`sendCurrentCompletedDungeonReturnToTown` 在 op24 路线提交后补发一次 `sendBuffSwapReapply`（`completed_dungeon_return_town_route_committed`）；op24 之前 `initial_town_prerequisite_paired_after_mode1` 发出的配对回放在客户端 op24 之后重建城镇角色时会被清掉。
- `go-server/internal/services/dnfbridge/completed_town_scene_tail_lifecycle.go`：`markCurrentCompletedTownReturnSettledLocked` 首次将回城 tail 标记 `clientSettled` 时补发配对回放（`completed_dungeon_return_town_landing_settled`）；`markCurrentCompletedTownReturnSettled` / `...Locked` 增加 `*Service` 参数，仅首次生效。
- `go-server/internal/services/dnfbridge/town_move.go`：通关回城后的第一次区域提交（op36，`completedTailOwner != nil`）在结束旧 tail 后补发配对回放（`completed_dungeon_return_town_area_commit`）。
- 对应更新 settle 调用点：`game_enter_select_dungeon.go`、`game_select_scene_deferred_tail.go`、`game_select_scene_request_handlers.go`、`scene_finish_loading.go`、`town_position.go`。
- 原因（2026-12-19 现场）：角色 "嫚鱼"（72 级）在 11:23–11:24 登记 Buff（技能 60 + 2 件装备），服务端 DB 正常、每次回放均发 `g0 技能60/2行` + `g1 空/0行`；但 11:34:38 通关回城路线在 op24 前发出的配对回放被随后的角色重建清空，界面显示"未设置"并弹提示，重选角色后（选角资料/场景就绪/角色重建后各补发）恢复。服务端仅在 11:59:58 通关回城后无任何 Buff 事件（下一次是 12:02:05 重选角色）。

## 验证

- 新增 `TestCompletedDungeonReturnReappliesBuffProjection`：双组开关 + `official-24.9` 下，回城路线提交、`markCurrentCompletedTownReturnSettled`（只补一次）、回城后首次 op36 区域提交都发出 `0xFE` 组信封配对回放，且 area 提交结束 tail 所有权。
- `gofmt` 无输出；`go vet ./internal/services/dnfbridge` 通过；`go test -count=1 -run 'Completed|Buff|Town|FinishLoading|SelectScene|EnterSelect' ./internal/services/dnfbridge` 通过；全量 `go test -count=1 ./internal/services/dnfbridge` 结果见部署记录。
