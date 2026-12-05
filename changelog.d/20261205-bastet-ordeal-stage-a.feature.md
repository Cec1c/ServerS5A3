---
category: 功能修复
---

# 2018远古之神的试炼（太阳之城）阶段 A 接入与 PVF 生成工具

## 变更

- 新增研发设计文档 `Docs/BASTET_ORDEAL_2018_DESIGN.md`，记录 2018 国庆活动「远古之神的试炼（Bastet's Ordeal）」阶段 A（零改 EXE 完整游玩）与阶段 B（原版迷宫/火炉机制还原）方案与资产清点。
- 为 `internal/platform/pvf` 新增 `ReadScriptTokens` 类型 1 脚本令牌读取接口，并新增自动化补丁与全量自检工具 `go-server/cmd/scratch/pvfbastetordeal`，基于备份原始 `Script.pvf` 生成补丁包（补齐 `town.lst` 112、`dungeon.lst` 4979..4987、`map.lst` 306001148..306001623 共 476 张、`npc.lst` 20464..20467、`quest.lst` 8914..8915，新增赛丽亚门口 NPC `20467`，剥离阶段 A 阻断标记并顺延 62 件活动道具有效期至 `2028-12-31 06:00:00`，调整 `chn_proga.xui` 按钮 8/9 坐标）。
- 服务端 `dnfbridge` 接入活动开关与 `op108` 事件 `2471` 广播、PVF 资源完整性校验及太阳之城 Town `112` 准入守卫；未打补丁的 PVF 自动降级关闭，不影响既有功能。

## 验证

- `go run ./cmd/scratch/pvfbastetordeal` 生成 `Script.bastet-stageA.pvf` 并通过 1,169,987 个未改文件保护校验、Town 112 落点校验及 9 个副本 326 房间格 / 1,055 候选图解析校验。
- `go vet ./internal/platform/pvf ./internal/services/dnfbridge ./cmd/scratch/pvfbastetordeal` 通过。
- `go test -v ./internal/platform/pvf -run "TestRepack|TestVerify|TestPatchScriptString"` 与 `go test -v -count=1 ./internal/services/dnfbridge -run "TestBuildCurrentActivityEventInfoBody|TestValidateCurrentBastet|TestCurrentBastet|TestEpicRoad|TestImageTown"`（含真实补丁 PVF 与原始未补丁 PVF 双对照）全部通过。
- `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/server/dnf90` 编译通过；依赖边界无 GM 引入。
- 线上容器与客户端 `Script.pvf` 暂未切换，待部署后执行实机验收。
