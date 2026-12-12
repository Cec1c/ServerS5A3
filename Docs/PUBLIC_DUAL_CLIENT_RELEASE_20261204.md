# V218 双版本客户端导入包与切换说明（历史归档）

> [!IMPORTANT]
> **当前最新推荐版本已升级为 [V219 公开双版本累计导入包（2026-12-12，含新版名望系统与全服排行）](PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md)**。新搭建或升级用户请直接下载 [V219 Release](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v219-public-dual-release-20261212) 一步到位覆盖；本页仅保留作 V218 历史归档与校验依据。
>
> **2026-12-05 归档口径说明**：[V218 Release（2026-12-04）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v218-public-dual-release-20261204) 的最终线上传包已于 2026-12-05 合并 V217 基础 DLL/NPK 成为一步到位累计包并合入剑影进图闪退热修（Pack A ZIP `190,189,844` B / `b7a901f562ed5eba779b0cc168b92d00f4de98d659cca0330ed946a8a34101dd`，Pack B ZIP `1,018,500,002` B / `35afe363cbb9f7512899d206fd7e71ae45572471ae90fe097e602044b0a14905`，Pack B `DNF.exe` `b04b5a4d6c0f4957787130da3eb842a24943c9f802d9e292ff57f5ed91329258`，`SHA256SUMS.txt` `1,914` B / `1d7e6fa16f51f0a514deb968e44ba006effa7412bcd660cb34f916d764f08bcd`）。下表保留 12-04 首版历史增量记录；最新服务端 `deploy/docker/manage.py` 同时兼容 V218（含 12-04 / 12-05）与 V219 双包。

下载 [V218 公开双版本导入包（2026-12-04）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v218-public-dual-release-20261204)。同一个 Release 提供两份客户端覆盖包，共用最新 `master` 的同一份 Go 服务端二进制与 Docker 镜像。

## 怎么选包：二选一，共用同一份服务端

| 项目 | Pack A：无剑影纯净版 | Pack B：含剑影完整版 |
| --- | --- | --- |
| 下载文件 | `ServerS5A3-V218-PackA-NoSwordGhost-20261204.zip` | `ServerS5A3-V218-PackB-WithSwordGhost-20261204.zip` |
| 适用选择 | 使用原有职业，不启用剑影 | 使用完整剑影职业与配套资源 |
| ZIP 字节数 | 156,568,903 | 984,879,034 |
| ZIP 成员数（含说明与校验表） | 10 | 89 |
| 游戏载荷 | `DNF.exe`、`Script.pvf`、6 个 ImagePacks2 NPK | `DNF.exe`、`Script.pvf`、`audio.xml`、55 个 ImagePacks2 NPK、5 个 SoundPacks NPK、21 个 Replay、3 个 Video |
| 共用累计修复 | 11-27 武器幻化；12-03 IME V217、N01–N23、罗什 v3、城镇 FPS、账号统计 V2；成长胶囊 C1/1496 接收修复 | 同左 |
| 剑影增量 | 无 | 完整纯剑影，含 11-29 帧率修复、罗什二觉黑屏修复、12-01 P0 换图崩溃修复 |
| 启动日志预期 | `sword_ghost_enabled=false` | `sword_ghost_enabled=true` |

两包仅包含公开功能，不含私服特性、`ijl15.dll`、`dstr.dat` 或剑影客户端 C++ 源码，也不覆盖第三方运行库。底包所需 DLL 继续保留。

## 同一服务端如何识别两包

服务端按实际加载的 `Script.pvf` 解析 `job=0` 男鬼剑 CHR，检查 `[growtype 6]` 内基础技能的有效授予语义：剑影核心技能 305、281、282、283 必须都有正等级授予。仅有第六段标题不足以启用剑影，Pack A 原有阿修罗段不会被误判。

技能、转职和任务目录共用这一判定。Pack A 保留原有职业入口；Pack B 启用剑影转职/觉醒、37 个技能、免费技能补授及六段风铃修炼。启动日志中的 `sword_ghost_enabled` 来自实际 PVF 目录，无需切换服务端分支，也无需为 A/B 分别构建服务端。

## 覆盖安装与服务端配对

> [!IMPORTANT]
> V218 是覆盖包。先在完整 `official-24.9` 客户端上安装并核验公开 V217 底包，再选择 A 或 B 覆盖。不要把两包叠加安装，也不要混用 A 的 EXE 与 B 的 PVF。

