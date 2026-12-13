---
category: 功能修复
---

# 发布 V220 公开双版本客户端配套配方与白名单，并脱敏历史测试账号与内网地址

## 变更

- **V220 公开双版本客户端配套更新**：
  - 新增开源可复现补丁配方 `resource-recipes/20261212-v220-upgrade-room-fiendwar/`（`patch_dnf_v220.py`、`verify_v220.py`、`README.md`），在 V219 Pack A/B 底座 `.rack` 节全零空洞 `0x07112840..0x071128F8` 叠加凯莉强化直播 74B RX 放行适配器（链回 V219 `0x072F0B00`）与超时空 UDP `FindActor` 空指针防护 / `SetPeerMTU >= 1472` 钳位（零新增节、零体积增长，各改动 144 字节）。
  - 在 `deploy/docker/manage.py` 登记 V220 Pack A（`26026e2b...`）与 Pack B（`b8175d32...`）客户端 SHA-256 自动配对与跨包 EXE/PVF 混搭拦截，并补充对应单元测试。
  - 新增 [Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md) 并同步更新 `README.md` 与 `Docs/DOCKER_RUNTIME_REFERENCE.md`。
- **历史存量脱敏清理**：
  - 将公开仓 28 个历史测试、注释与旧验收文档中的旧测试账号字面量与局域网测试主机地址统一替换为合成测试标识（`dnf:20002` / `dnf:20005`、`192.168.1.50` / `c0a80132`、`PID<qa>`），保持原有协议语义与全部单元测试不变。

## 验证

- V220 双版本客户端：`verify_v220.py` 对 Pack A 与 Pack B 分别通过 0 未授权字节变更、PE CheckSum、Capstone 反汇编、41/41 项 Unicorn x86 仿真及 Windows `SEC_IMAGE_NO_EXECUTE` 映像映射校验；ZIP 完整度与 `SHA256SUMS.txt` 校验通过，已发布至公开 GitHub Release `client-v220-public-dual-release-20261212`。
- 服务端与配置生成器：敏感词与脱敏复扫 0 残留；`scripts/check_channel_table.py`、`scripts/ci/changelog_fragments.py check --base master` 通过；推送 PR 经 GitHub Actions `Verify`（`scope`、`tooling`、`linux`、`required`）全绿。
