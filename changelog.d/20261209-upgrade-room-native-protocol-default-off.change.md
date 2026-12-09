---
category: 功能修复
---

# 内置凯莉强化直播间完整原生协议（默认关闭，需配套客户端补丁开启）

## 变更

- 在 `go-server/internal/services/dnfbridge/upgrade_room.go` 与相关会话、背包、城镇广播路径中内置凯莉强化直播间（多人城镇观战房间）完整原生协议生命周期（`C2S/C1 576..580, 588..591` 与 `S2C C0 511, 512, 516, 518..526`），并通过 `inventory.UpgradeLevelOfStack` 从主背包真实物品读取强化/增幅等级，修复放入装备时误将格位号显示为强化等级的问题。
- 保持 `DNFBRIDGE_UPGRADE_ROOM_REPLY` 默认关闭（`reference_drop`，未配置或零值时静默记录事件、不回包），避免未配套下行放行补丁的原版 90CN 客户端异常；仅在显式配置 `DNFBRIDGE_UPGRADE_ROOM_REPLY=native` 时启用原生直播间协议。
- 在 `Docs/DOCKER_RUNTIME_REFERENCE.md` 与 `README.md` 补充客户端 **74B RX 放行补丁** 前置条件与开关说明。

## 验证

- 在隔离工作树执行 `go test -count=1 -p 1 ./internal/modules/dnf/alignedcmd/... ./internal/modules/dnf/inventory/...` 与 `go test -v -count=1 -p 1 ./internal/services/dnfbridge -run "TestUpgradeRoom|TestKiriUpgradeRoom"`，覆盖默认关闭（未设环境变量 / 零值服务）与显式开启 `native` 模式的全链路生命周期断言。
- 执行 `go vet -p 1 ./...`、`GOOS=linux GOARCH=amd64 go build -buildvcs=false -p 1 ./...`、`python scripts/check_server_boundary.py` 与 `python scripts/ci/changelog_fragments.py check --base origin/master` 全部通过。
