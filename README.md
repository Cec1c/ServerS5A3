<div align="center">

<img src="Docs/images/readme-mascot.jpeg" alt="ServerS5A3 DNF90 Go 游戏服务端" width="460">

# ServerS5A3

[![语言：Go 1.26.5](https://img.shields.io/static/v1?label=%E8%AF%AD%E8%A8%80&message=Go%201.26.5&color=00ADD8&style=flat-square&logo=go&logoColor=white)](go-server/go.mod) [![存储：MariaDB 11.8](https://img.shields.io/static/v1?label=%E5%AD%98%E5%82%A8&message=MariaDB%2011.8&color=003545&style=flat-square&logo=mariadb&logoColor=white)](Docs/BUILD_AND_DEPLOY.md#先把东西备齐) [![运行：Docker Linux](https://img.shields.io/static/v1?label=%E8%BF%90%E8%A1%8C&message=Docker%20Linux&color=2496ED&style=flat-square&logo=docker&logoColor=white)](Docs/DOCKER_RUNTIME_REFERENCE.md) [![CI](https://img.shields.io/github/actions/workflow/status/Cec1c/ServerS5A3/verify.yml?branch=master&style=flat-square&label=CI)](https://github.com/Cec1c/ServerS5A3/actions/workflows/verify.yml) [![许可：GPL-3.0](https://img.shields.io/static/v1?label=%E8%AE%B8%E5%8F%AF&message=GPL-3.0&color=2563EB&style=flat-square)](LICENSE) [![Stars](https://img.shields.io/github/stars/Cec1c/ServerS5A3?style=flat-square&label=stars)](https://github.com/Cec1c/ServerS5A3/stargazers) [![Release](https://img.shields.io/github/v/release/Cec1c/ServerS5A3?include_prereleases&style=flat-square&label=release)](https://github.com/Cec1c/ServerS5A3/releases)

面向 `official-24.9` 客户端的 DNF90 Go 游戏服务端：在 Linux 容器环境中运行游戏服务与 MariaDB 存档，支持 Windows 玩家通过登录器连接。

[构建与部署指南](Docs/BUILD_AND_DEPLOY.md) ｜ [Docker 运行配置包必读](Docs/DOCKER_RUNTIME_REFERENCE.md) ｜ [常见假 BUG 速查](#常见假-bug-与运行开关速查) ｜ [120 频道表必读](Docs/CHANNEL_TABLE_DEPLOYMENT.md) ｜ [V220 公开双版本累计包（2026-12-12）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v220-public-dual-release-20261212)

[PurpleMagic 登录器与 GM](https://github.com/Cec1c/PurpleMagic) ｜ [报告问题](https://github.com/Cec1c/ServerS5A3/issues/new/choose) ｜ [参与贡献](CONTRIBUTING.md)

</div>

> [!IMPORTANT]
> **切勿裸跑 `DNF90Server` 二进制或套用旧一键端配置。** 本仓大量已修复的协议与玩法（包括**青龙/黄龙/魂大会刷怪**、V212–V215 双组 Buff 登记与换装重算、史诗分解结果弹窗、城镇同屏加载、公会系统与深渊/组队兼容项）在裸程序源码中默认处于保守关闭态，**请用 `deploy/docker` 配置生成器。配套新实例由首次 `prepare` 应用[推荐预设](deploy/templates/docker-instance.recommended.json)，并校验 [120 频道外部 ETC](Docs/CHANNEL_TABLE_DEPLOYMENT.md)**。公开源码与 PR 唯一权威入口为 [GitHub Cec1c/ServerS5A3](https://github.com/Cec1c/ServerS5A3)，GitGud 仅作异步镜像。

## 常见假 BUG 与运行开关速查

社区中高频复现的许多问题其实早已在 `master` 修复，卡住的根本原因是**忽略了仓库的 Docker 运行配置包、漏合推荐 `instance.json` 开关，或客户端/PVF 未按 Release 配对**。遇到以下现象请先核对运行配置：

| 现象（常被误认为代码未修） | 真实原因 | 解决方法（写入 `runtime/docker/instance.json` 后重跑 `up`） |
| --- | --- | --- |
| **青龙大会 / 黄龙大会 / 魂大会进图不出怪、直接判通关或翻牌卡住** | 源码默认 `dungeon_tournament` 为 `off`，未走 `[tournament enemies]` 4 轮赛程铺怪路径 | 设 `"dungeon_tournament": "vendor"`（对应 `DNFBRIDGE_DUNGEON_TOURNAMENT=vendor`；**填 `on`/`true`/`1` 均无效，只认 `vendor`**） |
| **选角或进城后客户端闪退（赛马活动冲突）** | 旧实例或旧数据库曾保存开启 2365 赛马活动 | 设 `"joust_event_enabled": false`；**旧数据库**还必须通过管理接口将活动 **2365** 保存为关闭并重启（库内保存值优先于环境变量） |
| **登录后无频道、选频道转圈或无法进游戏** | 旧实例仍在使用不同频道表或PVF内置目录 | 新实例默认使用统一外部表；旧实例按迁移说明备份并显式选择 `--channel-info go-server/internal/services/dnfbridge/testdata/channel_info.etc`（[120 频道说明](Docs/CHANNEL_TABLE_DEPLOYMENT.md)） |
| **积分没有入账或商城余额不刷新** | 旧实例保留了关闭配置，或实际客户端没有 427 号余额通知接收能力 | 按[积分与 Buff 配对步骤](Docs/BUFF_GROUP_DEPLOYMENT.md#积分商城与-buff-配对)核对服务端开关和实际 EXE |
| **双组 Buff 登记不保存、切图清空或换装不重算** | 未开启双组 Buff 同步或换装重算开关，或客户端与开关未配对 | 配套[当前累计客户端](Docs/PUBLIC_FEATURE_DEPLOYMENT_20261123.md)设 `"buff_group_sync": "on"` 与 `"buff_swap_reapply": "on"`（详见 [Buff 部署说明](Docs/BUFF_GROUP_DEPLOYMENT.md)） |
| **史诗分解不弹无色/灵魂结果框（V210+）、城镇非队友加载慢或异常（V211+）** | 漏开与新版客户端配套的服务端显示模式 | 设 `"disjoint_epic_display": "paired-v1"` 与 `"town_display_only": "on"` |
| **公会排行/红包/守护神/精髓无法使用，或深渊锁槽、组队进图掉线/顺序错乱** | 公会子系统默认全关，且未注入 `runtime_compatibility` 推荐协议与兼容开关 | 配套旧实例可运行 `prepare --apply-recommended` 补齐缺项，再核对显式关闭项 |
| **组队频繁异常/退队残留/无法重组，且公会创建认证区服下拉框为空** | 旧 Docker 默认 `channel_advertise_server=0`（`route == 0`），导致配套 V176–V219 客户端 `.prsafe` 全部 5 处 `cmp dword ptr [esi+70h], 1` 组队记录保护/修复补丁（`0x06EC5007`/`0x06EC50E3`/`0x06EC5207`/`0x06EC52A4`/`0x06EC52B8`）全部被跳过，同时建会下拉框（`1..249`）不枚举 `0` | 新实例推荐预设已默认设 `"channel_advertise_server": 1`（`DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX=1`）；旧实例修改为 `1` 并重跑 `up` 前，须先确认所用登录器支持目录区服 `1`（如 PurpleMagic 配置 `ChannelServerId=1`；详见 [公会与区服说明](Docs/GUILD_FOUNDATION.md#区服与登录入口)） |
| **NPC 赠礼（好感度 op812）不刷新、黑钻 188 疲劳 / 加百利商店缺失** | 服务端提交过旧，或客户端/PVF 未同步到 2026-11-15 公开批次 | 拉取最新 `master` 重新构建，安装[累计公开配套包](Docs/PUBLIC_FEATURE_DEPLOYMENT_20261123.md)并核验全部六项组件 |
| **战力/名望侧栏仍显示旧战力，或名望显示 `--`** | V218 客户端显示旧战力；新版名望侧栏需要配套 V219 EXE/NPK 与包含 FAM1 的最新服务端 | 直接覆盖 [V219 双版本累计包](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md) 并同步服务端同包 `DNF.exe`/`Script.pvf`；V219 连旧服时显示 `--` 不崩溃，升级服务端后显示 8 项名望。规则可用 `DNFBRIDGE_FAME_RULES_PATH` 覆盖，默认不排除任何账号 |
| **点击「全服排行」无法加载** | 未开放独立只读排行端口或玩家通告 URL 不可达 | 设置 `"webview_public_port": 17003`，重跑配置生成器并开放该端口；反代/NAT 可设 `"webview_public_base_url": "https://fame.example.com"`，该域名只代理排行端口。7001/17002/18111 保持回环；无需开放账号/管理接口 |
| **剑影进图闪退或误装早期 12-04 Pack B 增量包** | 客户端仍在使用 2026-12-04 早期 Pack B（`DNF.exe` `670f9d23...`），或与 Pack A 混装/缺基础 DLL | 核对 `DNF.exe` SHA-256，直接覆盖最新 **V219 Pack B 累计包**（`DNF.exe` `ae61fffd...`，已内置 12-05 剑影进图热修与基础 DLL），并确保服务端使用同包 `DNF.exe` 与 `Script.pvf` |
| **凯莉强化直播间异常或旧版（V219/原版）客户端需关闭** | 服务端默认开启完整原生强化直播协议（`native`），需配套客户端 **74B RX 放行补丁**（已内置于 **V220 Pack A/B**）；V219 及更早原版客户端不含该补丁 | 推荐直接覆盖最新 **[V220 双版本累计包](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md)**（已同时内置 74B RX 强化直播放行与超时空 UDP 防闪退）；若继续使用 V219 或原版 90CN 客户端，可在 `runtime_compatibility` 中显式设 `"DNFBRIDGE_UPGRADE_ROOM_REPLY": "reference_drop"` 并重跑 `up` |

完整的环境变量映射与线上运行进程只读核对脚本见 **[Docker 运行配置与脱敏参考](Docs/DOCKER_RUNTIME_REFERENCE.md)** 及参考文件 [`deploy/templates/docker-server.redacted.env`](deploy/templates/docker-server.redacted.env)。

## 快速开始：使用 Docker 运行配置包

最新推荐配套为 [V220 公开双版本累计导入包（2026-12-12）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v220-public-dual-release-20261212)（在 V219 新版 8 项名望系统基础上新增 **凯莉强化直播 74B RX 放行** 与 **超时空 UDP `FindActor` 空指针 / `SetPeerMTU >= 1472` 防护**）：**一步到位覆盖包，直接在完整 `official-24.9` 客户端上二选一覆盖无剑影 Pack A（`190,269,739` B）或含剑影 Pack B（`1,018,579,883` B）即可运行，无需先装 V217/V218/V219**。两包共用同一份最新 `master` 服务端，将所选同包的 `DNF.exe` 与 `Script.pvf` 交给搭建入口；完整步骤、SHA-256 与排行只读端口说明见 [V220 双版本客户端累计导入包部署说明](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md)。

### 方式一：把仓库和配置包交给编程 Agent 自动部署（推荐）

准备一台装有 Docker Engine、Compose v2 与 Python 3.10+ 的 Linux 服务器，以及配套的 Windows 客户端目录，把下面这段话发给你的 Agent（详细步骤见[《大肥鱼也能看得明白的构建与部署说明》](Docs/BUILD_AND_DEPLOY.md)）：

```text
请阅读这个项目的 AGENTS.md、Docs/BUILD_AND_DEPLOY.md、Docs/DOCKER_RUNTIME_REFERENCE.md、Docs/CHANNEL_TABLE_DEPLOYMENT.md 和 Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md，
帮我在指定的 Linux 服务器部署一套 DNF90。
服务器连接信息和 Windows 客户端目录由我提供。

要求：
1. 按 Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md 在完整 official-24.9 客户端上一步二选一覆盖 V220 Pack A 或 Pack B 累计包（无需先装 V217/V218/V219）；两包共用最新 master 服务端。核对目标机器、源码提交、数据库容量及同包 EXE/PVF 摘要。Docker prepare 用 --client-dir 指向服务端可读取的配套 DNF.exe 目录；如需开放游戏内全服名望排行榜，在 instance.json 配置独立只读 webview_public_port（如 17003）。
2. 使用 deploy/docker/manage.sh 构建镜像并执行首次 prepare，默认使用 go-server/internal/services/dnfbridge/testdata/channel_info.etc（统一120频道外部表）；显式指定的表须匹配同一摘要，不能提取PVF目录代替。
3. 配套新实例自动应用推荐配置，赛马 2365 默认关闭。旧配套实例可用 prepare --apply-recommended 补缺，检查 2365 的旧数据库保存值。公网搭建另设 --public-host，核对玩家通告地址、端口转发及登录器入口。
4. 启动容器后，按 Docs/DOCKER_RUNTIME_REFERENCE.md 读取实际 DNF90Server 进程的 /proc/<pid>/environ 与活动生效状态核对无误。
5. 给我一个能注册、登录、选频道并启动游戏的登录器（或接入 PurpleMagic），留下启停、日志、备份、更新与回退命令。
```

### 方式二：在 Linux 服务器手动执行

将 `/srv/dnf-assets/Script.pvf` 替换为上传后的真实 PVF 路径，`192.168.1.50` 替换为这台服务器网卡上实际存在、玩家可达的私网 IPv4：

```sh
# 1. 构建镜像并初始化运行目录（显式选定 120 频道外部 ETC）
sh deploy/docker/manage.sh build
sh deploy/docker/manage.sh prepare \
  --pvf "/srv/dnf-assets/Script.pvf" \
  --client-dir "/srv/dnf-assets" \
  --channel-info "go-server/internal/services/dnfbridge/testdata/channel_info.etc" \
  --host-ip 192.168.1.50

# 2. 启动配套实例并核对健康状态
sh deploy/docker/manage.sh up
sh deploy/docker/manage.sh status
curl http://127.0.0.1:17002/api/status
```

旧配套实例可用 `prepare --apply-recommended` 补齐缺项（注意：若旧 `instance.json` 未显式写 `channel_advertise_server`，`--apply-recommended` 会将其从隐式 `0` 迁移为 `1`；若旧登录器仅接受目录区服 `0`，请先升级登录器设 `ChannelServerId=1` 或在 `instance.json` 中显式写入 `"channel_advertise_server": 0` 后再升级，详见 [Docker 运行配置参考](Docs/DOCKER_RUNTIME_REFERENCE.md#推荐配置与公网通告)）。公网或 NAT 搭建另传 `--public-host <服务器公网IPv4>`，私网网卡地址仍传给 `--host-ip`。[默认预设与公网通告说明](Docs/DOCKER_RUNTIME_REFERENCE.md#推荐配置与公网通告)

> [!NOTE]
> `prepare` 生成的频道引导（`7001`）与账号 API（`17002`）默认仅绑定宿主机 `127.0.0.1`（不直接对外暴露）。局域网或公网玩家不能直连这两个端口，请通过 [PurpleMagic 玩家网关](https://github.com/Cec1c/PurpleMagic) 或 SSH 端口转发接入，详见[《玩家怎么连进来》](Docs/BUILD_AND_DEPLOY.md#玩家怎么连进来)。

> [!TIP]
> 如果在 **4 核 16 GiB** 同机混跑游戏服务与 MariaDB，可在 `runtime/docker/instance.json` 额外加入 `"performance_profile": "shared-4c-16g"`（自动配置游戏容器 `10g` / `GOMEMLIMIT=8GiB`、数据库容器 `3g` / InnoDB 缓冲池 `1g`）；若希望把直接解析 `Script.pvf` 的约 2 GiB 常驻内存与启动耗时大幅压低，可用仓库内 [`tools/rust-pvf-imgc/`](tools/rust-pvf-imgc/) 预先生成同目录 `Script.pvf.img` 只读 mmap 镜像（`prepare --pvf` 会自动带入，详见 [PVF 预编译只读镜像](Docs/BUILD_AND_DEPLOY.md#pvf-预编译只读镜像scriptpvfimg可选推荐)）。百人负载还可通过管理维护命令初始化公会持久指纹触发器与升级奖励恢复索引，详见 [优化表结构维护](Docs/OPTIMIZATION_SCHEMA_MAINTENANCE.md) 与 [热点路径说明](Docs/PERFORMANCE_HOT_PATHS_20261114.md)。

## 当前活动开放与赛马关闭说明

> [!WARNING]
> **截至目前，2365「竞技大赛（马战竞猜／赛马）」活动仍可能导致客户端闪退，必须保持关闭。** 首次部署通过上面的推荐预设包已将 `joust_event_enabled` 设为 `false`；若是**升级已有旧数据库**，数据库中保存的活动状态优先级高于环境变量，还必须通过 GM 或游戏管理接口把活动 **2365** 保存为 `enabled=false` 并重启游戏容器，详见[活动开关与赛马关闭方法](Docs/BUILD_AND_DEPLOY.md#当前活动开关与赛马关闭方法)。

当前源码在未覆盖时默认开启史诗之路（350）、累计在线奖励（2347）、普通签到（331）、每周签到（2208）、每日签到（2370）、战令（2520）与大富翁骰子（145）；史诗之路累计通关奖励（216）在 `official-24.9` 下默认开启（已支持跨 28 天周期持续累计与旧期进度合并迁移），旧数据库保存的关闭值保留；红尾乔纳森（2395）在裸源码中默认关闭，但在应用推荐预设（`DNFBRIDGE_TOWN_NPC_EVENT_CATALOG=on`）的 Docker 新实例中默认开启。完整活动清单见[活动开关表](Docs/BUILD_AND_DEPLOY.md#当前活动开关与赛马关闭方法)。

## 下载配套 PVF 与客户端 EXE

当前推荐配套为 [V220 公开双版本累计导入包（2026-12-12）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v220-public-dual-release-20261212)：**Pack A 无剑影纯净版 / Pack B 含剑影完整版，二选一、一步覆盖直达，共用同一份最新 `master` 服务端与 Docker 镜像**。服务端按实际 PVF 自动识别剑影能力，并与 V218/V219 保持双向兼容。

| 变体 | 下载文件 | ZIP 字节数 | ZIP SHA-256 | `DNF.exe` SHA-256 |
| --- | --- | ---: | --- | --- |
| **Pack A（无剑影）** | `ServerS5A3-V220-PackA-NoSwordGhost-20261212.zip` | `190,269,739`（约 181.5 MiB） | `21981b85ecfc01e070533f385f800567b6e1f2f59ea16c62bf24483f93d623b4` | `26026e2baf73523c328deb65b117324892d322ee3ae0d5dd35486fe7c9fd9897` |
| **Pack B（含剑影）** | `ServerS5A3-V220-PackB-WithSwordGhost-20261212.zip` | `1,018,579,883`（约 971.4 MiB） | `d82d0a986e6a2de40fd03ffe479e430d46d74e85a0efc598d9c7de744d1cfa64` | `b8175d322d32afea8544b10e52dd2fde1a275ffea73494b4b1eaf66b1af7ad00` |

两包在 V219 基础上新增 **凯莉强化直播 74B RX 放行补丁** 与 **超时空 UDP `FindActor` 空指针 / `SetPeerMTU >= 1472` 防闪退补丁**，并完整内置 `AtlasWorkers101.dll`、`CombatPower.dll`、`DpsMeter.dll`、新版 88 帧名望 NPK（`61cc809a...`）及 V217/V218 全部历史公开修复（武器幻化、Win10/11 IME、FPS 不限档、账号统计 V2、罗什 v3、成长胶囊 C1/1496 确认修复；Pack B 另含完整纯剑影及 12-05 进图闪退热修），直接在完整 `official-24.9` 客户端上按需二选一覆盖一次即可运行，A/B 不可混装。完整校验表与开源补丁配方见 [V220 双版本部署说明](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md) 与 [`resource-recipes/20261212-v220-upgrade-room-fiendwar/`](resource-recipes/20261212-v220-upgrade-room-fiendwar/)。

[V219 公开双版本包（2026-12-12，新版名望底座）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v219-public-dual-release-20261212)（见 [V219 说明](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md)）、[V218 公开双版本包（2026-12-04，含 12-05 热修）](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v218-public-dual-release-20261204)（见 [V218 历史归档说明](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261204.md)）、[V217 累计配套包](https://github.com/Cec1c/ServerS5A3/releases/tag/client-v217-public-native-cumulative-20261123) 及更早 V212–V216 / 武器外观资源 Release 均保留作历史与配方重建依据。权威源码与下载以 GitHub 的明确版本及摘要为准，[GitGud](https://gitgud.io/16ww/servers5a3/-/releases) 仅作异步镜像。

## 项目结构、登录器与 GM 边界

| 模块 | 职责 |
| --- | --- |
| 游戏服务 (`cmd/server/dnf90`, `dnfbridge`) | 处理账号登录令牌、频道引导与连接、进城同屏、组队 UDP 中继和副本战斗协议 |
| 领域与存储 (`internal/modules/dnf`) | 实现角色、背包、装备、任务、邮件、拍卖、公会、团本等规则与 MariaDB 增量事务 |
| 构建与容器配置 (`deploy/docker`, `deploy/templates`) | 提供 Linux Docker 镜像、实例配置生成器 `manage.py`、推荐开关预设包与脱敏环境参考 |
| 协议与调查资料 (`Docs/`) | 收录客户端函数索引、玩法/协议取证记录、性能优化与发布维护规范 |

```text
go-server/cmd/server/                   服务端、控制器与环境预检工具入口
go-server/internal/app/dnf90/           唯一应用组装与依赖接线
go-server/internal/services/dnfbridge/  网络会话、包序列与客户端协议适配
go-server/internal/modules/dnf/         游戏领域规则、仓储契约与 MySQL 实现
go-server/internal/services/logic/dnf/  仓储与领域服务组装
go-server/internal/platform/            事件循环、指标与基础框架组件
go-server/pkg/                          公共基础包
deploy/docker/                          Docker Linux 镜像与配置生成器 manage.py
deploy/templates/                       推荐 instance.json 预设与 server.env 参考
Docs/                                   部署指南、运行配置参考、协议索引与修复档案
runtime/                                Git 忽略的本地运行配置、PVF、日志与数据
dist/                                   构建产物输出目录
```

**服务端与 GM / 登录器的仓库边界**：本仓库专注维护游戏服务端，不再内嵌启动旧版 GM Web 面板（旧配置中的 `server.gmListen` 仅作兼容忽略）。玩家登录器、自动更新网关与独立 Web GM 推荐使用 **[PurpleMagic](https://github.com/Cec1c/PurpleMagic)**，也可按登录令牌协议自行实现：

- [PurpleMagic 中文介绍](https://github.com/Cec1c/PurpleMagic/blob/main/README.zh-CN.md)
- [网关、独立 GM 与同代 PVF 索引部署](https://github.com/Cec1c/PurpleMagic/blob/main/docs/DEPLOYMENT.zh-CN.md)
- [网关接入契约](https://github.com/Cec1c/PurpleMagic/blob/main/docs/GATEWAY_INTEGRATION.md) · [构建自定义登录器](https://github.com/Cec1c/PurpleMagic/blob/main/docs/LAUNCHER_INPUTS.md)

## 本地构建与按范围验证

安装 [Go 1.26.5](https://go.dev/dl/) 后，可在仓库根目录跨平台构建二进制产物：

```sh
# Linux / macOS
sh build.sh linux amd64

# Windows 命令提示符或 PowerShell
.\build.bat
.\build.bat linux amd64
```

产物输出到 `dist/<GOOS>-<GOARCH>/`（包含游戏服务 `DNF90Server`、本地控制器 `DNF90Control` 与预检工具 `DNF90Doctor`）。

> [!CAUTION]
> **构建脚本只生成可执行文件，不会自动生成运行配置或注入环境变量。** 直接双击或裸跑 `dist/*/DNF90Server` 会以源码最保守的回退默认值运行（导致青龙/黄龙大会零怪、双组 Buff 失效、频道表不一致等）。运行环境请统一交给 `deploy/docker/manage.sh`（或 `DOCKER.bat`）管理；旧 `deploy/templates/instance.example.json` 仅限早期 `90cn-decode-bypass-v1` 便携测试，不能替代当前 Docker `official-24.9` 配置。

修改代码后的验证默认复用 Go 测试缓存、只跑受影响包并执行完整 Linux 服务端构建（详见 [本地按范围验证说明](Docs/LOCAL_CICD.md)）：

```sh
# 跨平台通过 Docker 只读挂载执行 Linux 按范围验证（Windows 可用 LOCAL_VERIFY.bat）
python3 scripts/ci/local_verify.py --package ./internal/modules/dnf/guild/... --output runtime/verify-guild
LOCAL_VERIFY.bat --package ./internal/services/dnfbridge --run "^Test(Auction|TownPeerDelivery)" --output runtime/verify-bridge

# Linux 原生直接运行按范围 Go 测试或全量核心脚本
(cd go-server && go test -buildvcs=false -mod=readonly ./internal/modules/dnf/guild/...)
sh scripts/ci/test_core.sh

# Docker 配置生成器与模板回归测试
python3 -m unittest discover -s deploy/docker -p "test_*.py" -v
```

需要无缓存全量回归时，Docker 入口传入 `--full --uncached`，Linux 原生脚本使用 `GO_TEST_UNCACHED=1 sh scripts/ci/test_core.sh`。提交 PR 前请按 [变更记录规范](Docs/CHANGELOG_WORKFLOW.md) 在 `changelog.d/` 添加独立变更片段。

## 文档索引

| 任务场景 | 文档入口 |
| --- | --- |
| 最新双版本累计客户端（V220 强化直播 + 超时空防闪退 + 名望） | [V220 双版本部署说明](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V220.md) · [`resource-recipes/20261212-v220-upgrade-room-fiendwar/`](resource-recipes/20261212-v220-upgrade-room-fiendwar/) |
| V219 新版名望与只读排行端口说明 | [V219 双版本部署说明](Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261212_V219.md) · [`resource-recipes/20261212-fame-v219/`](resource-recipes/20261212-fame-v219/) |
| 从零搭建测试服 / 复制许愿词给 Agent | [《大肥鱼也能看得明白的构建与部署说明》](Docs/BUILD_AND_DEPLOY.md) |
| 核对 Docker 环境变量、青龙/黄龙大会与推荐开关包 | [Docker 运行配置与脱敏参考](Docs/DOCKER_RUNTIME_REFERENCE.md) · [`docker-instance.recommended.json`](deploy/templates/docker-instance.recommended.json) |
| Windows 本机 Docker 测试环境 | [Docker Linux 本地测试环境](Docs/DOCKER_LOCAL.md) |
| 选择与核验 120 频道外部 ETC | [频道表部署说明](Docs/CHANNEL_TABLE_DEPLOYMENT.md) |
| 积分商城与双组 Buff 配对 | [部署配置与客户端资源](Docs/BUFF_GROUP_DEPLOYMENT.md) |
| 查看近期公开的黑钻/加百利/好感度与高峰优化 | [2026-11-15 公开说明](Docs/SELECTED_PUBLICATION_20261115.md) · [2026-11-11 玩法增量](Docs/GAMEPLAY_UPDATES_20261111.md) · [热点优化](Docs/PERFORMANCE_HOT_PATHS_20261114.md) |
| 数据库持久指纹触发器与升级奖励索引维护 | [优化表结构维护](Docs/OPTIMIZATION_SCHEMA_MAINTENANCE.md) |
| 本地靶向测试、变更记录与 PR 协作流程 | [本地 CI/CD](Docs/LOCAL_CICD.md) · [变更记录规范](Docs/CHANGELOG_WORKFLOW.md) · [GitHub 权威迁移](Docs/GITHUB_AUTHORITY_MIGRATION.md) |
| 客户端协议逆向索引与历史调查档案 | [客户端函数索引](Docs/CLIENT_FUNCTION_INDEX.md) · [Seeker 调查方案](Docs/seeker/README.md) · [历史 changlog.md](changlog.md) |

## 上游致谢与许可证

本项目起源于 [16ww/servers5a3](https://gitgud.io/16ww/servers5a3)，当前公开权威仓库为 [GitHub Cec1c/ServerS5A3](https://github.com/Cec1c/ServerS5A3)，根目录构建脚本与产物目录组织参考了 [rewio/ServerS4A21](https://gitgud.io/rewio/ServerS4A21)。感谢上游作者与所有贡献者持续完善协议和玩法。

本项目采用 **GNU General Public License v3.0（GPL-3.0-only）** 开源，完整条款见 [LICENSE](LICENSE)；第三方组件保留各自原有许可证与版权声明。

相关项目：DNF 95 服务端参考仓库 [Cec1c/ServerS5A9](https://github.com/Cec1c/ServerS5A9)
