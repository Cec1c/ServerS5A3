---
category: 功能修复
---

# 修复高等级黑暗武士开启第二技能栏后连招初始化失败断线

## 变更

- 修复 `darkknightcombo.buildDefaultPage` 遍历 PVF `[combo set]` 生成默认连招时未去重且未按 `MaximumStageCount`（5 段）截断的问题，避免高等级黑暗武士已学子技能超过 5 个时触发 `ErrPageBlockInvalid`。
- 新增 `darkknightcombo.BuildDefaultPage` 并在 `dnfbridge.loadDarkKnightComboPages` 补种缺失技能页时仅构建缺失页，不再重复重建已保存页（如已有自定义 `page_0`）。
- 补齐 `darkknightcombo` 与 `dnfbridge` 回归单测，覆盖超过 5 个已学子技能截断与开启第二技能栏补种 `page_1` 场景。

## 验证

- 通过 `internal/modules/dnf/darkknightcombo` 全量单测、`internal/services/dnfbridge` 黑暗武士连招相关单测、`go vet`、`go mod verify` 与 `GOOS=linux GOARCH=amd64` 服务端构建；生产环境另已完成受影响角色线上数据救急解锁，代码随下批正式发布上线。
