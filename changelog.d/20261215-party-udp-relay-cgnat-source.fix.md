---
category: 功能修复
---

# 修复 CGNAT 异出口环境下内嵌组队 UDP 中继源校验拒包

## 变更

- 修复 `go-server/internal/services/dnfbridge/party_udp_relay.go` 在内嵌 UDP 中继模式下强制要求 UDP 源 IPv4 与游戏 TCP 会话 IPv4 完全一致，导致运营商 CGNAT 多出口（TCP/UDP 出口 IP 不同）玩家所有组队握手包被按 `source_mismatch` 丢弃、无法组队的问题。
- 在保持权威 TCP IPv4 优先锁定与防单包扫描/劫持的前提下，允许未学习的独占有向腿在 5 秒握手窗口内收到同一异源 IPv4 连续 2 个有效数据报后锁定该 IPv4 及端口（与独立 v2 中继行为对齐，支持同 IP 下 Symmetric NAT 端口重绑，锁定后拒绝第三方 IPv4，且权威 TCP IPv4 到来时可立即抢占锁定）。
- 转发目标改为读取原子打包的 `(IPv4, port)`（保持 0 堆分配热路径），并在非热路径观测日志与收腿汇总中补充 `party UDP relay alternate source learned` 与 `alternate_source_legs`。

## 验证

- Linux Docker 环境实跑通过 `go mod verify`、`go vet ./internal/services/dnfbridge/... ./internal/partyudprelay/...`、`dnfbridge` 组队/PVP 中继定向回归单测（`-count=1` 全部 34 项测试通过，含新增 CGNAT 异源学习、TCP 权威抢占、交替单包拒收及 `forwardDatagram` 0 分配断言）、`internal/partyudprelay/...`（5/5 通过）以及 `GOOS=linux GOARCH=amd64` 正式服务端构建。
- 线上部署与真实 CGNAT 玩家联机验收待合入发版窗口后执行。
