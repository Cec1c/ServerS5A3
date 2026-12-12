# V219 双版本客户端累计导入包与新版名望部署说明

下载 [V219 公开双版本累计导入包（2026-12-12）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v219-public-dual-release-20261212)。同一个 Release 提供两份**一步到位覆盖累计包**（已内置 V217/V218 全部基础 DLL、NPK 与修复，无需提前安装 V217 或 V218），共用最新 `master` 的同一份 Go 服务端二进制与 Docker 镜像。

## V219 核心新增：新版冒险家名望系统与全服排行

- **8 项名望评分与侧栏面板**：角色侧栏展示当前名望总分、7 档段位（`探索 / 开拓 / 无畏 / 征服 / 战绝 / 英杰 / 武炼`）、8 职业大类×7 段位职业纹章，以及双页 8 项拆解（`装备 / 打造 / 附魔 / 徽章` 与 `装扮 / 宠物 / 勋章 / 收集`），内附名望提升攻略与段位说明弹窗。
- **全服名望排行榜（内置 WebView + 中文输入法支持）**：点击侧栏「全服排行」通过 `C1 / 0x7f05`（`FMRK` / `INVR`）由服务端动态下发带短期只读签名的 `/fame-rank` 地址，在游戏内置浏览器中打开全服名望排行榜（支持段位/职业筛选、分页、高亮当前角色与搜索框中文输入法打字）；客户端不硬编码任何服务器域名或 IP。
- **零新增数据库表**：服务端全服扫描仅只读查询现有 `characters` 表，无 SQL 迁移。默认 `ExcludedAccountIDs` 为空（不排除任何账号），可通过 `DNFBRIDGE_FAME_RULES_PATH` 指向自定义 JSON 覆盖名望权重或按需排除自有 GM/测试号。
- **开源可复现客户端配方**：本次客户端二进制补丁的完整可读汇编构建与自动化校验脚本公开在 [`resource-recipes/20261212-fame-v219/`](../resource-recipes/20261212-fame-v219/)。

## 怎么选包：二选一，一步覆盖直达，共用同一份服务端

| 项目 | Pack A：无剑影纯净版 | Pack B：含剑影完整版 |
| --- | --- | --- |
| 下载文件 | `ServerS5A3-V219-PackA-NoSwordGhost-20261212.zip` | `ServerS5A3-V219-PackB-WithSwordGhost-20261212.zip` |
| 适用选择 | 使用原有职业，不启用剑影 | 使用完整剑影职业与配套资源 |
| ZIP 字节数 | `190,269,332`（约 181.5 MiB） | `1,018,579,455`（约 971.4 MiB） |
| ZIP 成员数（含说明与校验表） | 27 | 106 |
| 游戏载荷 | `DNF.exe`、`Script.pvf`、3 个基础 DLL（`AtlasWorkers101.dll`、`CombatPower.dll`、`DpsMeter.dll`）、20 个 `ImagePacks2` NPK（含新版 88 帧名望 NPK） | `DNF.exe`、`Script.pvf`、`audio.xml`、3 个基础 DLL、69 个 `ImagePacks2` NPK（含新版 88 帧名望 NPK）、5 个 `SoundPacks` NPK、21 个 `Replay`、3 个 `Video` |
| 共用累计能力 | 新版名望系统 + 全服排行 WebView/中文输入；并完整继承 V217/V218 全部公开修复（武器幻化、Win10/11 IME、FPS 不限档、账号统计 V2、罗什 v3、冒险团成长胶囊 C1/1496 确认修复等） | 同左 |
| 剑影增量 | 无 | 完整纯剑影（含 12-05 剑影进图闪退修复、帧率修复、罗什二觉黑屏修复及换图崩溃修复） |
| 启动日志预期 | `sword_ghost_enabled=false` | `sword_ghost_enabled=true` |

> [!IMPORTANT]
> 两包均为面向完整 `official-24.9` 客户端的一步到位累计覆盖包，**不可将 Pack A 与 Pack B 叠加安装，也不可混用 A 的 EXE 与 B 的 PVF**。服务端仍按实际加载的 `Script.pvf` 自动判定 `sword_ghost_enabled`，无需切换分支或分别编译。

