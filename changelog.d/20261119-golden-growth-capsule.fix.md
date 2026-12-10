---
category: 功能修复
---

# 宇尤的黄金成长胶囊：按运行时 PVF 认领动作号、目标等级改为 90 并原子结算

## 变更

- 宇尤的黄金成长胶囊（物品 490702738，PVF `stackable/cash/chn_490702738.stk`）现在真正生效。
  它走 class1/op515（`CmdPacketUseStackableAction`）的 19 字节动作帧
  `i16 槽位 / u8 列表 / u32 保留 0 / u32 动作号 / u32 职业分支 / u32 保留 0`。
  普通升级券的 op418 不是这个入口，两个入口互不借用成功包。
- **动作号不再只信一个数字。** 客户端发送点的动作号取自道具定义（本构建 `[esi+0x550]`，
  来自 `[itemdef+0x444]`，由 PVF 加载期 token 决定），发送点没有常量，静态无法证实「就是 190」。
  因此分两层：
  - 登记号 190 走严格解码（短/长包、错误列表、负槽位、非零保留位、越界分支全部拒绝，
    分支先按完整 `u32` 判 0..15，257 不会被截断成 1）；
  - op515 链尾兜底：动作号不在任何已登记动作里、19 字节帧合法、且槽位实物在运行时 PVF 里是
    `[action type] [jumping lv]` 时，按 PVF 认领并执行同一套结算。任一条件不满足就让给既有 handler，
    169/164/148/88/194 等动作不受影响。
  - 未登记动作号会记一条 `game-stackable-action-unhandled` 事件（含真实 `action_index` 与包长），
    兜底命中会记 `game-golden-growth-capsule-unregistered-action`，便于按日志核对客户端真实行为。
- **目标等级改为 90。** PVF 原文是 `[levelUpByTable] 1 10 85`（目标 85），本服运营要求升到 90。
  目标等级仍从 PVF 读，规则是「高于使用区间上限且不超过本服等级上限 90」；本服通过
  `currentGoldenGrowthCapsuleTargetPolicy` 把 490702738 抬高到 90，并在日志里记
  `target_source=server_policy`。PVF 若自带私有字段 `[private level target]` 则以 PVF 为准
  （该字段在本服已有先例：`stackable/private_beta012/990029201.stk` 用 `[private level target] 90`）。
  运营表只抬高、不回落，PVF 目标更高时以 PVF 为准。客户端道具说明里的「Lv85」文案不随服务端策略变化。
- 新增运行时 PVF 定义校验 `currentGoldenGrowthDefinition`：只接受已核实的 `[stackable type] [etc]`、
  `[action type] [jumping lv]`、四 token 的 `[increase status type] [levelUpByTable] a b c`；
  `[maximum level]` 必须等于 `a..b` 的上限 `b`；目标必须高于 `b` 且不超过 90；必须声明职业适用范围与
  `[seria room]`。出现白名单外的段（`[usable period]`、`[cool time]`、`[impossible contents]` 等）
  明确拒绝并记录原因，不再静默忽略。
- 新增领域结算 `inventory.ApplyGoldenGrowthCapsule`：在同一 `CharacterSettlement` 事务里重读角色、背包、
  技能与任务账，重新核对账号归属、数量、锁定、期限、职业、等级与 PVF 路径，按真实成长表取目标等级起点
  累计经验，重建职业默认技能与 SP/TP，改 `grow_type`，关闭冲突的职业选择任务，按真实任务目录授权剧情跳过，
  并只扣一枚胶囊。任一保存失败或提交前绑定变化全部回滚。
- 职业分支只走已核实的转换规则：目标分支必须真实存在于当前职业的 PVF profile（`ResetGrants` 校验）；
  请求里的分支为 0 时不强行转职（角色到 90 后按正常转职任务走），非 0 时未转职角色走任务转职同一前置、
  已转职角色走已核实的转职变更规则并保留觉醒段。客户端不能借请求体指定任意 `grow_type`。
- 提交后才发成功应答（`BuildStackableActionAck(slot, list, 动作号)`，回显客户端动作号），失败用
  `BuildStackableActionFailure(..., 1)`；失败不扣胶囊、不改等级。刷新顺序为：来源槽位 → 角色资料与场景本体
  → 绝对经验/点数 → 已提交技能 → 任务快照，并再次确认会话仍绑定同一角色。
- 新增历史数据修复 `inventory.ReconcileGoldenGrowthCapsuleQuests`：只处理有真实、已持久化胶囊使用授权记录
  且职业选择任务仍挂着的角色，核对来源物品 490702738、账号、角色、职业成长段与授权截止等级
  （已核实边界 84→85 级、89→90 级），修完写 `golden_growth_profession_choices_v1` 标记；无授权不修，
  重复刷新不再改任务账。等级不是授权。
