---
category: 功能修复
---

# 公开精选客户端与服务端修复、高并发优化及小悦账号统计 V2 配方

## 变更

- **客户端补丁源码与可重建配方**（`resource-recipes/20261203-selected-public/`）：
  - `N01` 武器幻化攻击音效修复 v3（`.wasnd` freestanding C++ 源码、分支夹具与构建验证）。
  - `N02` 中文输入法（IME）按住按键掉帧与 TSF/IMM32 桥接修复。
  - `N03 / N04` 城镇 FPS 深度优化（P0-B 城镇人群隐藏缓存、P1 批量 D3D9 VB 与名牌 LRU 缓存）与团本面板 1–3 秒卡顿修复（Raid 脏标记与延迟加载缓存）。
  - `N05` 超时空之战罗什黑屏恢复 v3（纯净 14 处 D3D9 渲染管线挂点与 Unicorn 校验）。
  - `N23` DNF 小悦账号统计界面 V2 美化重构（零外部素材依赖的程序化 NPK 重建脚本、重构 XUI 与同步钩子）。
  - 注：`N06` 队友进图职业初始化 v4 已由 PR #142 在 `resource-recipes/20261127-selected-public/client/party-render/build_party_v4.py` 完整公开，本批不重复提交。
- **服务端通用修复与玩法能力**（`N07–N16`、`N31`）：
  - `N07 / N14` 觉醒装扮选项持久化及设置项 `control 109` 转职特效同步。
  - `N08` 积分商城限购道具售罄精确错误码提示；`N09` 附魔师制作宝珠消耗强韧灵魂精髓与魔力溶解剂修复。
  - `N10` 超时空之战罗什 3+1 HP 投影与任务 8643 通关计数修复；`N11` 任务完成 op34 背包满错误码及每日任务 10019 跨日过期寻求对账与 op33 重放清理。
  - `N12` 升级秘药 Buff 切角与重登恢复；`N13` 原生多选礼盒确认弹窗修复与节日礼盒链审计及 PVF 配方（`resource-recipes/festival-choice-boxes/`）。
  - `N15` 帝国竞技场允许未学 Buff 换装技能作空组及有界入场拒绝诊断；`N16` 风振修炼场战斗消耗品（op44）与无色小晶块（op38）不消耗；`N31` 商城满三套付费礼包赠黄金雪人。
- **服务端高并发与性能优化**（`N03 / N04`、`N17`、`N18`）：
  - `N03 / N04` 城镇可见人数上限 AOI（默认 `K=30`，含组队/商店/30s 聊天豁免）与攻坚队详情/门票/目录批量查询与索引优化。
  - `N17` 宠物清房单事务合并与 26 号宠物槽窄读。
  - `N18` 拥挤频道 peer 写隔离与先释放 actor 锁、副本内公会名册隔离与短 TTL 客户端名册缓存、延迟进城初期公会刷新与轻量 op70 更新（公会在线节流默认 180s）。

## 验证

- 隔离 Linux 容器执行 `go list`、`go mod verify`、`go vet`、受影响领域/仓库/控制包单测、`dnfbridge` 专项回归与 Linux `amd64`（`-tags timetzdata`）正式构建；客户端 26 个 Python 配方通过 `py_compile`、`--help` 与零私服残留审查，`build_account_stats_npk.py` 独立重建 `sprite_interface_privateaccountstats001.NPK` 与基准逐字节一致；并交由 GitHub Actions `Verify` 工作流核验。
