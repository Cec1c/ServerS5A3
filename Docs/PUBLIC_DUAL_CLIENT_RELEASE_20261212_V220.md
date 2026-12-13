# V220 双版本客户端累计导入包（强化直播 74B RX + 超时空 UDP 防闪退）部署说明

下载 [V220 公开双版本累计导入包（2026-12-12）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v220-public-dual-release-20261212)。同一个 Release 提供两份**一步到位覆盖累计包**（已完整继承 V217/V218/V219 全部基础 DLL、NPK、名望系统与修复，无需先装任何历史版本），共用最新 `master` 的同一份 Go 服务端二进制与 Docker 镜像。

## V220 核心新增（对比 V219 仅变更 `DNF.exe` 144 字节）

1. **凯莉强化直播间 74B RX 放行补丁（E06）**：
   - 在 `.rack` 节全零空洞 `0x07112840` 写入 74 字节 x86 RX Gate 适配器，放行强化直播相关 `C0`（`511, 512, 515, 516, 518..526`）与 `C1`（`576..580, 588..591`），其余操作码无损链回 V219 名望适配器（`0x072F0B00`）与原 RX Gate（`0x071119AC`）。
   - 与 `master` 服务端默认开启的 `DNFBRIDGE_UPGRADE_ROOM_REPLY=native` 完全配对，无需降级关闭回包。
2. **超时空联机 UDP 稳定性防护（G01）**：
   - 在 `0x0329F4E1` 与 `0x0329F5BA` 增补 `FindActor` 空指针防护（空指针直接跳转 `0x0329F603`），修复副本 UDP 装备同步中远端角色未就绪导致的 `0xC0000005` 闪退；
   - 在 `0x038FAD69` 增补 `SetPeerMTU >= 1472` 下限钳位，配合服务端 `op11` MTU `1472` 彻底杜绝冰阵/大包分片卡死。
3. **开源可复现配方**：完整构建脚本与 41 项 Unicorn x86 仿真校验公开在 [`resource-recipes/20261212-v220-upgrade-room-fiendwar/`](../resource-recipes/20261212-v220-upgrade-room-fiendwar/)。

## 怎么选包：二选一，一步覆盖直达，共用同一份服务端

| 项目 | Pack A：无剑影纯净版 | Pack B：含剑影完整版 |
| --- | --- | --- |
| 下载文件 | `ServerS5A3-V220-PackA-NoSwordGhost-20261212.zip` | `ServerS5A3-V220-PackB-WithSwordGhost-20261212.zip` |
| 适用选择 | 使用原有职业，不启用剑影 | 使用完整剑影职业与配套资源 |
| ZIP 字节数 | `190,269,739`（约 181.5 MiB） | `1,018,579,883`（约 971.4 MiB） |
| ZIP 成员数（含说明与校验表） | 27 | 106 |
| 共用累计能力 | V220 强化直播 74B RX + 超时空 UDP 防闪退；完整继承 V219 新版 8 项名望与全服排行 WebView，以及 V217/V218 全部历史公开修复 | 同左 |
| 剑影增量 | 无 | 完整纯剑影（含 12-05 剑影进图闪退热修、帧率与罗什二觉修复） |
| 启动日志预期 | `sword_ghost_enabled=false` | `sword_ghost_enabled=true` |

> [!IMPORTANT]
> 两包均为面向完整 `official-24.9` 客户端的一步到位累计覆盖包，**不可将 Pack A 与 Pack B 叠加安装，也不可混用 A 的 EXE 与 B 的 PVF**（`deploy/docker/manage.py` 也会自动拦截跨包混搭）。

## 一步覆盖安装与服务端部署

1. 关闭客户端，做好现有客户端、服务端资源及配置的备份副本。
2. 从 [V220 Release](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v220-public-dual-release-20261212) 下载所选 ZIP 与 `SHA256SUMS.txt`，按下方摘要表核验完整性。
3. 将所选 ZIP 解压后按原相对路径直接覆盖到完整 `official-24.9` 客户端根目录（**无需先装 V217/V218/V219**）。
4. 将**所选同包**的 `Script.pvf` 与 `DNF.exe` 放到服务端资源目录（如 `/srv/dnf-assets`）；若使用独立 GM，也应同步使用同一份 `Script.pvf` 重新生成索引。
5. 拉取最新 `master` 构建镜像并执行 `prepare` / `up`（`manage.sh prepare --client-dir` 自动识别 V220 Pack A/B 及历史 V219/V218 摘要）：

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

- 全服名望排行榜独立只读端口（`webview_public_port: 17003`）与自定义名望规则（`DNFBRIDGE_FAME_RULES_PATH`）配置方式与 V219 完全一致，详见 [V219 名望与只读排行端口说明](PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md#开启全服名望排行榜独立只读端口推荐)。
- 新实例通过推荐预设已自动设 `"channel_advertise_server": 1`，与客户端 `.prsafe` 组队补丁 `route == 1` 及公会创建下拉框 `1..249` 对齐。

## 字节数与 SHA-256

| 文件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `ServerS5A3-V220-PackA-NoSwordGhost-20261212.zip` | 190269739 | `21981b85ecfc01e070533f385f800567b6e1f2f59ea16c62bf24483f93d623b4` |
| `ServerS5A3-V220-PackB-WithSwordGhost-20261212.zip` | 1018579883 | `d82d0a986e6a2de40fd03ffe479e430d46d74e85a0efc598d9c7de744d1cfa64` |
| Release `SHA256SUMS.txt` | 230 | `3f14cd8d819a1c28dac96211c2d6f8daae5d739adcc253a1514385d7ec61f9ce` |
| Pack A `DNF.exe` | 113922048 | `26026e2baf73523c328deb65b117324892d322ee3ae0d5dd35486fe7c9fd9897` |
| Pack A `Script.pvf` | 131912945 | `7ae3ce7cdd178152322d3c40e3518a907c82b33b17d413d302b0e40ec875dcd5` |
| Pack B `DNF.exe` | 114200576 | `b8175d322d32afea8544b10e52dd2fde1a275ffea73494b4b1eaf66b1af7ad00` |
| Pack B `Script.pvf` | 134084704 | `ac205ae191ab99f6fd6ad96d3093e948df0cde769197c22521b5fcc4066e8f18` |

## 已完成的验证

- **客户端自动化验证**：两份 V220 `DNF.exe` 由公开配方 [`resource-recipes/20261212-v220-upgrade-room-fiendwar/patch_dnf_v220.py`](../resource-recipes/20261212-v220-upgrade-room-fiendwar/patch_dnf_v220.py) 从对应 V219 底座确定性生成（各精确改动 144 字节，0 未授权改动，0 新增节，PE CheckSum 校验通过）；独立验证器 `verify_v220.py` 完成 Capstone 反汇编、**41/41 项 Unicorn x86 仿真**（全部 22 个强化直播 C0/C1 放行操作码、V219 名望 `C1/0x05D8` 链路保留、12 项边界/回落操作码链回原 RX Gate、`FindActor` 双位点空/非空分支、`SetPeerMTU` 512→1472 钳位与 1500 保留）以及 Windows `SEC_IMAGE_NO_EXECUTE` 映像映射校验。
- **服务端与配置生成器验证**：`deploy/docker` 全量 Python 单元测试已覆盖 V220 Pack A/B 自动识别（双组 Buff、帝国双组、加百利黑钻商店）与跨包 EXE/PVF 混搭拦截。
