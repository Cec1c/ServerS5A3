---
category: 功能修复
---

# 公开精选修复与性能优化（A01–A14、B06）：会话内存回收、团本/公会/决斗/副职业/金库与分解机平衡

## 变更

- **P0/P1 服务端内存泄漏治理与热路径优化（A01）**：收口会话定时器、战令推送与上下文引用泄漏，修复 `timequeue` 切片槽位残留，新增 `pprof` 并发采样守卫、活会话内存回收器 `memory_reclaimer.go`、`worldmap` 运行时地图投影剥离归档段、瞬时仓储错误处理，并削减拍卖/名望/角色读取热路径分配与缓存怪物经验表。
- **公会名单 `op67` 按在线状态分发与缓存优化（A02）**：区分在线成员列表与资料变更，减少大公会重复刷新与无谓封包重建。
- **团本卡顿治理、装备超链接与安徒恩关图整队撤回（A03）**：补齐小队/攻坚队装备超链接与跨频道查成员，打开团表时延后非必要的同步全量 `mode8` 外观推送消除卡顿，并修复安徒恩关图整队撤回逻辑。
- **技能与黑暗武士防漏洞修复（A04、A05）**：阻止地下城内切换技能页与退点重置技能冷却；截断黑暗武士默认连招段数上限并仅补种缺失技能页。
- **账号金库锁格与蓝锁保护（A06）**：禁止蓝锁物品存入账号金库，支持账号金库格子锁定并在整理时避开锁定格。
- **决斗场全链路与副职业商店深度修复（A07–A11）**：按角色隔离风铃训练链并恢复道场教学技能；统一竞技场奖励绑定与按槽位扣材料；精确识别一键换装穿戴请求；修复阿尔伯特偷学扣退点、决斗升段与当前频道段位刷新；修复决斗场第二页加点与场内外技能指令/锁定选项隔离；完成决斗专用角色创建/隔离/转正生命周期闭环（保持原生 PVF 等级与初始装备，不含私有定制礼盒）；补齐个人决斗战绩 `op374`、APC 匹配、斗兽场状态同步 `op609`/`op526`，以及副职业商店 0 耐久自动关店与精确错误码映射。
- **结婚/拍卖/异界气息掉落与 WebView Gzip 加速（A12–A14）**：修复结婚胶囊/邀请函崩溃与拍卖行品级检索下拉补全；按 PVF 判定新掉落装备异界气息并支持黄金清除卷轴独立处理与净化 204 应答；仅对游戏内 WebView 路径（`/fame-rank`、`/api/fame/`）启用 Gzip 压缩加速，保持 `/api/account/*` 与管理接口未压缩。
- **个人分解机 1–11 级逐级收益平衡与红字分解门槛（B06）**：完善 `modules/dnf/disjoint/additional.go` 与 `expertjob` 个人分解机 1–11 级逐级收益分布及红字装备分解门槛。

## 验证

- **离线与合规检查**：`scripts/check_channel_table.py`（120 频道通过）、`scripts/ci/changelog_fragments.py check --base origin/master` 通过，新增代码 19 类私有/敏感关键词扫描 0 命中。
- **101 Linux 容器实测（`raid-public-feedback:module-seed34`、`GOFLAGS=-mod=readonly`）**：
  - `go mod verify`、`go list ./...`、全量 `go vet`（`cmd/server/{control,dnf90,doctor}`、`internal/app/dnf90`、`internal/services/dnfbridge`、`internal/modules/dnf/...`、`internal/platform/{timequeue,app}`）全绿；
  - `internal/platform/{timequeue,app}`、全量 `internal/modules/dnf/...`（含 `channelcatalog`、`festival`、`repository/memory`、`repository/mysql`、`expertjob`、`pvp`、`quest`、`guild`、`inventory`、`worldmap` 等）及 `cmd/server/{control,doctor}` 全绿；
  - `internal/services/dnfbridge` 全包回归及修正后 23 项定向/新增回归测试（`-count=1`，含 `TestShutdownGameSessionEventsReleasesRealSessionLifecycle`、`TestBatch20261226*`、`TestWithWebviewPathsGzip*`、`TestCurrentPVPPracticeNativeLifecycle` 等）全绿；
  - `sh build.sh linux amd64 server` 正式构建通过：`dist/linux-amd64/DNF90Server`（`81,298,251` B，SHA-256：`32b3270af7ae2a1b29b4f93348c92bd8b382e31bff87f47551d8f55d15c281c0`）。