## 一步覆盖安装与服务端部署

1. 关闭客户端，做好现有客户端、服务端资源及配置的备份副本。
2. 从 [V219 Release](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v219-public-dual-release-20261212) 下载所选 ZIP 与 `SHA256SUMS.txt`，按下方摘要表校验完整性。
3. 将所选 ZIP 解压后按原相对路径直接覆盖到完整 `official-24.9` 客户端根目录（**无需先装 V217 或 V218**）。
4. 将**所选同包**的 `Script.pvf` 与 `DNF.exe` 放到服务端资源目录（如 `/srv/dnf-assets`）；若使用独立 GM，也应同步使用同一份 `Script.pvf` 重新生成索引。
5. 拉取最新 `master` 构建镜像并执行 `prepare` / `up`（`manage.sh prepare --client-dir` 会识别 V219 Pack A/B 及历史 V218 A/B 的 `DNF.exe` 摘要，并拦截 V219 A/B EXE 与 PVF 跨包混搭；仍建议按下方摘要表双向核验两件资产）：

```sh
HOST_IP=192.168.1.50   # 替换为服务器网卡实际私网 IPv4
git pull --ff-only
sh deploy/docker/manage.sh build
sh deploy/docker/manage.sh prepare \
  --pvf /srv/dnf-assets/Script.pvf \
  --client-dir /srv/dnf-assets \
  --channel-info go-server/internal/services/dnfbridge/testdata/channel_info.etc \
  --host-ip "$HOST_IP"
sh deploy/docker/manage.sh up
sh deploy/docker/manage.sh status
```

> [!NOTE]
> **V219 客户端配套边界说明**：当前公开 V219 Pack A/B 客户端**尚未内置**凯莉强化直播间 74B RX 放行补丁及超时空 UDP 78B 空指针防护客户端补丁。服务端默认以 `DNFBRIDGE_UPGRADE_ROOM_REPLY=native` 开启强化直播协议；如使用 V219 客户端遇到强化直播异常，可在 `runtime/docker/instance.json` 的 `runtime_compatibility` 中显式设置 `"DNFBRIDGE_UPGRADE_ROOM_REPLY": "reference_drop"` 并重跑 `up`。如需自定义名望规则，可将修改后的 JSON 放到宿主机 `runtime/docker/server/configs/fame_rules.json`（对应容器路径 `/runtime/configs/fame_rules.json`）并在 `runtime_compatibility` 中设置 `"DNFBRIDGE_FAME_RULES_PATH": "/runtime/configs/fame_rules.json"`。

### 开启全服名望排行榜独立只读端口（推荐）

`prepare` 默认把 `7001`（频道引导）、`17002`（账号/注册 API）与 `18111`（管理接口）严格限定在 `127.0.0.1` 回环，不直接对外暴露。为让局域网或公网玩家点击侧栏「全服排行」正常打开 `/fame-rank` 且不暴露任何账号/管理接口，请在 `runtime/docker/instance.json` 中配置独立只读端口：

```json
{
  "webview_public_port": 17003
}
```

- 随后重跑 `sh deploy/docker/manage.sh prepare` 与 `sh deploy/docker/manage.sh up`，并在宿主机防火墙/云安全组放行 TCP `17003`。
- 该端口由独立 HTTP mux 提供服务，**仅**暴露 `/fame-rank`、`/fame-rank/badge/*` 与 `/api/fame/leaderboard` 三条只读路由；账号、注册、补丁与管理接口继续严格隔离在 `127.0.0.1:17002` / `18111`。
- 若经由域名反代或 NAT 转发提供服务，可额外配置 `"webview_public_base_url": "https://fame.example.com"`（须与非零 `"webview_public_port"` 配合使用，且必须为不含路径和凭据的 HTTP/HTTPS 源地址，该域名只代理排行端口）。
- 未配置 `webview_public_port` 时，本机单机调试会自动回退至本地 `account_api` 端口；局域网/公网场景下应显式启用 `webview_public_port`。

