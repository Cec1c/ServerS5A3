---
category: 功能修复
---

# 公开史诗之路持续累计、服务端 Wave3/4 性能优化与搭建文档修正

## 变更

- 史诗之路（350）与史诗之路累计通关奖励（216）升级为跨周期持续累计机制（E01–E03），支持旧期/本期进度合并迁移，以及已领取状态与回放的幂等保护（E04/E05 已由 PR #143 合入主干，本次同步核验）。
- 公开服务端 Wave3/4 性能增量（F02–F15、F18–F22）：涵盖角色外观/身份/状态/镜像只读窄读、账号 metadata 与背包/仓库槽位窄投影、任务状态头与存在性窄读、装备条目子集读取、宠物与 settings 联表窄读、请求级 memo 转发、SQL 观察与行扫描降耗、事务预锁优化、公会快照去 JSON 复制与包日志热路径守卫，以及团本扣票事件循环刷新、个人翻牌防重、队友怪物经验批处理、过场跳过轻量校验和超时空空闲广播抑制。
- 修正公开仓库搭建文档与构建脚本的过期及冲突项：`build.sh` / `build.bat` / `Docs/BUILD_AND_DEPLOY.md` 为 `DNF90Server` 补齐 `-tags timetzdata`；`BUILD_AND_DEPLOY.md` 手动 `prepare` 补全 `--client-dir`；更新 `README.md`、`Docs/BUILD_AND_DEPLOY.md`、`Docs/DOCKER_RUNTIME_REFERENCE.md`、`Docs/DOCKER_LOCAL.md`、`AGENTS.md`、`Docs/GM_STANDALONE.md`、`Docs/REMOTE_TEST.md` 与 `docker-server.redacted.env` 的活动表、开关清单、公网 `--public-host` / 回环端口提示、验证命令、2026-11-27 资源边界及历史样例标注；`resource-recipes/selected-native-20261123/verify_bundle.py` 兼容 Python 3.10+。

## 验证

- 在 Linux 容器环境执行依赖边界检查、`go mod verify`、`go list`、`go vet`、受影响模块及 `dnfbridge`/`mysql` 回归测试与 Linux `amd64` 正式构建，并在 GitHub Actions CI 完成核验。
