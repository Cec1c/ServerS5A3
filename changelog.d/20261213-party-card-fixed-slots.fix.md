---
category: 功能修复
---

# 普通副本翻牌沿用成员固定槽位

## 变更

- 官方 24.9 普通副本使用本局队伍的固定槽位投影奖励、黑钻额外牌和翻牌人。成员中退形成空位时，已选牌位与翻牌人仍分别记录。
- 保留选牌资格表、赛制奖励与旧档行模型。

## 验证

- `TestDungeonFixedCardRowsAndReplay` 和 `TestDungeonFixedCardAutomaticCollision` 检查四个单人幸存槽、两组空位、手动和自动碰撞、队友视图、双行重放入账和 op70 字节。