1. 关闭客户端，保存现有客户端、服务端资源及配置的回退副本。
2. 按 [V217 累计搭建说明](PUBLIC_FEATURE_DEPLOYMENT_20261123.md)安装 [V217 公开底包](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v217-public-native-cumulative-20261123)，核验其六项组件。V217 本身也是完整 `official-24.9` 客户端的更新包；原客户端的其他资源、登录入口和运行库仍需保留。
3. 从本页 V218 Release 下载所选 ZIP 与 `SHA256SUMS.txt`，按下表核验。将 ZIP 解压到独立目录，再按原相对路径覆盖客户端根目录。保留 V217 的 `DpsMeter.dll`、`CombatPower.dll`、`AtlasWorkers101.dll` 及其他基础资源。
4. 把**所选同包**的 `Script.pvf` 和 `DNF.exe` 放到服务端可读取的资源目录。客户端、服务端与独立 GM 使用同代 PVF，GM 索引也由该 PVF 生成。
5. 更新到包含本次修复的公开 `master` 并重新构建镜像；用 `--pvf` 和 `--client-dir` 记录实际资源身份。首次搭建示例见下方。已有实例保留原运行目录、项目名、数据库及配置，按 [升级说明](BUILD_AND_DEPLOY.md)执行；`prepare --apply-recommended` 只补缺项，已有显式关闭值应另行核对。
6. 在安排好的维护窗口更新已有游戏容器，启动后执行 `status`，核对实际资源摘要、推荐配置及 `sword_ghost_enabled` 日志。客户端与服务端必须同时切换到同一包；回退时恢复原成套资源和相应配置。

首次搭建（在仓库根目录执行，将 `HOST_IP` 设为目标服务器实际网卡 IPv4）：

```sh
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

`/srv/dnf-assets` 指向所选包的 EXE/PVF 目录。`prepare` 读取 `DNF.exe` 摘要并记录配对配置；`up` 消费准备后的配置。公网/NAT 的 `--public-host`、网关接入、120 频道表和运行配置继续遵循 [构建与部署指南](BUILD_AND_DEPLOY.md)与 [Docker 运行配置说明](DOCKER_RUNTIME_REFERENCE.md)。从 Pack B 改用 Pack A 时，恢复干净的 V217 基础副本后再覆盖 A，避免残留 B 专用资源；已有剑影角色的存档处理不由覆盖包自动完成，应先评估存档兼容性。

## 成长胶囊领取

V218 配套服务端采用方案 A：

- 库存满一颗时，一次领取一颗，对应 **10,000,000 经验**；满十颗可连续领取十次。
- 不足一颗时，一次兑换全部完整 **10% 档**，每档 **1,000,000 经验**，保留不足一档的余数。例如库存 35% 领取 3,000,000 经验，留下 5%。
- 预览、事务内扣除、角色经验和荣誉经验使用同一计算；拒绝领取或事务保存失败时不扣库存。

“领一下后按钮一直变灰”涉及客户端等待确认：两包 EXE 均已放行 **C1/1496** 确认回包，使成功或失败确认能够清除等待状态，并继续接收后续角色/库存刷新。请同时更新服务端与配套 EXE；只换一端不能覆盖完整修复链路。

## 字节数与 SHA-256

| 文件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| Pack A ZIP | 156568903 | `d474934962fe215018545d6b4a8493efbcd4b8ef23a46089b8f874fa1ed735e6` |
| Pack B ZIP | 984879034 | `b3cc511912cdade90197e6d10bc367c5fd8de5761c37dfe3dec1900de1fa8564` |
| Release `SHA256SUMS.txt` | 1169 | `ad0793a019fab92a7774c70446e197cf81f02a59afa75ff86545ba56394f056d` |
| Pack A `DNF.exe` | 113922048 | `1b457d1e7e77a844279529adf25158eb236caaaf924a08b560e3076e48f3b400` |
| Pack A `Script.pvf` | 131912945 | `7ae3ce7cdd178152322d3c40e3518a907c82b33b17d413d302b0e40ec875dcd5` |
| Pack B `DNF.exe` | 114200576 | `670f9d2309e7fff918e0e88846f9c34a19c40851bf0d9d10084febb6bf279e77` |
| Pack B `Script.pvf` | 134084704 | `ac205ae191ab99f6fd6ad96d3093e948df0cde769197c22521b5fcc4066e8f18` |

在两个 ZIP 与 Release 校验文件所在目录，可用 `sha256sum --check SHA256SUMS.txt` 检查下载包；解压后的包内校验表用于检查该包成员。Windows 可用 `certutil -hashfile <文件名> SHA256` 对照上表。

## 已完成的验证

同一服务端测试二进制分别加载 A/B 真实 PVF，验证职业判定、旧入口、剑影技能与任务、成长胶囊九场景。最终 Pack B PVF 通过 57 个桥接顶层测试（含子项 96 个）及 2 个冒险团真实领域测试，无失败或跳过；Pack A 的对应结果为 57 个桥接顶层测试（含子项 94 个）及 2 个真实领域测试。

两份 EXE 的 C1/1496 适配器经独立静态检查和原生指令模拟，每包 6 个场景共 12 个通过，核对回包分类、返回路径与调用约定。两份 ZIP 完成成员、路径、完整性与逐文件摘要核验。这些结果覆盖自动化回归与资源审计；图形表现、多人玩法和实际领取体验仍需游戏内验收。