- 新增任务族自动完成 `quest.PlanQuestFamilyAutoClear`，并接入胶囊结算与历史修复：
  - **主线**：走既有剧情跳过，截止「目标等级 - 1」，保留前置、分支、碰撞与 Question 类任务；
  - **深渊派对**：只归档 `[reward type] [hell challenge]` / `[inferno challenge]` 的任务（本版没有深渊
    派对运行时，不发放任何计数、道具或货币）；
  - **左右槽与耳环**：只认 `[reward type] [slot expansion]`，按 PVF 索引把位 OR 进 `ex_equip_slot_stat`
    （0=辅助装备/左槽、1=魔法石/右槽、2=耳环），并沿 `[pre required quest]` 把整条链走完
    （耳环第一环 2635 本身没有 `[reward type]`，只看奖励类型会让整条链一条都完不成）。
  三族共用同一门槛：转职任务、Question 类、事件任务、要求宠物/专家职业的任务一律不动，不发道具/金币/
  经验。历史修复对这三族使用独立标记 `golden_growth_quest_families_v2`，老角色登录后补一次即幂等。
  胶囊提交后若开了槽位，额外发一次槽位快照，客户端不用重登就能看到左右槽/耳环。
- **主线改为全量归档**（`CompleteAll`）：实测真档 774 条主线候选里，保守规则（要求前置已完成、
  `[exposed by npc]` 非 0、奖励普通）只完成 32 条，剩下 620 条被「前置未完成」挡住——前置里混着
  129 条转职/觉醒任务。全量归档不再要求前置，转职/觉醒任务也归档，但**觉醒必须真正落地**：
  任务计划交出 `AwakeningStages`，胶囊在同一事务里按段推进成长段（0→1→2）并补发技能，再按新段
  重新规划一次以收进二觉任务。实测同一角色可归档 647 条；剩下的 126 条属于其它职业/分支
  （`character_mismatch`），2 条 Question 类，本来就不该完成。专家职业线（`job_change_quest 20`）
  与事件/每日重复任务仍然不动。
- `[need material] 490702726 8` 仍是商店兑换价，使用胶囊不再二次扣材料，也不改金币等无关资产。
- 期限按北京时间解释：`[expiration date] 2028-12-31 06:00:00` = Unix 1861826400；实例先走共用 PVF 投影与
  历史节日续期白名单（旧实例 1542232800 → 1861826400，已含本物品），再用实例字段判过期。

## 验证

- `gofmt` 干净；`go vet ./internal/modules/dnf/inventory/... ./internal/services/dnfbridge/...` 通过。
- `go test ./internal/modules/dnf/inventory/...` 通过；`go test ./internal/services/dnfbridge -run GoldenGrowth`
  全部通过；Linux 正式构建通过（`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags timetzdata
  -buildvcs=false -mod=readonly -trimpath ./cmd/server/dnf90`，产物 76,175,459 字节量级）。
- 新增用例：动作帧解码（短/长包、错误动作号、非零保留位、分支 16/257/uint32 上限）、未登记动作帧兜底判定
  与「已登记动作不许被兜底抢走」、用运行时 PVF 原文断言区间 1..10 / 目标走策略抬到 90 / `[private level target]`
  优先 / 10 类拒绝（目标落区间内、目标超上限、`[maximum level]` 不一致、错误 action type、三 token 结构、
  缺赛丽亚房间、未知段、`[usable period]`、非 `[etc]`、无可用职业）、ACK 布局（成功 8 字节 / 失败 6 字节）、
  修复边界与修复闸门（无授权不开事务、标记幂等、未审计截止等级不修、跨账号拒绝）。
- 任务族新增用例：耳环链整条归档且位为 0x10、左右槽位 OR 不丢已有位、深渊派对只归档不发资产、
  转职/Question/事件任务被门槛挡住、主线遵守 cutoff（89 级以内归档、90 级保留）、重复执行为零改动。
- 整包 `go test ./internal/services/dnfbridge` 仍只有 5 个既有失败（expiration / raid map ×2 / skill slot /
  stack grant），与本次改动无关。
- 未完成项：本贡献只含服务端与说明，没有改 PVF、客户端或接收位，也没有部署。客户端动作号的真实值需由
  `game-stackable-action-unhandled` 事件确认；客户端道具说明里的「Lv85」文案要等服务端与客户端同时换上
  改过 `[levelUpByTable]` 与 `[explain]` 的 PVF 才会同步。实机验收（赛丽亚房间 1/10 级使用、双技能页、
  黑暗武士与缔造者分支、并发只成功一次、保存阶段注入失败回滚、重登一致）需在隔离环境按验收清单执行。
