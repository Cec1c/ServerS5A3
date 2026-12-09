---
category: 功能修复
---

# 修复副本友方协战防白怪、低级深渊掉落区间及背包/积分/魔盒交互

## 变更

- **副本友方协战与组队领主击杀归属**：补齐组队领主击杀归属判定（`resolveCurrentDungeonPartyHitOwner`），统一完善副本内友方 APC、组队/单人动态人偶租约及召唤友方怪协助击杀普通怪、特殊被动对象子怪（如熔岩穴棺材僵尸）与领主时的死亡裁定和房间清怪推进，防止出现无法清房的「白怪」。
- **低级深渊（`basis < 90`）等级区间对齐**：未显式配置环境变量时，将默认 `85-90` 策略限定于 `basis >= 90` 魔界深渊，并为 `basis < 90` 低级深渊增加基于 PVF `[item drop ref table]` 的 grade 区间适配与上限约束（`abyssLowLevelGradeMaxCap`），修复钢铁之臂等图 0 掉落或错出 Lv90 史诗碎片的问题。
- **宠物栏（`list 7`）丢弃支持**：支持在宠物事务边界内丢弃未穿戴、未锁定的宠物并原子同步清理 `PetRecord`，拒绝删除已穿戴或已锁定宠物。
- **积分礼袋 `[add mileage]` 支持**：支持解析 PVF `[add mileage]` 标签并处理 op515 action 72 积分礼袋使用，按账号积分上限记入积分账本。
- **赛丽亚魔盒弹窗瞬态展示行**：魔盒开出账号契约或满包转邮件的道具时，在弹窗响应中使用原生 `slot = 0xffff` 瞬态展示对象正常呈现奖励，同时保持背包与邮件实际落库语义不变。

## 验证

- 在隔离工作树执行 `go test -count=1 -p 1` 覆盖 `internal/modules/dnf/inventory/...`、`internal/modules/dnf/mileage/...`、`internal/modules/dnf/packageitem/...` 及 `internal/services/dnfbridge/...` 全部新增与关联回归用例（`inventory`/`mileage`/`packageitem` 全绿，`dnfbridge` 除 Windows Winsock 对基线未改动 `launcher_udp_echo.go` 33 字节缓冲触发 `WSAEMSGSIZE` 的 Linux 专属用例 `TestLauncherUDPListenerIOAndShutdown` 外全部通过）。
- 执行 `go vet -p 1 ./...`、`GOOS=linux GOARCH=amd64 go build -buildvcs=false -p 1 ./...`、`python scripts/check_server_boundary.py` 与 `python scripts/ci/changelog_fragments.py check --base origin/master` 全部通过。
