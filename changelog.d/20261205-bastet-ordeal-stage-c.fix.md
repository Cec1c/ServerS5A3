---
category: 功能修复
---

# 2018远古之神的试炼（太阳之城）阶段 C：通关翻牌结算、按角色任务进度显示选图

## 修复

- 通关后卡在第一行 4 张牌、不结算：当前客户端忽略 `[disable clear reward]` 仍显示翻牌行并等待服务端，`pvfbastetordeal` 现在从 9 个巴斯泰托 `.dgn` 中剥离全部 `[disable clear reward]`，通关后走已验证的普通翻牌结算（`[basis level] 50`）。
- 选图界面一次显示全部 9 个地下城：新增 7 个按层的清图任务 `8918..8924`（「试炼引导：<层名>」，阿尔法 `20466` 接取，任务窗口提交，前置依次为 `8915`、上一层任务），清图目标为每层 Boss 房地图 ID（`306001572/578/585/589/602/608/618`，自检确认与运行时 Boss 格解析一致）。
- `worldmap/20180918_bastetordeal.wdm` 的 `[dungeon]` 改为官方 `地下城 [in progress] 任务` 写法：引导第 N 层只在任务 `8917+N` 进行中显示，`4986`/`4987` 在 `8924` 完成后显示；`worldmap/ui/chn_proga.xui` 恢复原版每层一个按钮的坐标，不再打补丁。
- 服务端入场校验改为与地图一致的角色任务状态：引导层要求本角色对应任务进行中，反复地下城要求 `8924` 已完成；反复地下城账号每日 1 次上限（06:00 重置）保持不变。选图、拒绝与通关提示改为提示接取或提交对应任务。

## 说明

- 服务端 `worldmap` 解析器在 `[in progress]` 标签处切分 `[dungeon]` 段，与客户端读法不同；唯一使用者（裂缝入场）对此类条目直接跳过，本次未改动，构建器自检改为比对原始 token 流。
- INS 羊皮纸地图属于 `[bastet ordeal dungeon]` 专属客户端模式，依赖未知封包，仍不启用。

## 验证

- `gofmt`、`go vet ./internal/modules/dnf/dungeon ./internal/services/dnfbridge ./cmd/scratch/pvfbastetordeal` 通过；`go test ./internal/modules/dnf/dungeon` 与 `dnfbridge -run 'Bastet|SelectDungeon|ClearMap|DungeonEntry|CardReward|Settlement'` 通过；Linux `./cmd/server/dnf90` 构建通过。
- `pvfbastetordeal` 由原始备份生成 `Script.bastet-stageC.pvf`（SHA256 `619f40dd11e97d465917839d526ca2ec25e587ab3ffe92925bcb345b70e11735`），1,169,986 个未改动文件逐字节保留；任务目录加载 7 个新任务并确认每个只在前置完成后可接。
