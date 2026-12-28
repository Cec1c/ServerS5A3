---
category: 功能修复
---

# 修复团本返回选角导致成员滞留无法开团入团及空终局团本回收

## 变更

- 修复 `go-server/internal/services/dnfbridge/return_select_character.go` 中 `resetGameSessionForCharacterSelect`（`op=7` 返回选择角色）在清零 `selectedCharacterID` 与摘除在线会话映射前未释放团本参战记录（`releaseCurrentRaidParticipationSession`）、也未处理攻坚队成员席位的问题，避免玩家通关团本后直接返回选角切号导致成员长期滞留于 `s.raids` / `s.raidKeyByMember`，后续跨频道（如安徒恩→卢克）开团/入团持续返回错误码 `3`（「不存在该玩家」/「对方已退出游戏」）。
- 在 `raid_presence_disconnect.go` 新增 `handleCurrentRaidReturnSelect` 与 `raidPresenceContextForCharacter`：
  - 对终局团本（最终阶段已通关或已超时）执行返回选角时立即释放目录席位并同步剩余队友在线态，最后一名成员离席时保留 `LeaderID=0` 的冻结 `Battle` 日志供异步结算收尾；
  - 对未开战或进行中团本执行返回选角时复用既有 `DisconnectWaitSeconds` 断线保留流程，并兼容同连接重新选角（`characterGeneration` 递增）的席位恢复与二次退选角防陈旧覆盖。
- 在 `raid_settlement_retire.go` 与 `raid_clock.go` 中将结算回收移至单次时钟冻结循环之后（且无冻结报错时执行），在所有奖励流与周常记录完成并超过 `raidSettlementRetention`（30 分钟）后回收空的终局团本墓碑记录，消除内存滞留。
- 新增 `raid_return_select_cleanup_test.go` 覆盖终局团本退选角后跨频道开团、进行中团本退选角同连接重选恢复与超期踢出后入团、以及空终局团本超期回收三组回归单测。

## 验证

- WSL Linux（`go1.26.5 linux/amd64`）实跑通过 `go mod verify`、`go vet ./internal/services/dnfbridge/...`、含真实 `Script.pvf` 的 21 组（含 42 个子用例）`dnfbridge` 团本/选角定向回归单测（`-count=1`，0 跳过、0 失败）、含真实 `Script.pvf` 的 `-race` 竞态检测，以及 `GOOS=linux GOARCH=amd64 go build -tags timetzdata ./cmd/...` 正式服务端构建。
