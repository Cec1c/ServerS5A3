---
category: 功能修复
---

# 2018远古之神的试炼：引导任务归入活动、赛利亚房间阿尔法头像、引导关禁止重复挑战

## 变更

- 引导任务 `8918..8924` 改为与 `8914`/`8915` 相同的活动任务形态（`[grade] [special]`、`[event] 1`、`[show quest on event] 2471`），任务窗口显示在活动分类下；服务端任务目录在 2471 活动开启时按原有活动放行规则放行这 7 个任务（路径、编号与 2471 标记全部匹配才放行）。
- 赛利亚房间阿尔法（`20467`）任务对话显示林纳斯头像：`etc/dialogwindowimageindex.etc` 原版把这位阿尔法登记为 `20462 → NPC_Dialogue_Face_cn.img 第106帧`，本服重编号为 `20467` 后缺少登记，客户端回落到默认头像。构建器补登记 `20467 106`（第106帧为探险装阿尔法，第107帧为太阳之城阿尔法 `20466`）。
- 引导关通关后结算页「再次挑战」仍可重进：引导任务清图目标完成（任务进行中、触发计数为 0）后，该层视为已通关、待提交，入场与结算页重试都会拒绝并提示提交任务；结算页重试在退休已完成副本之前检查巴斯泰托入场条件，拒绝时保留结算页（反复地下城当日次数用尽时同样适用）。

## 验证

- `gofmt`、`go vet ./cmd/scratch/pvfbastetordeal ./internal/modules/dnf/quest ./internal/modules/dnf/dungeon ./internal/services/dnfbridge` 通过；`go test ./internal/modules/dnf/quest ./internal/modules/dnf/dungeon` 通过；`dnfbridge -run 'Bastet|SelectDungeon|ClearMap|DungeonEntry|CardReward|Settlement|Retry|CardExit|QuestList|AcceptQuest'` 中除既有失败 `TestCompletedPartyRetryOwnerCaptureRefusalIsNonfatal/detached_peer`（在未改动的 `HEAD` 上同样失败）外全部通过。
- 构建器由原始备份生成 `Script.bastet-stageD.pvf`（SHA256 `2625b1b4e21b22a4e5cf7bd89ec7b6964ef5cc8248bea3485e95aa2a619d6875`），自检确认 7 个任务为 2471 活动任务且仅在前置完成后可接、`20467` 头像帧为 106；客户端 `sprite_interface.NPK` 中 `npc_dialogue_face_cn.img` 共 116 帧，已导出核对第 106/107 帧。
