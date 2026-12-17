---
category: 功能修复
---

# 公开团本战况与 61 张团本升级图、背包锁与封装、ESC 觉醒装扮、称号簿/改名修复及名望缓存优化

## 变更

- **安徒恩战况表、团长 Buff 技能与 61 张团本升级设计图（N01）**：新增 `modules/dnf/raid/{party_status,raid_buff}.go` 与 `dnfbridge/{raid_party_status_projection,raid_buff_runtime}.go` 修复安徒恩战况表小队实时投影、精英怪/领主血量百分比实时同步（`C2S 695 CmdPacketRaidMonsterHp -> S2C NOTI 634`）与团长技能；新增 `equipment_recipe_{cosmos,savior_triumph,anton_medal}.go` 及 123 张真 PVF 回归测试，补齐 18 张超时空首饰、37 张卢克圣耀救赎与 6 张安徒恩勋章升级设计图；提供 `scripts/client/patch_raid_party_status_receiver.py` 与 `scripts/client/patch_calldaimus_reattach.py`（契魔者平 A 攻击盒重挂）及单元测试。
- **背包黄/蓝锁与首穿封装全链路修复（N02）**：同步修复背包排序锁（黄锁）、装备锁（蓝锁）在整理、仓库、拍卖、邮件、交易与装备穿戴/拆解路径中的状态清理与即时刷新，以及封装装备首次穿戴解封逻辑。
- **ESC 觉醒装扮 / 二觉特效开关按角色持久化（N03）**：按角色持久化 `user_state_bits` 并在城镇 `op23/op24` 切区时保持投影，避免切换城镇区域重置二觉特效开关。
- **称号簿 74 项任务/达成与登录补发修复（N04）**：补齐称号持有状态判断（`achievement/holdings.go`）、击杀/任务达成与登录补发路径（`title_reconcile.go`）。
- **角色改名与更名卡全链路修复（N05）**：统一 GBK 2–12 字节长度校验、支持超长/非法旧名免卡一次纠名、精确分流 `op135` 错误码并修正改名后会话名单与内存查重一致性。
- **三团同区入团顿帧优化（N06）**：安徒恩、卢克、超时空同区入团默认延后非必要的 `op=2/mode8` 重型资料推送（支持 `DNFBRIDGE_RAID_JOIN_DEFER_SAME_SCENE=false` 回退），切区或查看团表/装备时按需补齐。
- **名望榜后台批量刷新与通用查询缓存（N07）**：新增 `modules/dnf/querycache`、`repository/mysql/fame_batch.go` 与原子快照 `Leaderboard.ReplaceAllSince`，支持后台单飞批量刷新并保留扫描期间的并发在线名望更新。
- **通用性能回归与 Docker `GOGC` 渲染（N08）**：补齐 `wave2_settings_scope_bench_test.go`、`quest_parent_lock_order_mysql_integration_test.go`，并在 `deploy/docker/manage.py` 支持可选受限整数配置 `go_gc`（10–1000）渲染为 `GOGC`。

## 验证

- **离线与合规检查**：`deploy/docker/test_manage.py`（23/23 通过）、`scripts/client/test_patch_{calldaimus_reattach,raid_party_status_receiver}.py`（4/4 通过）、`scripts/check_channel_table.py`（120 频道通过）、`scripts/ci/changelog_fragments.py check --base origin/master`（323 片段通过），新增行敏感词与私有符号扫描 0 命中。
- **101 Linux 容器实测（`-tags timetzdata`、`-count=1` + 公开 V221 Pack A 真实 `Script.pvf`）**：`go mod verify`、`BOUNDARY_OK`、`go vet`、14 个受影响领域与仓储包及 `dnfbridge` 全部 N01–N08 定向/真 PVF 回归（含 123 张团本升级设计图 `TestRealPVFAllRaidUpgradeRecipes`、称号簿 `TestTitleBookInventoryRealPVF` 等）全部通过；`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags timetzdata ./cmd/server/dnf90` 正式构建通过（`80,667,175` B，SHA-256：`a453a65bea7ff9f40db49cfc84f4dc91ee197821eb71904ebe4f5dea9ab3f762`）。