## 与 V218 的双向兼容说明

V219 服务端将新版名望数据写入 `CFR1[0x1E0..0x1FF]`（`FAM1` 扩展块），并**完整保留 `CFR1[0x50..0x67]` 原旧战力字段不覆写**：

| 客户端 \ 服务端 | V218 旧服务端（无 `FAM1`） | V219 新服务端（含 `FAM1` 且保留旧战力槽） |
| --- | --- | --- |
| **V218 客户端** | 正常显示旧战力 | 正常显示旧战力（兼容无异常） |
| **V219 客户端** | 侧栏正常打开、名望显示 `--`（无崩溃）；点击「全服排行」被旧服忽略 | 完整显示 8 项名望、7 档职业纹章及 `/fame-rank` 全服排行榜 |

> 若此前在 2026-12-04 下载过早期 V218 Pack B（`DNF.exe` 为 `670f9d23...`）并遇到剑影进图闪退，直接覆盖 V219 Pack B 即可一步同时获得 12-05 剑影进图热修与新版名望系统。

## 字节数与 SHA-256

| 文件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `ServerS5A3-V219-PackA-NoSwordGhost-20261212.zip` | 190269332 | `41b67683cc4154d7e9bc23767b1718bab06ae639c8c05855c5b81c3ce3965243` |
| `ServerS5A3-V219-PackB-WithSwordGhost-20261212.zip` | 1018579455 | `0a7dbf3987e7f7703e3b15754ecfb647ea1611cf75efb7005d43269de161bd23` |
| Release `SHA256SUMS.txt` | 2450 | `95a6dfff16a51457a0c0385c141cfa889ac0d9e72b5555d4d5a09e1f146668c3` |
| Pack A `DNF.exe` | 113922048 | `1cfb21eb2e26f5ef2d4b684113580b4de05ac7299aba2b4c5e320ef9e7909493` |
| Pack A `Script.pvf` | 131912945 | `7ae3ce7cdd178152322d3c40e3518a907c82b33b17d413d302b0e40ec875dcd5` |
| Pack B `DNF.exe` | 114200576 | `ae61fffd92fae795f29f28c2869c66b293592fe9f59eb7698321737dbda7f304` |
| Pack B `Script.pvf` | 134084704 | `ac205ae191ab99f6fd6ad96d3093e948df0cde769197c22521b5fcc4066e8f18` |
| 共享名望 NPK（`ImagePacks2/sprite_interface_private_features20261113.NPK`） | 209370 | `61cc809ab3f2fb335f12af38e8ce1f49374471ec35b728ed249cdffc451c3f88` |

在下载目录执行 `sha256sum --check SHA256SUMS.txt`（Windows 可用 `certutil -hashfile <文件名> SHA256`）即可核验完整包摘要；解压后包内另附 `SHA256SUMS-PackA.txt` / `SHA256SUMS-PackB.txt` 用于核对全部包内成员。

## 已完成的验证

- **客户端自动化验证**：两份 V219 `DNF.exe` 分别由公开配方 [`resource-recipes/20261212-fame-v219/patch_dnf_fame.py`](../resource-recipes/20261212-fame-v219/patch_dnf_fame.py) 从对应 V218 底座纯净生成，通过 0 未授权字节变更校验、104 处相对跳转 Capstone 反汇编核验、45 项 Unicorn x86 协议/绘制/锁仿真测试、Windows `SEC_IMAGE_NO_EXECUTE` 映像映射校验，以及 139 项文件全量隐私/硬编码外链扫描（0 泄露）。对比 V218 累计包，仅变动 `DNF.exe` 与名望 NPK 两个游戏文件。
- **服务端与配置生成器验证**：通过名望评分、排行榜查询、HMAC 短期签名、独立只读端口隔离、V218/V219 双向兼容及真实 Pack A/B `Script.pvf` 附魔解析回归，并通过 Docker 配置生成器 V219 Pack A/B 自动配对与端口冲突测试及 Linux CI 全量验证。
