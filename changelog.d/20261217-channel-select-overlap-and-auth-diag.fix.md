---
category: 功能修复
---

# 修复换频道重叠选角断线并补充认证拒绝脱敏诊断日志

## 变更

- 修复 `go-server/internal/services/dnfbridge` 在换频道同账号旧连接尚未完全释放、新连接进入 `select_character` 期间，幸运角色状态推送（`op=1054`/`op=490`）调用严格 canonical 检查导致返回 `幸运角色会话已失效` 并断开连接，以及等级挑战状态（`op=816`）被跳过的问题。
- 在 `ported_activities.go` 新增只读选角投影校验 `currentPortedSelectProjectionSessionCurrent`，仅在已认证、未吊销、仍在 `liveGameSessions` 且 `characterGeneration` 高于同账号旧 resident（或旧连接瞬时解绑为 `nil`）时放行选角期只读状态投影；写路径开关与时钟逻辑继续保持严格 canonical 校验。
- 为 `player_policy.go`、`game_dispatch_upper.go` 与 `game_dispatch_legacy.go` 中触发 `errPlayerAuthentication` 的全部拒绝分支补充脱敏 `WARN "dnfbridge player authentication rejected"` 结构化诊断日志（仅记录 `conn_id`/`channel_id`/`stage` 与结构标记，不输出令牌、口令、IP、原始包体或第三方错误文本）。

## 验证

- Linux Docker（`-tags timetzdata`）实跑通过 `go mod verify`、`go vet ./internal/services/dnfbridge/...`、含真实 `Script.pvf` 的 39 项 `dnfbridge` 定向回归单测（0 跳过、0 失败，含新增重叠选角与脱敏日志回归用例）及 `GOOS=linux GOARCH=amd64` 正式服务端构建。
