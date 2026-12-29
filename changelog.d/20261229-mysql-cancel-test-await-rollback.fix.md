---
category: 功能修复
---

# 同步取消场景事务测试的回滚观测

## 变更

- 为史诗之书、礼包账本、私服副本钱包、副本奖励邮件、活动结算和装备服务的事务测试补齐取消场景的回滚等待：`database/sql` 的后台取消可能先取得事务，调用方返回时驱动 `Rollback` 计数尚未写入。
- 使用驱动 `Rollback` 完成通道建立先后关系，原有恰好一次回滚、禁止提交与锁顺序断言保持不变；不修改生产事务代码，也不跳过用例。

## 验证

- Linux 下（WSL）`go test -count=1 -run 'TestMySQLEpicBookDebitAndAssetsOneTransactionRound9|TestBoosterLedgerMySQLUsesOneLockedTransaction|TestRaidWalletMailboxMySQLUsesOneLockedTransaction|TestMySQLRaidRewardMailboxOnePhysicalTransaction|TestMySQLActivityTransactionRoutingReplayAndRollback|TestMySQLEquipmentServicesOneTransactionAcrossOwners' ./internal/modules/dnf/repository/mysql`。
- 此前 Linux CI 中 `TestMySQLEpicBookDebitAndAssetsOneTransactionRound9/cancel` 出现过 `missing SQL rollback cancel: ... rollbacks:0` 的偶发失败（PR #191 的 CI run），本改动只收敛测试观测时机。
