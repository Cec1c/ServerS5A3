---
category: 功能修复
---

# 通关回城后在角色重建后补发配对 Buff 投影（修复回城后"未设置"显示）

## 变更

- `go-server/internal/services/dnfbridge/dungeon_return_town.go`：`sendCurrentCompletedDungeonReturnToTown` 在 op24 路线提交后补发一次 `sendBuffSwapReapply`（`completed_dungeon_return_town_route_committed`）；op24 之前的配对回放在客户端 op24 之后重建城镇角色时会被清掉。
- `go-server/internal/services/dnfbridge/initial_town_route_packets.go`：`sendCurrentTownActorPrerequisitesLocked` 增加 `replayPairedAfterMode1` 参数；通关回城路线传入 `false`，不再在 op24 前做注定被角色重建清空的配对回放（普通选角/登录初始城镇路线保持 master 行为不变）。
- `go-server/internal/services/dnfbridge/town_move.go`：通关回城后的第一次区域提交（op36，客户端会再收到一次 op24 并重建角色）在释放 `session.townMu` 后补发配对回放（`completed_dungeon_return_town_area_commit`）；锁内只登记标记，DB 读取与发包走函数开头 defer 的解锁后动作。
- 不修改 `markCurrentCompletedTownReturnSettled` / `markCurrentCompletedTownReturnSettledLocked` 及 settle 调用点（`game_enter_select_dungeon.go`、`game_select_scene_deferred_tail.go`、`game_select_scene_request_handlers.go`、`scene_finish_loading.go`、`town_position.go`）：settle 与 op24 重建无关，不重复回放。单次通关回城只剩 op24 之后必需的两轮配对回放（最多 4 次 Buff 仓储读取）；op24 前的既有初始回放对通关回城不再触发。
- 原因（2026-12-19 现场）：测试角色（72 级）登记 Buff（技能 60 + 2 件装备），服务端 DB 正常、每次回放均发 `g0 技能60/2行` + `g1 空/0行`；但通关回城路线在 op24 前发出的配对回放被随后的角色重建清空，界面显示"未设置"并弹提示，重选角色后恢复。

## 验证

- 新增 `TestCompletedDungeonReturnReappliesBuffProjection`：双组开关 + `official-24.9` 下，回城路线只发出 1 轮配对回放且排在 op24 之后（op24 前 0 轮）；首次 op36 区域提交后（其 op24 之后）再发出 1 轮；settle 不再发包/不读 Buff 仓储；通过仓储探针确认两处回放的数据库读取都发生在释放 `session.townMu` 之后；area 提交结束 tail 所有权。
- `TestBuffPairedInitialActorBindingRestoresBothGroups` 保持覆盖普通初始城镇路线的 op24 前回放（传入 `true`）。
- `gofmt` 无输出；`go vet ./internal/services/dnfbridge` 通过；`go test -count=1 -run 'Completed|Buff|Town|FinishLoading|SelectScene|EnterSelect|Return|InitialTown|Login' ./internal/services/dnfbridge` 通过；全量 `go test -count=1 ./internal/services/dnfbridge` 中仅 `TestLauncherUDPListenerIOAndShutdown`（干净 master 同样失败，环境 UDP 超时）与 `TestPartyLANDirectFallsBackToRelayInEveryNonSameLANCase/peer_missing_inner`（单测重跑通过）失败，其余通过。
