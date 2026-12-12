---
category: 功能修复
---

# V219 新版名望、全服排行、独立只读端口与开源双包配方

## 变更

- 增加可配置的 8 项名望评分与 `FAM1` 快照（写入 `CFR1[0x1E0..0x1FF]`），保留 `CFR1[0x50..0x67]` V218 旧战力字段实现双向无崩溃兼容；默认 `ExcludedAccountIDs` 为空，零新增数据库表。
- 增加纯 `FMRK` / `INVR`（`C1 / 0x7f05`）排行协议、独立短期 HMAC 签名器、排行榜页面与只读 HTTP 独立监听端口；账号、管理和补丁接口保持严格回环隔离。
- 角色快照采用 2 秒短缓存，角色/装备状态更新立即失效；环境变量 `DNFBRIDGE_PRIVATE_COMBAT_CACHE_TTL_MS=0` 可关闭缓存。
- Docker 配置生成器 `deploy/docker/manage.py` 增加可选 `webview_public_port` 和 `webview_public_base_url`（校验保留端口冲突），补登 V218 Pack B Dec-05（`b04b5a4d...`）并登记 V219 最终双包 `DNF.exe` 摘要（Pack A `1cfb21eb...`、Pack B `ae61fffd...`）。
- 新增开源可复现 V219 客户端名望补丁配方 `resource-recipes/20261212-fame-v219/`（6 文件：可读汇编补丁器、静态/Unicorn/PE 映射校验器、3 份纯净 UTF-8 XUI 与说明），并新增 V219 双版本部署文档 `Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md`、更新 `Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261204.md` 归档口径与 `README.md`。

## 验证

- Go 1.26.5 服务端名望/仓储/bridge 回归：核心名望评分、排行榜、独立只读端口、HMAC 签名、缓存失效与 V218/V219 双向兼容测试通过；使用 V218 Pack A/B 真实 `Script.pvf` 的附魔名望真 PVF 测试均通过；全量 Linux 测试与正式构建由 GitHub Actions Linux CI 复验。
- V219 客户端双包自动化验证：Pack A 与 Pack B `DNF.exe` 均通过 0 未授权字节变更、104 处 Capstone 分支校验、45 项 Unicorn 仿真、Windows `SEC_IMAGE_NO_EXECUTE` 映像映射与 139 文件全量隐私扫描（0 泄露）。
- Docker 配置生成器回归（含 V219 Pack A/B 自动配对、V218 Dec-05 兼容与 `webview_public_port` 端口隔离/冲突拒绝）、服务端/GM 边界检查、120 频道表基线检查及 changelog 校验全部通过。
