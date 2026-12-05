# 2018 国庆活动地下城「远古之神的试炼（巴斯泰托的试炼）」研发方案

> 文档创建日期：2026-12-05  
> 适用分支/环境：`official-24.9` 客户端 + `ServerS5A3` Go 服务端（本地 Win10 / Docker 实例）

---

## 1. 基线与备份清单（回滚锚点）

在开展任何 PVF / 服务端改动前，已完成代码提交与原始文件备份：

- **Win10 仓库回滚锚点**（`S:\90cn\ServerS5A3`）：
  - 分支 `master` & 备份分支 `backup/20261205-pre-bastetordeal`
  - 提交 SHA：`7fcf96a2`（`fix(inventory): reproject buff registration after bag slot swap moves`）
- **原始客户端与 PVF 备份目录**：`S:\90cn\backups\20261205-pre-bastetordeal\`
  - `DNF.exe`（116,269,056 bytes）：SHA256 `8df745005c3725546b8f5dcf4b1d693080ee95efd179929795a3669b29d0891e`
  - `Script.pvf`（137,146,565 bytes）：SHA256 `102f243ee6cfbf53f8eb1f9fe9ade987faa48d4fb62611d841bd7562a6c03c9f`
- **回滚方法**：
  1. 将备份目录中的 `Script.pvf` 覆盖回 `S:\90cn\ServerS5A3\runtime\docker\data\Script.pvf` 与 `S:\90cn\新客户端\client\Script.pvf`；
  2. 将代码仓切回 `backup/20261205-pre-bastetordeal` 并重新构建/重启服务端容器。

---

## 2. 现有资源盘点（为什么无需重制美术或外部补包）

### 2.1 客户端 `ImagePacks2`（已全部内置，共 40 个 NPK）
- **UI / 选图 / 迷宫特效**：
  - `sprite_interface2_event_chn_event_2018_180917_bastetordeal.NPK`
  - `sprite_interface2_gcontents_180918_bastetordeal*.NPK`（含 `selectdungeon`、`bastetmapeffect`、`trapmapeffect`、`colorresound`、`item`）
- **城镇 / NPC / 地下城瓦片 / 机关**：
  - `sprite_map_gcontents_180802_bastetordel*.NPK`、`sprite_map_gcontents_180916_bastetordel*.NPK`
- **怪物与 Boss**：
  - `sprite_monster_gcontents_180917_bastetordeal_{boss,lightbringer,powerofdivision,scarab,treasureguardian}.NPK`
- **外观/宠物**：
  - `sprite_character_common_aura_chn_2018_nationalday_aura.NPK`
  - `sprite_creature_chn_2018_bastetordel.NPK`

### 2.2 `Script.pvf` 现存脚本（共 4,456 个文件）与缺口

| 资源类型 | 现有文件 | `.lst` 注册状态 | 备注 / 关键 ID |
| --- | --- | --- | --- |
| 活动参数 | `etc/chn_bastetordeal.etc` | 存在 | 每日 1 次、7 层教学 `4979..4985`、倒悬金字塔 2 层 |
| 活动城镇 | `town/chn_bastetordeal.twn`（太阳之城） | **缺失** | 空位 `112`（介于 `111` 与 `113`），`area 0` 挂 `[dungeon gate] 142`，需求 Lv50 + 任务 `8914` |
| 世界地图 | `worldmap/20180918_bastetordeal.wdm` | **已注册 `142`** | UI 指向 `worldmap/ui/chn_proga.xui`（背景已是 `180918_BastetOrdeal/SelectDungeon/base.img`，含 9 个按钮 `4979..4987`） |
| 地下城 `.dgn` | `tuto_01..07.dgn`、`normal_01.dgn`、`hard_01.dgn` | **缺失** | `4979..4985`（王室陵墓 1~2 层 + 巴斯泰托的试炼 1~5 层）、`4986`（王室陵墓 6×3）、`4987`（巴斯泰托的试炼 6×6） |
| 地下城 `.map` | 476 张 `.map`（210 normal + 210 hard + 56 tuto） | **缺失** | 经 `tuto_01..07`、`normal_01`、`hard_01` 与 `test_01..08` 交叉验证，精确占据 `306001148..306001623` 连续区间（详见 2.3） |
| NPC `.npc` | 5 个（均带 `[open visible event] 2471`） | **缺失** | `20464` 艾普西隆、`20465` 埃欧塔（商店）、`20466` 城镇阿尔法、`20467` 赛丽亚旅馆入口阿尔法（原 ID `20462` 已被 `chn_event_hellevent.npc` 占用，需改用空闲 ID `20467` 并写入 `(r)gate_seria.map`） |
| 引导任务 `.qst` | `bastetordeal_01.qst`、`bastetordeal_02.qst` | **缺失** | `8914`（探险家阿尔法的求助，对话即完成）、`8915`（探索金字塔）；需同步将 NPC 引用 `20462` 改为 `20467` 并补 `[show quest on event] 2471` |
| 怪物 / 被动对象 | 50 个 `.mob`、200 个 `.obj` | **已注册** | `monster.lst` 已注册 49/50（含 `110720..110786`）；`passiveobject.lst` 已注册 197/200（含门对象 `2092239..2092248`、斯芬克斯与机关对象） |
| 独立掉落 | `etc/independent_drop.etc` | **已存在** | `110776`/`110777` 掉 `490009487` 试炼凭证×6（`110777` 额外掉 1 件 Lv85 诅咒史诗）；`110778`/`110779` 掉 `3330` 邀请函或 `490009486` 巴斯泰托的气息；`110774`/`110775` 掉 `490009487`×6 + 卡片礼盒 `490009485` / 诅咒史诗 |
| 活动商店 | `itemshop/chn_bastet_ordeal.shp` | **已注册 `400000033`** | 绑定 NPC `20465` 埃欧塔，16 件商品全部在 `stackable.lst` 中存在 |
| 道具过期时间 | 62 个活动道具仍为 `2018-11-15 06:00:00` | **需顺延** | 12 个消耗品/材料（`490009486` 巴斯泰托的气息、`490009488` 药水、`490009462..490009471` 10 套解咒之书）+ 50 件 Lv85 诅咒史诗防具（`400050074..400290067`）均需改到 `2028-12-31 06:00:00` |

### 2.3 476 张地下城 `.map` ID 精确反推与证明

通过交叉核对 `normal_01.dgn`、`hard_01.dgn`、`tuto_01..07.dgn`、`test_01..08.dgn` 及每张 `.map` 的 `[greed]` 门向字母（`00..14` 精确一一对应 `BB..PP`）：

1. **普通迷宫 `normal_01.dgn`（4986）：`306001148 .. 306001357`（210 张 = 14 组 × 15 门型）**
2. **困难迷宫 `hard_01.dgn`（4987）：`306001358 .. 306001567`（210 张 = 14 组 × 15 门型）**
   - 14 组偏移顺序（每组 15 张，对应 `00..14` = `BB..PP`）：
     - `group  0`（+0）：`start`（起点房）
     - `group  1`（+15）：`sphinx`（Boss 下方的斯芬克斯门卫房，对应 `[map force] [normal]` 与 `up_hard_boss_gate.obj`）
     - `group  2`（+30）：`boss`（Boss 宝物房）
     - `group  3`（+45）：`nomal`（普通怪房，4 选 1 槽位 0）
     - `group  4`（+60）：`trigger`（火炉触发器房，4 选 1 槽位 1）
     - `group  5`（+75）：`map`（地图碎片房，4 选 1 槽位 2）
     - `group  6..13`（+90..+195）：`ordeal01 .. ordeal08`（8 种试炼机关房，由 `test_01..08.dgn` 逐一交叉证实）
3. **教学/阶梯试炼 `tuto_01..07.dgn`（4979..4985）：`306001568 .. 306001623`（56 张，连续无空洞）**
   - `tuto_01`：`306001568..306001572`（5 张）
   - `tuto_02`：`306001573..306001578`（6 张）
   - `tuto_03`：`306001579..306001585`（7 张）
   - `tuto_04`：`306001586..306001593`（8 张）
   - `tuto_05`：`306001594..306001602`（9 张）
   - `tuto_06`：`306001603..306001612`（10 张）
   - `tuto_07`：`306001613..306001623`（11 张）

---

## 3. 阶段 A：最小可玩完整闭环（当前实施）

### 3.1 目标体验
不修改 `DNF.exe`，通过可复现的 `Script.pvf` 补丁工具 + `ServerS5A3` 原生事件与城镇/副本体系接入，实现完整可玩闭环：
1. 赛丽亚旅馆门口出现活动 NPC「阿尔法（`20467`）」；
2. 50 级以上角色与阿尔法对话完成 1 步引导任务 `8914`（探险家阿尔法的求助），即可通过阿尔法传送进入原版活动城镇 **太阳之城（Town `112`）**；
3. 太阳之城内 NPC「埃欧塔（`20465`）」可正常打开原版活动商店（`400000033`），使用 **巴斯泰托的气息（`490009486`）** 与 **试炼凭证（`490009487`）** 兑换全部 16 件商品（90 自制史诗武器礼盒、85 诅咒史诗防具礼盒、解咒之书礼盒及 10 套返物礼盒、巴斯泰托的回忆、神秘猫咪宠物、特制药水）；
4. 走太阳之城传送门进入 **世界地图 `142`**，9 个地下城按钮（`4979..4985` 1~7 层、`4986` 王室陵墓、`4987` 巴斯泰托的试炼）全部无重叠可见并可直接进入；
5. 副本内完整游玩原版地图、怪物、试炼房、BGM、Boss 与 `etc/independent_drop.etc` 原生掉落；通过活动开关 `2471`（默认开启，可由管理接口随时开关）统一管控可见性与准入。

### 3.2 阶段 A 的 PVF 补丁内容（由 `go-server/cmd/scratch/pvfbastetordeal` 自动化生成）
所有改动基于备份原始 `Script.pvf` 生成全新输出文件，不覆盖源文件：
1. **补齐 5 张 `.lst` 索引**：
   - `town/town.lst` 追加 `112 chn_bastetordeal.twn`
   - `dungeon/dungeon.lst` 追加 `4979..4987`
   - `map/map.lst` 追加 `306001148..306001623`（476 张，生成后自动用 `worldmap.LoadSource` 全量校验）
   - `npc/npc.lst` 追加 `20464`、`20465`、`20466`、`20467`
   - `n_quest/quest.lst` 追加 `8914`、`8915`
2. **赛丽亚门口 NPC 与引导任务衔接**：
   - `map/common/(r)gate_seria.map` 的 `[NPC]` 段追加 `20467 [left] 495 255 0`（独立无重叠站位，保留现有 `20462` 在 `(575, 245)` 不动）
   - `npc/chn_bastetordel_alpa_move.npc` 内部对白引用 `<npc::20462>` -> `<npc::20467>`
   - `bastetordeal_01.qst`（`8914`）与 `bastetordeal_02.qst`（`8915`）将 NPC 引用 `20462` 改为 `20467` 并追加 `[show quest on event] 2471`
3. **阶段 A 协议去阻断（保障不动 EXE 即可顺畅进图/通关）**：
   - 9 个 `.dgn` 文件剥离 `[bastet ordeal dungeon]`、`[bastet ordeal map info]` 与 `[dungeon minimap off]`（使选图按钮与小地图走标准地下城协议，不等待阶段 B 的专用初始化封包）
   - `passiveobject/gcontents/180918_bastetordeal/map/sphinx/action/sphinx_action_01.act` 去掉 `[BASTET ORDEAL TRIGGER CHECK] 0` / `[RETURN MAP MOVE]` 踢出分支，改为进入后自动震动销毁放行
   - `passiveobject/gcontents/180918_bastetordeal/map/cmt/action/duest_tornado_basic.act` 去掉 `[BASTET ORDEAL TRIGGER CHECK] 1` 条件使龙卷风门自动开启
   - `worldmap/ui/chn_proga.xui` 调整 `IDC_WORLDMAP_BUTTON8`（`4986`：`382,380` -> `560,355`）与 `IDC_WORLDMAP_BUTTON9`（`4987`：`382,200` -> `560,205`），解决 9 按钮同时显示时的重叠问题
4. **顺延 62 个活动道具过期日期**：
   - 12 个消耗品/材料（`490009462..490009471`、`490009486`、`490009488`）+ 50 件 Lv85 诅咒史诗防具（`400050074..400290067`）的 `[expiration date]` 从 `2018-11-15 06:00:00` 顺延至 `2028-12-31 06:00:00`。

### 3.3 阶段 A 的 `ServerS5A3` 服务端改动
1. **`go-server/internal/services/dnfbridge/bastet_ordeal_activity.go`**（参照 `epic_road_activity.go`）：
   - 定义 `currentBastetOrdealEventID uint16 = 2471`、`currentBastetOrdealTownID int64 = 112`、`currentBastetOrdealWorldMapID int64 = 142`。
   - `validateCurrentBastetOrdealActivity(source)` 校验补丁后 PVF 的 NPC `20467`/`20465`/`20466`、任务 `8914`/`8915`、商店 `400000033`、太阳之城 `112` 传送落点 `(1028, 312)` 以及 `4979..4987` 副本存在性；未打补丁的 PVF 自动优雅降级返回 `false`，不影响任何现有测试或实例。
2. **`activity_controls.go` & `online_event_spend_time.go`**：
   - 注册活动控制项 `2471`（`远古之神的试炼（2018国庆活动）`，`official-24.9` 默认启用，可热配置开关）。
   - 当 `currentBastetOrdealActivityAvailable()` 为真时，通过既有 `op108` 目录广播事件 `2471`。
3. **`town_move.go`**：
   - 参照史诗之路 Town `50` 守卫：在 `official-24.9` 下，若活动 `2471` 未启用或 PVF 资源校验未通过，拒绝进入 Town `112`。
4. **回归测试 `bastet_ordeal_activity_test.go`**：
   - 覆盖补丁后真实 PVF 校验、NPC 落点校验、`op108` 事件 `2471` 下发、活动关闭阻断 Town `112`、以及 9 个副本 `4979..4987` 全部迷宫房间的可解析性与 `independent_drop.etc` 掉落验证。

### 3.4 阶段 A 验收清单
- [x] `pvfbastetordeal` 成功产出补丁 `S:\90cn\backups\20261205-pre-bastetordeal\Script.bastet-stageA.pvf`（137,258,704 bytes，SHA256 `89a96908ef705d3c7779018895660fc10aa768eb7db50c7831e76c5f579d2350`）：1,169,987 个未改文件逐字节保留，476 张地图、9 个副本（326 个迷宫房间格 / 1,055 个候选图）、太阳之城（Town 112 Area 0 落点 `(1028,312)`）、4 个 NPC、2 个任务、62 个过期时间延期及 `chn_proga.xui` 坐标全部通过自动解析校验。
- [x] Go `vet` + 单元测试 + 真实补丁/原始 PVF 对照测试全部通过，Linux 正式服务端二进制编译通过。
- [ ] 部署到 Win10 服务端 + 同步客户端 `Script.pvf` 后实机验证：
  - 赛丽亚旅馆门口可见阿尔法并接取/完成 `8914`
  - 传送进入太阳之城，埃欧塔商店打开正常且兑换物品不瞬间过期
  - 进入 `worldmap 142`，9 个副本无重叠且可进图战斗、击杀 Boss 掉落材料并正常结算回城

---

## 4. 阶段 B：原版专属机制 100% 还原（后续迭代路线）

在阶段 A 实机验证稳定后，按需逐步恢复原版活动机制（恢复被阶段 A 剥离的 `.dgn` 标记与 `.act` 条件）：

1. **阶段解锁与选图切换（`etc/chn_bastetordeal.etc`）**：
   - 持久化账号/角色每日进入次数（`max daily play count = 1`，06:00 重置）与 7 层教学进度（`4979..4985` 逐层解锁）；
   - 7 层教学全通后，选图界面从 `BUTTON1..7` 自动切换为 `BUTTON8/9`（`4986` 王室陵墓 / `4987` 巴斯泰托的试炼），恢复 `chn_proga.xui` 原始坐标。
2. **动态迷宫布图算法（`[bastet ordeal map info]`）**：
   - 在 `worldmap.Resolver` / 副本运行时为 `normal_01`（6×3）与 `hard_01`（6×6）实现动态房型分配器：按 `[object count]`（`trigger=3`、`map piece=3/5`、`trap=3/7`）从每格 4 候选 `[nomal, trigger, map, ordeal]` 中抽取精确配比，并强制 `[map force]` 格落位斯芬克斯房。
3. **客户端专属同步封包（需逆向/抓包 `official-24.9` `DNF.exe`）**：
   - 还原 `[bastet ordeal dungeon]` 的入场同步包：迷宫小地图遮罩（`ui/gcontents/180918_bastetordeal/map/map.xui`）、`[BASTET ORDEAL MAP SEARCH]` 点亮碎片通知、`[BASTET ORDEAL TRIGGER BREAK]` 火炉计数广播（集齐 3 个火炉后满足 `[BASTET ORDEAL TRIGGER CHECK] 1`，自动破除斯芬克斯与龙卷风屏障）。
4. **倒悬金字塔 2 层与太阳之城三阶段演出**：
   - 支持 `town/chn_bastetordeal.twn` 的 `[phase shift]`（`by event 1/2` 切换 `Town00` / `Town01` / `Town02` 三个时间视觉阶段）及倒悬金字塔 2 层（`reverse pyramid floor = 2`）连续推进。

## 阶段 B 实现记录（2026-12-05）

为在**不修改加壳 `DNF.exe`** 的前提下兼顾原版体验与线上稳定性，阶段 B 完成了以下 4 项服务端与 PVF 升级：

1. **账号级两阶段进度与每日上限（`bastet_ordeal_state_v1`）**
   - 阶段 1 引导地下城（`4979..4985`，2 层王室陵墓 + 5 层巴斯泰托的试炼）按顺序逐层通关解锁；通关第 7 层（`4985`）后自动解锁阶段 2 反复地下城（`4986` 王室陵墓 / `4987` 巴斯泰托的试炼）。
   - `4986` 与 `4987` 共享账号每日 1 次通关奖励上限（按服务端 06:00 UTC+8 服务日重置，仅 Boss 通关结算时原子记账，失败重开不扣次数，重放 `op46` 幂等不重复累加）。
   - 支持环境变量微调：`DNFBRIDGE_BASTET_REPEAT_DAILY_LIMIT`（默认 `1`，`0`=不限）、`DNFBRIDGE_BASTET_TUTORIAL_DAILY_LIMIT`（默认 `0`=不限，可设 `2` 还原 2018 官方引导日限）、`DNFBRIDGE_BASTET_UNLOCK_ALL=1`（关闭顺序锁便于调试）。
2. **动态均衡迷宫房间分配（`4986` / `4987`）**
   - 进图构造拓扑前按 `[bastet ordeal map info]` 原版比例随机洗牌分配普通/火炉/地图/陷阱房间：`4986`（6×3，3 套迷宫）为 3 火炉 / 3 地图 / 3 陷阱 / 6 普通；`4987`（6×6，6 套迷宫）为 3 火炉 / 5 地图 / 7 陷阱 / 18 普通；起点、Boss 与斯芬克斯固定房不受影响，组队由队长冻结同步给队员。
   - 保持 `sphinx_action_01.act` 与 `duest_tornado_basic.act` 阶段 A 非阻断处理，避免未启用专用客户端协议时的卡房风险。
3. **系统聊天栏进度与拒绝提示**
   - 角色从太阳之城（Town `112`）进入选图界面时自动播报当前引导进度或反复奖励剩余次数；点击未解锁层或超限时回发标准拒绝包（不卡选图界面）并附带中文原因提示；通关时即时播报解锁下一层/反复地下城与当日进度。
4. **选图界面 `worldmap/ui/chn_proga.xui` 3 列无重叠重排**
   - 全部 9 个 `168×73` 按钮重排为 3 列（`x=180 / 400 / 620`，`y=145 / 240 / 335..365`），在中心锚点与左上锚点两种解释下均满足水平间距 `>=52px`、垂直间距 `>=22px`、零重叠且完整位于 `800×600` 安全区内。

## 阶段 C 修正记录（2026-12-05）

实机反馈三点：通关后卡在翻牌行、INS 无地图、选图一次显示 9 张图。

1. **翻牌结算**：当前客户端不理会 `[disable clear reward]`，仍画出 4 张牌并等待服务端。构建器剥离 9 个 `.dgn` 中全部该标记，走普通翻牌结算；`cb5bf9d7` 的服务端兼容逻辑保留但不再触发。
2. **INS 地图**：羊皮纸地图是 `[bastet ordeal dungeon]` 专属模式（地图碎片、火炉计数封包未知），加壳 EXE 下不启用；`[dungeon minimap off]` 已剥离，普通小地图保留。
3. **按角色进度显示**：官方 `.wdm` 写法为 `地下城 [in progress] 任务`（如 `noirpera.wdm`、`timegate.wdm`），`AradCartel.wdm` 也存在任务完成前选图为空的官方状态。新增任务 `8918..8924`：
   - 「试炼引导：<层名>」，阿尔法 `20466` 接取，`[complete npc index] -1` 在任务窗口提交，前置依次为 `8915` 与上一层；`[clear map]` 目标为该层 Boss 房地图 ID。
   - `.wdm` 为 `4979 [in progress] 8918 … 4985 [in progress] 8924 4986 8924 4987 8924`；`chn_proga.xui` 恢复原坐标（同一时刻只显示一个引导按钮或两个反复按钮）。
   - 服务端 `ValidateBastetOrdealEntry` 读取角色任务进度镜像地图条件；账号账本只保留每日次数（`HighestTutorialCleared` 仅作历史）。
   - 流程：接任务 → 选图出现该层 → 通关翻牌 → 任务窗口提交 → 找阿尔法接下一层；第 7 层提交后只显示两张反复地下城，账号每日 1 次奖励。
