---
category: 功能修复
---

# 团本终局通关黄字可选播报

## 变更

- 安徒恩、卢克和超时空的终局周结算成功后，可通过原生 626 协议发送通关黄字。每场结算消费一次播报意图。
- 服务端默认关闭。设置 `DNFBRIDGE_RAID_CLEAR_ANNOUNCEMENT=raid` 向本次结算中在线的参与者发送，设置 `DNFBRIDGE_RAID_CLEAR_ANNOUNCEMENT=all` 向同一服务进程所承载的各频道在线角色发送。
- 来源为 duduqingrangyirang 的 [PR #108](https://github.com/Cec1c/ServerS5A3/pull/108)。

## 验证

- 回归覆盖五种包体、长团名编码边界、事务回滚与重试、并发去重、会话替换、默认关闭和播报范围。游戏内黄字显示待验收。
