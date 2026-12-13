# Docker 运行配置包与脱敏环境参考

[返回项目首页](../README.md) · [构建与部署指南](BUILD_AND_DEPLOY.md) · [推荐实例配置预设包](../deploy/templates/docker-instance.recommended.json) · [脱敏 server.env 参考](../deploy/templates/docker-server.redacted.env)

配套新实例的协议、玩法与数据库兼容缺省值来自 [`docker-instance.recommended.json`](../deploy/templates/docker-instance.recommended.json)。`prepare` 根据实例和客户端身份生成运行配置，`up` 会先执行同一准备步骤。

> [!IMPORTANT]
> **`runtime/docker/server.env` 与 `compose.json` 是每次 `prepare` / `up` 自动重生成的产物，请勿直接手改 `server.env`。** 所有持久开关统一写在 `runtime/docker/instance.json` 中，再运行 `sh deploy/docker/manage.sh prepare` 或 `up` 生成。直接裸跑 `DNF90Server` 二进制而未加载这些环境变量，会导致青龙/黄龙大会进图零怪直接通关、双组 Buff 不保存、公会与深渊异常等大量“假 BUG”。

## 运行目录结构

```text
runtime/docker/
├── instance.json          唯一人工/脚本维护的实例配置源（地址、凭据与全部玩法开关）
├── compose.json           manage.py 自动生成的容器、挂载、端口与内存限制配置
├── server.env             manage.py 自动生成的游戏服务环境变量
├── database.env           manage.py 自动生成的 MariaDB 数据库凭据
├── data/                  Script.pvf、channel.override.etc（120频道外部表）、manifest.json
└── server/
    ├── configs/           自动生成的 dnfbridge.toml、logic.toml、plan.json
    └── logs/              游戏运行日志
```

使用 `--runtime-dir` 时，上述路径相对所选目录。数据库卷、随机生成的密码与管理令牌仅保存在目标机器本地，切勿上传到公开仓库或 Issue。

## 推荐配置与公网通告

