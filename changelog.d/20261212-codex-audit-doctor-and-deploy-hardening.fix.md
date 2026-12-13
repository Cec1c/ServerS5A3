---
category: 功能修复
---

# 修复 DNF90Doctor 容器监听地址默认取值并补强 Docker 迁移、PVF 镜像与 P02 回归

## 变更

- **修复 `DNF90Doctor` 在 Docker 容器内默认探测回环地址导致误报失败的问题**：`go-server/cmd/server/doctor/main.go` 改为优先读取容器已注入的 `DNFBRIDGE_CHANNEL_INFO_PATH`、`DNFBRIDGE_CHANNEL_LISTEN` 与 `DNFBRIDGE_GAME_LISTEN_HOST` 作为缺省值（保留显式 CLI 参数最高优先级，未设环境变量时保持原默认值），并新增对应单元测试与监听地址回归；同步更新 `Docs/DOCKER_RUNTIME_REFERENCE.md` 中的容器内自检命令与适用边界说明。
- **补强 `deploy/docker/manage.py` 迁移提示、PVF 镜像原子性与 V219 跨包拦截**：
  - 旧实例执行 `prepare --apply-recommended` 且原配置未显式写 `channel_advertise_server` 时，输出明确的 `0 → 1` 迁移警告并引导协同登录器 `ChannelServerId=1`；同步在 `README.md` 与 `Docs/DOCKER_RUNTIME_REFERENCE.md` 补全迁移对照表及 `DNF90Control` 独立约束说明。
  - 同目录 `Script.pvf.img` 改为临时文件原子复制，按 `PVFIMG01` 头校验与当前 `Script.pvf` 的大小和 SHA-256 一致性；替换 PVF 未提供新 `.img` 时自动清理陈旧 `.img` 并不向 `manifest.json` 写入失效摘要。
  - 新增 V219 Pack A/B `DNF.exe` 与 `Script.pvf` 跨包混搭校验拦截。
- **补齐 P02 回归测试与文档细节**：补充 `wave3_relay_summary_test.go`（验证中继诊断计数不变时不重复刷日志）与 `game_session_events_queue_test.go`（直接断言默认 `512/512` 与显式 `256` 得到 `256/128`）；明确 `party_peer_row_vendor_fields.go` 中历史抓包 `512` 与现行 `1472` 常量说明；补齐 `Docs/CHANNEL_TABLE_DEPLOYMENT.md` 示例的 `--client-dir` 与 `Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md` 的 `HOST_IP` 赋值、V219 74B/78B 配套边界及自定义名望规则路径示例。
- **变更记录勘误**：注记此前已合入的 `20261212-selected-public-fixes-and-perf.change.md` 中部分反斜杠转义受损词条原文应分别为 `forDungeonWithGradeRange`、`tools/rust-pvf-imgc`、`native` 与 `reference_drop`。

## 验证

- 101 Linux：`python3 -m unittest discover -s deploy/docker -p 'test_*.py' -v` 全部通过（含 `channel_advertise_server` 迁移四组合、原子 `.img` 复制与陈旧镜像清理、V219 跨包拦截）。
- 101 Linux：`go test -count=1 ./cmd/server/doctor/...`、`go test -count=1 -run 'TestWave3RelaySummary|TestGameSessionEventQueueSizing' ./internal/services/dnfbridge` 与 `go vet` 全部通过。
- `scripts/check_channel_table.py` 与 `scripts/ci/changelog_fragments.py check --base master` 通过；推送 PR 经 GitHub Actions `Verify` 全绿。
