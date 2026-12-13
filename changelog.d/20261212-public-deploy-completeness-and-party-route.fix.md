---
category: 功能修复
---

# 补齐公开 Docker 部署开关、预检工具兼容性与组队区服默认配置

## 变更

- 在 `deploy/templates/docker-instance.recommended.json` 中为配套新实例默认设置 `"channel_advertise_server": 1`（生成 `DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX=1`），对齐配套 V176–V219 客户端 `.prsafe` 全部 5 处组队记录保护/修复补丁（`0x06EC5007`、`0x06EC50E3`、`0x06EC5207`、`0x06EC52A4`、`0x06EC52B8` 均要求 `route == 1`）以及客户端公会创建区服下拉框（`1..249`）。既有旧实例省略该键时 `manage.py` 仍保持 `0` 不破坏既有登录器；文档同步补充登录器 `ChannelServerId=1` 协同说明。
- 在 `deploy/docker/manage.py` 的 `RUNTIME_COMPATIBILITY_VALUES` 补齐 `DNFBRIDGE_UPGRADE_ROOM_REPLY`（`native`/`reference_drop`/`echo_failure`）、`DNFBRIDGE_PVF_IMAGE`（`auto`/`on`/`off`/`true`/`false`/`1`/`0`）、`DNFBRIDGE_EVENT_QUEUE_SIZE`（`32`–`2048`）与 `DNFBRIDGE_FAME_RULES_PATH`（容器内受限 `.json` 路径）四项白名单与校验；`prepare --pvf` 自动带入同目录 `Script.pvf.img` 并记录 `pvf_image_sha256` 到 `manifest.json`；修正旧 `DNF90GM` 提示链接为 `PurpleMagic` 并清理重复的 `main_quest_exp_*` 校验。
- 修复 `go-server/cmd/server/doctor/main.go` 硬编码要求 `root@` MySQL 账号的问题，改为保留数据库名校验与临时表写权限验证以兼容标准 Docker 最小权限 `dnf` 数据库账号；同时在 `deploy/docker/Dockerfile` 中将 `DNF90Doctor` 一并打入运行镜像 `/usr/local/bin/`。
- 更新 `README.md`、`Docs/DOCKER_RUNTIME_REFERENCE.md`、`Docs/BUILD_AND_DEPLOY.md`、`Docs/GUILD_FOUNDATION.md` 与 `deploy/templates/docker-server.redacted.env`：修正 `wedding_gender_policy` 默认值（`opposite_only`）、补充 `channel_advertise_server=1` 与 `.prsafe` 组队补丁排障条目、补充 `tools/rust-pvf-imgc`（`pvf-imgc`）离线镜像使用说明、`--init` 容器下通过 `docker top` / `pidof DNF90Server` 核对进程环境，以及 V219 客户端强化直播间回退开关说明。

## 验证

- 在 Linux 环境运行 `deploy/docker` 全部 Python 单元测试（含推荐模板 `channel_advertise_server=1`、四项新增 `runtime_compatibility` 开关正反向校验、同目录 `Script.pvf.img` 自动复制与回写 `manifest.json`）。
- 在 Linux 环境运行 `go test -count=1 ./cmd/server/doctor/...`、`go vet ./cmd/server/doctor/...`、`scripts/check_channel_table.py` 与 `scripts/ci/changelog_fragments.py check --base master`。
- 推送 PR 经 GitHub Actions `Verify`（`scope`、`linux`、`tooling`、`container`、`required`）全部通过。
