---
category: 功能修复
---

# 副本内击杀升级补发官方等级刷新序列（默认关闭）

## 变更

- 怪物经验提交结果 `currentDungeonMonsterExperienceCommitResult` 新增 `LevelGained`，用 `commit.Next.Level > commit.Expected.Level` 判定本次事务是否跨级。
- 新增 `go-server/internal/services/dnfbridge/dungeon_level_up_refresh.go`：复用升级券/经验胶囊已在实机验证的官方顺序，在 `op37` 前发布 `mode0` 角色资料与 `mode1` 本体（含宠物、称号附魔）并重放换装 buff，在 `op37` 后补一份已提交技能信息（`op19`）。全部走 best-effort，任一步失败只记录 `dungeon-level-up-refresh-failed` 游戏事件，不阻断已经提交的经验与等级。
- 单杀路径 `sendCurrentDungeonMonsterExperienceState` 与连续击杀汇总 `flushCurrentDungeonDeathBurstLocked` 两处 `op37` 发送点接线，避免客户端在新等级重建技能状态后丢失施放型 buff。
- 开关 `DNFBRIDGE_DUNGEON_LEVEL_UP_REFRESH` 默认关闭（`on/1/true/yes` 打开），关掉即恢复原行为。

## 验证

- `gofmt` 无输出，`go vet ./internal/services/dnfbridge` 通过。
- `go test ./internal/services/dnfbridge -run "TestDungeonLevelUpRefreshEnv|TestCurrentDungeonLevelUpRefreshSkips" -count=1` 通过，覆盖开关解析与“未跨级/开关关闭时零发包”。
- 已在部署实例（Docker，120 频道）开启 `DNFBRIDGE_DUNGEON_LEVEL_UP_REFRESH=on` 并在副本内升级场景实机验证，等待回执。
