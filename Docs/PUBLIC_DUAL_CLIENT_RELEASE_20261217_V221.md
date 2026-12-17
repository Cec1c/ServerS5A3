# V221 双版本客户端累计导入包（团本战况表/团长技能 + 剑魔平 A 重挂 + 女圣职一觉 PVF）部署说明

下载 [V221 公开双版本累计导入包（2026-12-17）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v221-public-dual-release-20261217)。同一个 Release 提供两份**剑影分 A/B 版本的一步到位覆盖累计包**（已完整继承 V217–V220 全部基础 DLL、NPK、名望系统、强化直播与超时空 UDP 防护，无需先装任何历史版本），共用最新 `master` 的同一份 Go 服务端二进制与 Docker 镜像。

## V221 核心新增（对比 V220：`DNF.exe` 精确变动 67 字节 + `Script.pvf` 更新 `57998.act`）

1. **安徒恩/卢克团本战况表与团长 Buff 技能收包放行（N01）**：
   - 依据公开脚本 [`scripts/client/patch_raid_party_status_receiver.py`](../scripts/client/patch_raid_party_status_receiver.py)，翻转 `DNF.exe` 收包白名单位图 `0x06E92300` 第 79 字节的 bit 1 与 bit 2（`0x08 -> 0x0E`），放行 S2C `NOTI 633`（`0x0279` 团长技能增益/冷却）与 `NOTI 634`（`0x027A` 团本小队状况与精英怪实时血量表）。
   - 与最新 `master` 服务端安徒恩战况表、精英怪实时血量上报（`C2S 695`）及团长技能完全配对。
2. **契魔者（剑魔）平 A 蛇腹剑附属攻击盒重挂补丁（N01）**：
   - 依据公开脚本 [`scripts/client/patch_calldaimus_reattach.py`](../scripts/client/patch_calldaimus_reattach.py)，在 `0x01BC85E4` 挂接 `.fix101` 静态扩展（`0x072FBEB0`，64 字节），修复收到完整技能页后平 A 无法命中安徒恩吞噬魔属性球、超时空罗什机制属性球的问题。
3. **女圣职者一觉剧情衔接修复（PR #182）**：
   - 依据公开配方 [`resource-recipes/20261215-priest-f-awakening-57998/`](../resource-recipes/20261215-priest-f-awakening-57998/)，同步更新 Pack A 与 Pack B 的 `Script.pvf` 中 `map/cataclysm/firstawakening/priest_f/action/57998.act`（389 → 403 tokens），避免快速击杀时 CIN 6017 与 CIN 6019 冲突卡剧情。

## 怎么选包：剑影分 A/B 二选一，一步覆盖直达，共用同一份服务端

| 项目 | Pack A：无剑影纯净版 | Pack B：含剑影完整版 |
| --- | --- | --- |
| 下载文件 | `ServerS5A3-V221-PackA-NoSwordGhost-20261217.zip` | `ServerS5A3-V221-PackB-WithSwordGhost-20261217.zip` |
| 适用选择 | 使用原有职业，不启用剑影 | 使用完整剑影职业与配套资源 |
| ZIP 字节数 | `190,270,318`（约 181.5 MiB） | `1,018,580,454`（约 971.4 MiB） |
| ZIP 成员数（含说明与校验表） | 27 | 106 |
| 共用累计能力 | V221 团本战况表/团长技能放行 + 剑魔平 A 重挂 + 女圣职一觉 PVF；完整继承 V220 强化直播 74B RX 与超时空 UDP 防闪退、V219 新版 8 项名望与全服排行 WebView，以及 V217/V218 全部历史公开修复 | 同左 |
| 剑影增量 | 无 | 完整纯剑影（含 12-05 剑影进图闪退热修、帧率与罗什二觉修复） |
| 启动日志预期 | `sword_ghost_enabled=false` | `sword_ghost_enabled=true` |

> [!IMPORTANT]
> 两包均为面向完整 `official-24.9` 客户端的一步到位累计覆盖包，**不可将 Pack A 与 Pack B 叠加安装，也不可混用 A 的 EXE 与 B 的 PVF**（`deploy/docker/manage.py` 也会自动拦截跨包混搭）。

## 一步覆盖安装与服务端部署

1. 关闭客户端，做好现有客户端、服务端资源及配置的备份副本。
2. 从 [V221 Release](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v221-public-dual-release-20261217) 下载所选 ZIP 与 `SHA256SUMS.txt`，按下方摘要表核验完整性。
3. 将所选 ZIP 解压后按原相对路径直接覆盖到完整 `official-24.9` 客户端根目录（**无需先装 V217–V220**）。
4. 将**所选同包**的 `Script.pvf` 与 `DNF.exe` 放到服务端资源目录（如 `/srv/dnf-assets`）；若使用独立 GM，也应同步使用同一份 `Script.pvf` 重新生成索引。
5. 拉取最新 `master` 构建镜像并执行 `prepare` / `up`（`manage.sh prepare --client-dir` 自动识别 V221 Pack A/B 及历史 V220/V219/V218 摘要）：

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

## 字节数与 SHA-256

| 文件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `ServerS5A3-V221-PackA-NoSwordGhost-20261217.zip` | 190270318 | `3469bc3c2d4eb8c1e9f71d6170363509134b4b41ec3780ee6fd0d41f3e97af83` |
| `ServerS5A3-V221-PackB-WithSwordGhost-20261217.zip` | 1018580454 | `ade7bf27619798e16555d197d6828d1350ef296da3e8df291628d0ee4b0dee22` |
| Release `SHA256SUMS.txt` | 230 | `3c77b1df8eef0a95934f46f884016a18a9699312804a96485f652bf347ae9125` |
| Pack A `DNF.exe` | 113922048 | `ce8680879abcf64c0a3687b85074fb9a9b5d7a9ddef5e3b3ca5e469b47986f7f` |
| Pack A `Script.pvf` | 131913290 | `ed30844bd08c5652dc83d28acedc3ff5e2e7879fc2b47e2165737ba80cdadf19` |
| Pack B `DNF.exe` | 114200576 | `df23a3f1973107e0304d93150fa9ddab30a0c14bd590c39bd78d6f3cb41043ef` |
| Pack B `Script.pvf` | 134085042 | `fb71da21ad46c38d513d1c0739d329cfa036887c24533ae0abbd040809529957` |

## 已完成的验证

- **客户端 EXE 验证**：两份 V221 `DNF.exe` 由公开脚本 `scripts/client/patch_raid_party_status_receiver.py` 与 `scripts/client/patch_calldaimus_reattach.py` 从对应 V220 底座确定性生成（各精确改动 67 字节，0 未授权改动，0 新增节，PE CheckSum 校验与 Windows `SEC_IMAGE_NO_EXECUTE` 映像映射均通过）。
- **PVF 验证**：两份 V221 `Script.pvf` 由 `resource-recipes/20261215-priest-f-awakening-57998/apply_57998_pvf.py` 确定性生成，`57998.act`（389 → 403 tokens）与全部未变条目（Pack A `1,166,636` 项 / Pack B `1,170,006` 项）读回验证 100% 通过。
- **打包与配对验证**：ZIP `testzip()`、成员 `SHA256SUMS-PackA/B.txt` 与 `deploy/docker/test_manage.py`（含 V221 Pack A/B 自动识别与跨包混搭拦截）全部通过。