首次 `prepare` 为配套新实例自动应用推荐配置，包括三大会刷怪、公会、积分、双组 Buff、分解结果和城镇显示。赛马 2365 的新实例默认值为关闭。已识别的 v56 仍采用旧协议设置。旧库的 2365 管理保存值优先，按[活动开关说明](BUILD_AND_DEPLOY.md#已有服检查保存值实际生效值和目录)核对并关闭。

配套旧实例可以补齐缺失字段。普通双组已开启或 EXE 摘要已识别为支持双组时，顶层和 `runtime_compatibility` 中已显式填写的值都会保留。发生迁移时，准备程序在运行目录写入 `instance.before-recommended-*.json`。该备份包含实例凭据。需要回退时，用该文件恢复 `instance.json`，再重新准备和启动。

> [!WARNING]
> **旧实例执行 `prepare --apply-recommended` 时的 `channel_advertise_server` 迁移提示**：
>
> | 旧 `instance.json` 状态 | 操作 | 生效 `DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX` |
> | --- | --- | --- |
> | 缺字段 | 普通 `prepare` / `up` | `0`（不变） |
> | 缺字段 | `prepare --apply-recommended` 后 `up` | **`1`（发生 `0 → 1` 迁移，生成器会打印提示）** |
> | 显式写 `0` | `prepare --apply-recommended` | `0`（保留原值） |
> | 显式写 `1` | 任一流程 | `1`（保留原值） |
>
> 如使用校验目录区服号的登录器（例如早期 PurpleMagic profile 默认 `ChannelServerId=0`），请在切换为 `1` 前先将登录器调整为 `ChannelServerId=1`（过渡期可配 `PreviousChannelServerId=0`）；暂不调整登录器时请先在 `instance.json` 显式保留 `"channel_advertise_server": 0`。另请注意：旧非 Docker 控制器 `DNF90Control`（`deploy/templates/instance.example.json`）仍独立要求公告区服为 `0`，不要把 Docker 的 `1` 配置直接照搬到 `DNF90Control`。

```sh
sh deploy/docker/manage.sh prepare --apply-recommended
sh deploy/docker/manage.sh up
```

更换客户端时重新传 `--client-dir`，由准备程序读取新的 `DNF.exe` 摘要。目录缺少 EXE 时，准备会在修改已保存的实例前停止。

公网或 NAT 搭建时，`--host-ip` 仍填服务器网卡的私网地址，另传 `--public-host <公网IPv4>`。准备程序把公网地址持久化到 `instance.json` 的 `public_host`。生成的频道目录和游戏/中继通告使用公网地址，Compose 的网卡绑定使用私网地址。要恢复局域网通告，可从实例配置删除 `public_host`，再重新准备和启动。

站点路由或云防火墙须将频道 TCP 和中继 UDP 的实际端口映射到私网宿主机。数据库、管理、账号 API 和本地 bootstrap 绑定方式保持与原入口一致，公网登录接入仍走已配置的登录器或网关。配置生成可验证地址与端口，外网实际连通性需要从玩家网络核对。

## 核心协议与玩法开关详解

### 1. 客户端协议与显示配对（`official-24.9` / V210–V215+）

| `instance.json` 字段 | 推荐值 | 生成的 `server.env` 键 | 作用与不配置的后果 |
| --- | --- | --- | --- |
| `client_version` | `"official-24.9"` | `DNFBRIDGE_CURRENT_CLIENT_VERSION=official-24.9` | 启用匹配现行客户端的协议号与 606 字节令牌登录帧 |
| `body_codec` / `client_body_codec` | `"plaintext"` | `DNFBRIDGE_GAME_UPPER_*_BODY_CODEC=plaintext` | 上下行明文包体编解码（配合生成器固定的 `HEADER=server16`、`DPROTO_MODE=legacy_patch`） |
| `buff_group_sync` | `"on"` | `DNFBRIDGE_BUFF_GROUP_SYNC=on` | V212–V215+ 双组 8 字节 1426 Buff 换装登记协议；未开时双组登记不保存、切图被清空（旧 v56 客户端须设为 `"off"`，详见 [Buff 部署说明](BUFF_GROUP_DEPLOYMENT.md)） |
| `buff_swap_reapply` | `"on"` | `DNFBRIDGE_BUFF_SWAP_REAPPLY=on` | 登记 Buff 换装栏物品变动后按选定技能即时重算生效 |
| `tag_buff_group_sync` | `"auto"` | `DNFBRIDGE_TAG_BUFF_GROUP_SYNC` | 已启用普通双组且 `client_dir` 中的 EXE 通过配对核验时开启帝国双组 |
| `black_diamond_secret_shop` | `"auto"` | `DNFBRIDGE_BLACK_DIAMOND_SECRET_SHOP` | 核对 `client_dir` 中的配套 EXE 摘要后开启加百利秘密商店（含黑钻加成）；未传 `--client-dir` 时回退关闭 |
| `wedding_gender_policy` | `"opposite_only"` | `DNFBRIDGE_WEDDING_GENDER_POLICY` | 结婚系统性别规则策略（默认 `"opposite_only"`；配套客户端可按需设为 `"deny_male_male"`） |
| `packet_log` | `false` | `DNFBRIDGE_PACKET_LOG=false` | 原始协议报文日志开关；排障时可临时设为 `true`，结束后须恢复 `false` 以防记录登录令牌 |
| `runtime_compatibility.DNFBRIDGE_MILEAGE_SHOP_ENABLED` | `"on"` | `DNFBRIDGE_MILEAGE_SHOP_ENABLED=on` | 启用原生积分账本和商城。客户端须接收余额通知 427 |
| `disjoint_epic_display` | `"paired-v1"` | `DNFBRIDGE_DISJOINT_EPIC_DISPLAY=paired-v1` | 配套 V210+ 客户端正常弹出史诗分解无色/史诗灵魂结算结果框 |
| `town_display_only` | `"on"` | `DNFBRIDGE_TOWN_DISPLAY_ONLY=on` | 配套 V211+ 客户端启用共享城镇非队友轻量外观初始化，大幅降低主城同屏重加载开销 |
| `channel_directory_owner_range` | `"u8"` | `DNFBRIDGE_CHANNEL_DIRECTORY_OWNER_RANGE=u8` | 保证 120 频道目录（含 187 帝国、191–197 PVP 等 >127 频道号）按无符号字节正确表达 |
| `channel_advertise_server` | `1` | `DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX=1` | 目录通告区服与 `op9` 场景/组队记录 `route` 字段。配套 V176–V219 客户端 `.prsafe` 全部 5 处组队记录保护/修复补丁（`0x06EC5007`/`0x06EC50E3`/`0x06EC5207`/`0x06EC52A4`/`0x06EC52B8`）均校验 `route == 1`，且公会创建下拉框只枚举 `1..249`。旧实例省略时仍回退 `0`；切换为 `1` 前须确保登录器配置支持目录区服 `1`（如 PurpleMagic 的 `ChannelServerId=1`） |

### 2. 青龙/黄龙/魂大会与赛马活动开关（最易踩坑项）

**普通黄龙（120）、普通青龙（121）及魂·黄龙/青龙大会必须设置 `dungeon_tournament: "vendor"`：**

```dotenv
DNFBRIDGE_DUNGEON_TOURNAMENT=vendor
```

- **为什么不配就会“进图不出怪、直接判通关”**：大会地图的 `.map` 文件没有常规 `[monster]` 怪物段，16 队 4 轮对手来自 `[tournament enemies]` 并通过赛程通知 `386/387` 下发。当开关处于默认 `off` 时，房间在构造期因怪物数为 0 直接被判定为 `Cleared`，表现为进场无怪直接胜利或卡在结算。
- **严格字面量校验**：[大会开关实现](../go-server/internal/services/dnfbridge/dungeon_tournament_config.go) 只把 `vendor` 识别为开启；未设置、空值、`off`、**甚至手写成 `on`、`true`、`1` 全部都会被当作关闭**！实例生成器只接受 `"off"` 或 `"vendor"`。资源与入口核对详见 [大会入口说明](seeker/QST-015-016-tournament-entry.md)。
- **赛马活动 2365 必须继续保持关闭**：设置 `"joust_event_enabled": false`（`DNFBRIDGE_JOUST_EVENT_ENABLED=false`）。若复用旧数据库，数据库中已保存的活动状态优先于环境变量，还需按 [活动开关说明](BUILD_AND_DEPLOY.md#当前活动开关与赛马关闭方法) 核对 `effectiveEnabled=false` 与 `pendingRestart=false`。

### 3. 公会子系统开关

`manage.py` 默认将公会扩展功能全部置为关闭或空策略。合入推荐预设包后会开启：

- `"guild_ranking_enabled": true`、`"guild_essence_enabled": true`、`"guild_hongbao_enabled": true`：启用公会排行榜、公会精髓与公会红包页面及交易；
- `"guild_contribution_policy": "daily-v1"`：启用公会每日贡献策略；
- `"guild_guardian_policy"`：配置公会守护神首次免费解锁与初始技能等级（须包含 `first_purchase`、`initial_level`、`initial_skills`、`first_select` 四个完整字段）。
- `"guild_solo_create"`：默认 `false`（按原规则建会），单人测试服可按需改为 `true` 允许单人直接创建公会。

### 4. `runtime_compatibility` 兼容与性能开关

推荐预设包中的 `runtime_compatibility` 汇集了正式服长期运行验证的协议与存储档位：

| 环境变量键 | 推荐值 | 说明 |
| --- | --- | --- |
| `DNFBRIDGE_EXPERIMENTAL_PEAK` | `"on"` | 启用拍卖写事务锁外回包、事务内有界角色快照复用与升级属性批量写入 |
| `DNFBRIDGE_MYSQL_INSERT_BATCH` | `"200"` | 多行批量插入大小（1–1000），消除删插路径逐行往返 |
| `DNFBRIDGE_INVENTORY_SAVE_SCOPE` | `"slot"` | 背包按变更槽位增量落库，避免整包全量重写 |
| `DNFBRIDGE_EQUIPMENT_SAVE_SCOPE` | `"entry"` | 穿戴装备按变更部位词条增量落库 |
| `DNFBRIDGE_HELL_BLOCKED_SLOTS` | `"on"` | 放行深渊派对入场选项与受控槽位协议 |
| `DNFBRIDGE_DUNGEON_ENTRY_SELECTION_MODE` | `"allow"` | 允许匹配的地下城难度与入场模式选择 |
| `DNFBRIDGE_DUNGEON_DEATH_ROOM_PROOF` | `"room_proven"` | 怪物击杀结合服务端房间自证，防止跨房误判 |
| `DNFBRIDGE_PARTY_FORMATION_ORDER` | `"vendor_wire"` | 按厂商报文序列下发组队编队与端点顺序 |
| `DNFBRIDGE_PARTY_PEER_ENDPOINTS_AFTER_ROSTER` / `DNFBRIDGE_PARTY_PEER_ENDPOINT_REBROADCAST` | `"repeat"` / `"on"` | 组队名单变更后补发与重播队友 UDP 端点，降低组队断连与隐身 |
| `DNFBRIDGE_PARTY_SELECTOR_MEMBER_SELF_PREPARE` / `DNFBRIDGE_PARTY_DUNGEON_ALL_MEMBER_USER_STATE` | `"on"` / `"all"` | 组队选图界面队员自准备与全员状态同步 |
| `DNFBRIDGE_OWNER_CONTEXT_USE_CLIENT_CHANNEL` | `"on"` | 场景对象 owner 上下文对齐客户端当前落点频道 |
| `DNFBRIDGE_PEER_USERINFO_IDENTITY_CARRIER_MODE0_GUARD` | `"on"` | 同屏角色身份载体 `mode0` 预演保护 |
| `DNFBRIDGE_TOWN_NPC_EVENT_CATALOG` | `"on"` | 下发城镇活动 NPC 目录附加项（同时使活动 2395 红尾乔纳森默认开启） |
| `DNFBRIDGE_LOGIN_AREA_GATES` | `"strict"` | 登录落点按角色已解锁区域门槛严格校验 |
| `DNFBRIDGE_HOTKEY_SEEDED_LAYOUT` | `"off"` | 关闭自定义种子键位覆盖，保持客户端原生键位布局 |
| `DNFBRIDGE_HOTKEY_ACCOUNT_SYNC` | `"off"` | 设为 `on` 后同步同账号、同键位类型的其他角色，新角色继承最近布局（见 [账号级键位同步](HOTKEY_ACCOUNT_SYNC.md)） |
| `DNFBRIDGE_SKILL_SWITCH_CANDIDATE_PAIRS` / `DNFBRIDGE_SKILL_SWITCH_DOWNLINK_SHAPE` / `DNFBRIDGE_SKILL_SWITCH_ANSWER_AT_SCENE_READY` | `"off"` | 双天赋/技能切换下行实验项保持保守关闭 |
| `DNFBRIDGE_LOGIN_SKILL_SWITCH_LOADOUT_AFTER_COMMIT` | `"before_transition_only"` | 仅在切场景前应用登录后技能切换配装，避免过图竞态 |
| `DNFBRIDGE_PEER_SKILL_PAGE_TOWN` | `"off"` | 城镇非战斗场景不重复广播队友技能页切换 |
| `DNFBRIDGE_UPGRADE_ROOM_REPLY` | `"native"`（默认开启） | 凯莉强化直播间（多人城镇观战房间）协议模式：默认 `"native"` 开启完整原生协议（需配套客户端 74B RX 放行补丁，**V220 Pack A/B 已内置**）；V219 或未打补丁的原版客户端可显式设为 `"reference_drop"` 关闭回包（排障另有 `"echo_failure"`） |
| `DNFBRIDGE_PVF_IMAGE` | `"auto"`（默认自动加载） | 控制只读 mmap `PVFIMG01` 镜像（`data/dnf/Script.pvf.img`）加载；支持 `"auto"`/`"on"`/`"off"`/`"true"`/`"false"`/`"1"`/`"0"`。镜像存在且 SHA-256 与 `Script.pvf` 一致时自动零拷贝挂载，不匹配自动回退原始 PVF |
| `DNFBRIDGE_EVENT_QUEUE_SIZE` | `"512"`（源码默认） | 单会话事件循环队列容量，允许整数范围 `32`–`2048` |
| `DNFBRIDGE_FAME_RULES_PATH` | `"/app/configs/fame_rules.json"` | 覆盖容器内名望权重与排除账号 JSON 规则路径（须为容器内 `/app/configs/`、`/runtime/`、`configs/` 或 `data/dnf/` 下的 `.json` 文件）。例如：在宿主机放置 `runtime/docker/server/configs/fame_rules.json`（对应容器内 `/runtime/configs/fame_rules.json`），并保证容器运行用户可读；首次加载失败时服务端会回退默认规则并记录 `dnf-fame-rules-load-failed` |

> [!NOTE]
> **凯莉强化直播间客户端说明**：服务端默认以 `DNFBRIDGE_UPGRADE_ROOM_REPLY=native` 开启多人城镇强化直播间完整原生协议（含主背包真实强化等级投影、观战进出、强化进度与结果广播），需配套包含 **74B RX 放行补丁** 的客户端。如使用未打该补丁的原版 90CN 客户端，可在 `instance.json` 的 `runtime_compatibility` 中显式设置 `"DNFBRIDGE_UPGRADE_ROOM_REPLY": "reference_drop"` 并重新执行 `prepare` / `up` 关闭回包（排障实验档另有 `"echo_failure"`）。

### 5. 多人服容量模板与 PVF 只读镜像（可选）

对于 **4 核 16 GiB** 同机运行游戏与 MariaDB 的服务器，可在 `instance.json` 顶层增加 `"performance_profile": "shared-4c-16g"`（自动设置 `server_memory_limit="10g"`、`go_memory_limit="8GiB"`、`database_memory_limit="3g"`、`database_buffer_pool_size="1g"`），也可根据机器实际内存显式指定 `database_memory_limit` 与 `database_buffer_pool_size`（缓冲池不得超过数据库容器内存上限的 60% 且须预留至少 256 MiB 余量）。

直接解析原始 `Script.pvf` 空载常驻内存约 `2 GiB` 且首次加载耗时较长。使用仓库内 [`tools/rust-pvf-imgc/`](../tools/rust-pvf-imgc/) 为同版 `Script.pvf` 预编译 `Script.pvf.img` 并放在 `Script.pvf` 同目录后，执行 `manage.sh prepare --pvf <path/to/Script.pvf>` 会自动将其复制到 `runtime/docker/data/Script.pvf.img` 并记录 `pvf_image_sha256` 到 `manifest.json`，容器启动时自动 mmap 挂载；如需临时禁用可设 `runtime_compatibility.DNFBRIDGE_PVF_IMAGE="off"`。

## 只读核对运行中游戏进程的真实生效值

容器启动后，不要只看磁盘上的配置文件，建议在 Linux 宿主机运行以下只读脚本读取 `DNF90Server` 进程的 `/proc/<pid>/environ`，确认关键开关已真正进入运行进程（自定义项目名或路径请按实际替换）。注意 Compose 已启用 `"init": true`，容器内 **PID 1 是 `docker-init` 而不是 `DNF90Server`**，切勿直接读 `/proc/1/environ`，务必按进程名定位 `DNF90Server`（宿主机用 `docker top`，容器内用 `pidof DNF90Server`）：

```sh
container_id=$(docker compose -p servers5a3-local -f runtime/docker/compose.json ps -q server)
game_pid=$(docker top "$container_id" -eo pid,comm | awk '$2 == "DNF90Server" {print $1}')
sudo python3 - "$game_pid" <<'PY'
import pathlib
import sys

pid = sys.argv[1]
if not pid.isdecimal():
    raise SystemExit("Expected one running DNF90Server process")
keys = (
    "DNFBRIDGE_CURRENT_CLIENT_VERSION",
    "DNFBRIDGE_GAME_UPPER_HEADER",
    "DNFBRIDGE_GAME_UPPER_BODY_CODEC",
    "DNFBRIDGE_GAME_UPPER_CLIENT_BODY_CODEC",
    "DNFBRIDGE_DPROTO_MODE",
    "DNFBRIDGE_DUNGEON_TOURNAMENT",
    "DNFBRIDGE_JOUST_EVENT_ENABLED",
    "DNFBRIDGE_BUFF_GROUP_SYNC",
    "DNFBRIDGE_BUFF_SWAP_REAPPLY",
    "DNFBRIDGE_TAG_BUFF_GROUP_SYNC",
    "DNFBRIDGE_BLACK_DIAMOND_SECRET_SHOP",
    "DNFBRIDGE_MILEAGE_SHOP_ENABLED",
    "DNFBRIDGE_DISJOINT_EPIC_DISPLAY",
    "DNFBRIDGE_TOWN_DISPLAY_ONLY",
    "DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX",
    "DNFBRIDGE_EXPERIMENTAL_PEAK",
    "DNFBRIDGE_INVENTORY_SAVE_SCOPE",
    "DNFBRIDGE_EQUIPMENT_SAVE_SCOPE",
    "DNFBRIDGE_UPGRADE_ROOM_REPLY",
    "DNFBRIDGE_PVF_IMAGE",
)
raw = pathlib.Path(f"/proc/{pid}/environ").read_bytes().decode()
values = dict(row.split("=", 1) for row in raw.split("\0") if "=" in row)
for key in keys:
    print(f"{key}={values.get(key, '<UNSET>')}")
PY
```

镜像同时内置了 `DNF90Doctor` 预检工具（已兼容 Docker 最小权限 `dnf` 数据库账号，并自动读取容器内已注入的 `DNFBRIDGE_CHANNEL_INFO_PATH`、`DNFBRIDGE_CHANNEL_LISTEN` 与 `DNFBRIDGE_GAME_LISTEN_HOST`），可在服务运行后执行配置、数据库与频道/管理 TCP 监听自检（注：该工具仅检查配置合法性、MySQL 连通与临时表写权限、频道及管理 TCP 监听，不替代 UDP 中继、登录、组队与 WebView 实机验收）：

```sh
docker compose -p servers5a3-local -f runtime/docker/compose.json exec -T server \
  DNF90Doctor --root /runtime --expect-listening
```

文件中的预期值与进程输出应完全一致（如 `DNFBRIDGE_DUNGEON_TOURNAMENT=vendor`、`DNFBRIDGE_JOUST_EVENT_ENABLED=false`）。活动 2365 的数据库持久化覆盖另按 [活动管理说明](BUILD_AND_DEPLOY.md#已有服检查保存值实际生效值和目录) 核对。

## 向他人分享配置时的脱敏规则

对外交流排障可直接引用公开的 [`docker-instance.recommended.json`](../deploy/templates/docker-instance.recommended.json) 和 [`docker-server.redacted.env`](../deploy/templates/docker-server.redacted.env)。若需贴出自己实例的配置片段，请务必将以下私密字段替换为占位符，切勿整包发送 `runtime/docker/`、数据库备份或原始抓包日志：

- 数据库连接串（`DNFBRIDGE_ACCOUNT_API_DSN`、`database_password`、`root_password`）；
- 管理令牌、代理密钥、登录签名密钥（`admin_token`、`player_admin_secret`、`player_proxy_secret` 等；注：`DNFBRIDGE_ACCOUNT_API_LOGIN_TOKEN=true` 仅为布尔开关，不是密钥）；
- 服务器真实公网/内网 IP、域名、SSH 凭据与个人目录路径。

### 团本通关播报、巴斯泰托的试炼和公会经验书

在实例的 `runtime_compatibility` 中按需配置。未设置时以下功能均关闭。推荐模板明确将播报与试炼设为 `off`。更新配置后运行 `deploy/docker/manage.sh prepare` 并重建服务容器。

- `DNFBRIDGE_RAID_CLEAR_ANNOUNCEMENT` 接受 `off`、`raid` 或 `all`。`raid` 通知结算名单中仍在线的角色，`all` 通知同一服务进程的所有在线频道。启用前须验证客户端支持 626。结算回滚不会触发播报，投递队列满时可以丢弃通知。
- `DNFBRIDGE_BASTET_ORDEAL_ENABLED` 接受 `off` 或 `on`。仅在开启且[配套资源](V220_PR_CANDIDATES.md)校验通过时提供活动 2471。管理员已保存的关闭设置仍然有效。关闭总开关或暂时移除资源会隐藏活动，并保留已保存的选择。
- `DNFBRIDGE_GUILD_LEVEL_LADDER` 使用运营方已核实的公会各级累计经验门槛。十进制无符号整数从 0 开始，严格递增，使用英文逗号分隔。存档经验和等级不一致、已经满级或缺少门槛时，拒绝使用公会书，不扣除物品。这个选项不会迁移存量等级。

#### V220 通关播报的客户端验证

V220 Pack A 和 Pack B 原版均未接收通知类 626。为每套原版分别准备独立的输出目录，在仓库根目录运行以下命令。将文件名换成对应的路径，验证程序需要 Python 的 `unicorn` 包。

```sh
python scripts/client/v220_contributions.py --input DNF.v220.exe --output DNF.notice.exe --notice
python scripts/client/verify_v220_contributions.py --input DNF.v220.exe --candidate DNF.notice.exe --notice
```

生成器校验原版文件摘要，只写入新文件。验证器对照原版与候选的 60 组接收结果，仅通知类 626 应从拒绝变为接收。以上命令仅用于离线验证，不替换运行文件。开启播报前还需在游戏内确认文字、队伍和频道范围。
