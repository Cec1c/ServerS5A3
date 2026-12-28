---
category: 功能修复
---

# 史诗制作器合成产物不再落回刚扣空的材料格（修复客户端不刷新该格）

## 变更

- `go-server/internal/modules/dnf/dungeon/pickup_owner.go`：`PickupItemPlacement` 新增 `ExcludeSlots map[int16]struct{}`，`PlacePickupItem` 在合并既有堆栈与占新格两个循环中都跳过被排除槽位。
- `go-server/internal/services/dnfbridge/dungeon_drop_pickup.go`、`cera_shop_grant.go`：新增 `addCurrentDungeonPickupToInventoryExcluding`、`grantCurrentCeraShopProductExcluding` / `...AtExcluding` 变体，原函数委托新函数（`excluded=nil` 时行为不变）。
- `go-server/internal/services/dnfbridge/epic_production.go`：`commitCurrentEpicProductionCompound` 记录本次合成扣空的主背包材料格，产物发放时排除这些格；若材料页（含快捷格）除被扣空格以外确实没有空位，退回旧行为（同格发放），不让合成失败。
- 原因（2026-12-19 现场）：制作普通催化剂时 `凯丽的杂物×800` 在 `0:151` 被扣光，产物落回 `0:151`，`op14` 物品更新只剩"同一格直接换物品"一行，客户端不刷新该格（DB 已是催化剂×1，重选角色后恢复正常）。官方抓包（`TestDoc136RealPVFNativeCapturedCompound`）中产物落在别的空格，`op14` 是"材料格空行 + 产物新行"两行。

## 验证

- `gofmt` 无输出，`go vet ./internal/services/dnfbridge ./internal/modules/dnf/dungeon` 通过。
- 新增 `TestCommitCurrentEpicProductionCompoundGrantAvoidsVacatedMaterialSlot`（材料页 `121..150` 占满 + `0:151` 凯丽的杂物×800，断言两行更新、产物落 `0:152`）与 `TestCommitCurrentEpicProductionCompoundFallsBackWhenNoOtherFreeSlot`（材料页全满时退回同格发放、不失败），`go test ./internal/services/dnfbridge -run "EpicProduction|CeraShop|EmptySlot|DungeonPickup|PickupItem" -count=1` 通过。
- 全量 `go test ./internal/services/dnfbridge ./internal/modules/dnf/dungeon ./internal/modules/dnf/itemplacement` 结果见部署记录。
