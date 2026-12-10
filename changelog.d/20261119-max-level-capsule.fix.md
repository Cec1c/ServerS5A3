---
category: 功能修复
---

# 满级胶囊（990029201）补齐任务与槽位，并把历史修复扩到它

## 变更

- **满级胶囊不再留下半成品角色。** 这枚道具走 class1/op418 的 `[action type] [level up ticket]`
  私有绝对目标（`[private level target] 90`，1~89 级可用），一次把角色抬到 90。
  原来它只走保守剧情跳过：真档 774 条主线候选只完成约 32 条（620 条卡在含转职/觉醒任务的前置上），
  左右槽/耳环不开、深渊派对任务不归档。现在在同一个角色结算事务里追加任务族全量归档：
  - 主线（不再要求前置已完成）→ 实测同一角色可归档 647/774 条，剩余 126 条属其它职业/分支、
    2 条 Question 类；
  - 深渊派对 `[hell challenge]`/`[inferno challenge]` 任务归档（不发任何计数/道具/货币）；
  - 左右槽/耳环 `[slot expansion]` 任务按 `[pre required quest]` 闭包归档并 OR 位进 `ex_equip_slot_stat`。
- **转职/觉醒任务受保护。** 这枚券不改 `job`/`grow_type`、也不做觉醒，若把转职/觉醒任务一并标完成，
  玩家会被堵死转职路。新增 `IncludeProfessionQuests`：只有「同一次结算里真的落地了成长段」的调用方
  （黄金胶囊选了分支、并已 rebuild 技能与觉醒）才归档这些任务；满级胶囊保持不动。
  真档实测这些任务的等级窗口是 转职 `15/20~99`、一觉 `50~99`、二觉 `75~99`，90 级仍然能接能做。
- **刷新补两项。** 私有目标券开出槽位后补发 `sendCurrentFinishQuestSlotExpansionMode1Snapshot`
  （否则要重登才看到左右槽/耳环）；任务快照改用真正落库的任务账并带上任务族补齐的 id
  （否则主线完成要重登才显示）。
- **历史修复扩到满级胶囊。** 授权来源白名单从「只认 490702738」改为
  `{490702738 黄金成长胶囊, 990029201 满级胶囊}`，截止等级边界仍只放行 `{84, 89}`，
  标记升到 `golden_growth_quest_families_v3`（老角色登录重跑一次）。
  同时加保护：**未转职角色（分支 0）跳过职业任务清理**，只落标记，避免删掉玩家唯一的转职入口。
- 排查结论另见 `01-说明文档/满级胶囊-排查与修复-20261119.md`：这枚道具在运行时 PVF 里
  **没有任何发放入口**（全档 1,126,605 个文件只有 `stackable.lst` 登记 + 两个感谢礼包的 `[booster info]` 引用，
  而两个礼包自己也无来源）；不在 `itemdictionary`（图鉴查不到，但背包/使用显示正常）；
  `[impossible contents] ban redeemitem` 禁用兑换；失败码恒为 99。
  这些是事实陈述，本次未改 PVF。

## 验证

- `gofmt` 干净；`go vet ./internal/modules/dnf/quest/... ./internal/modules/dnf/inventory/... ./internal/services/dnfbridge/...` 通过；
  `go build ./...` 通过。
- `go test ./internal/modules/dnf/quest/... ./internal/modules/dnf/inventory/...` 通过；
  `go test ./internal/services/dnfbridge -run "GoldenGrowth|LevelUpTicket|Capsule"` 通过。
- 新增用例：`TestPlanQuestFamilyAutoClearProtectsProfessionQuests`（不落地成长段时转职/觉醒任务必须保留，
  落地后才归档；普通主线照常归档）、`TestRealPVFQuestLevelWindows`（真档转职 258 条 / 一觉 287 条 /
  二觉 465 条的等级窗口实测，均 `99` 上限）。
- 真档探针（`DNFBRIDGE_REAL_PVF_SMOKE`）复跑：主线候选 774 → 归档 647；`ExcludeJobChangeQuests` 生效后
  转职/觉醒任务不再被误标。
- Linux 正式构建通过并上线（`8a844171…`），容器 healthy、panic 0。
- 新增真档验收用例 `TestMaxLevelCapsuleFillsQuestsAndSlots`（真档 `Script.pvf` + 真档 `990029201.stk`，
  直接 `DispatchUpper(418, class1, {4,0,0})`）：等级 30→90、`job`/`grow_type` 不变、
  `ex_equip_slot_stat = 19`（三槽）、任务 649/650/2635/2636 完成、转职任务 7803/7807/7810/7814 保持未完成、
  归档任务数 ≥200（实测 633 条族任务 + 11 条剧情跳过）、二次使用被拒且任务账零变化。用例通过。
- 未完成项：这枚道具的**发放方式**仍未定（PVF 内无源）；op418 不重建技能表（只补 SP/TP，靠后续转职/觉醒重建）；
  失败码分级需要先确认客户端读取位，本次未动。
- 已知测试夹具缺口（不是本次回归）：`TestPrivateCapsule012CandidateRealPVFDispatch` 在
  `assertLevelUpTicketActorSnapshots` 处失败，原因是该 fixture 缺少完整城镇角色资料/本体属性；
  其前置的刷新序列断言 `ops[:6] == {14,2,2,1368,37,19}` 通过，结算与落库不受影响。
