# V220 兼容修复与可选活动

本批以公开 V220 Pack A 和 Pack B 为输入。客户端和资源脚本只生成独立候选，合并源码不会替换已有客户端或发布资源。一个包的 EXE、PVF 和资源始终成套使用。使用下列命令时替换示例路径，输出文件或目录必须尚不存在。

## 服务端范围

| 来源 | 默认行为 | 验收要点 |
| --- | --- | --- |
| [#154](https://github.com/Cec1c/ServerS5A3/pull/154) | 商城和 NPC 商店按 PVF 分流宠装，金币和材料购买在确认后刷新宠物栏 | 人物背包满、宠装段满、扣款回滚、穿戴、重登。未采用 Buff 登记的截断回退 |
| [#167](https://github.com/Cec1c/ServerS5A3/pull/167) | 人物书 1034–1037、1231、1232 及个人决斗书 10093724。公会书 1200–1202 需要配置等级门槛 | 过期、锁定、满级和扣书回滚。确认个人决斗升级后的经验和段位；团队决斗模式拒绝该书 |
| [#148](https://github.com/Cec1c/ServerS5A3/pull/148) | 490702738 在赛丽亚房间按公开 PVF 从 Lv1–10 升至 Lv85 | 验证职业选择、动作 190、两份角色快照及重登。普通满级胶囊仍用 op418，不迁移旧任务 |
| [#151](https://github.com/Cec1c/ServerS5A3/pull/151) | 安徒恩保留个人选牌期限，普通牌确认后再显示已翻开的队友牌 | 先后手、断线恢复、自动翻牌和切换阶段 |
| [#161](https://github.com/Cec1c/ServerS5A3/pull/161) | [账号键位同步](HOTKEY_ACCOUNT_SYNC.md) 默认关闭 | 全账号切换至单角色后新建角色、缔造者独立模板、读取失败或超长配置 |
| [#108](https://github.com/Cec1c/ServerS5A3/pull/108) | [终局通知](DOCKER_RUNTIME_REFERENCE.md) 默认关闭。启用前确认客户端 626 支持 | 结算回滚、重试、团内和同进程跨频道范围、单人及团队文案 |

## 客户端离线配方

[排行榜与战令](https://github.com/Cec1c/ServerS5A3/pull/109) 和 [团本播报](https://github.com/Cec1c/ServerS5A3/pull/108) 可按需选择。以下示例同时启用。仅修排行榜时在两个命令中都去掉 `--notice`，仅适配播报则去掉 `--rank`。构建命令省略 `--output` 时只做内存核对。验证命令需要 Unicorn。

```text
python scripts/client/v220_contributions.py --input DNF.v220.exe --rank --notice --output DNF.candidate.exe
python scripts/client/verify_v220_contributions.py --input DNF.v220.exe --rank --notice --candidate DNF.candidate.exe
```

核对排行榜的打开与查询、战令红点与重置。播报按需设置 `DNFBRIDGE_RAID_CLEAR_ANNOUNCEMENT`。投递队列满时允许省略该条通知。模拟执行覆盖收发编号、接收分支及保留的升级房和名望功能入口，窗口显示需要真实客户端确认。

## 可选的远古之神试炼

[来源 #160](https://github.com/Cec1c/ServerS5A3/pull/160)。在 Linux 的 `go-server` 目录运行资源构建器。在仓库根目录执行其余两个 Python 命令。引导层结算页配方可使用原始 EXE，或上面生成的单项和组合候选。

```text
go run ./cmd/scratch/pvfbastetordeal -in Script.pvf -out Script.bastet.pvf
python scripts/client/bastet-tutorial-retry/build_candidate.py --input DNF.candidate.exe --output bastet
python scripts/client/bastet-tutorial-retry/verify_candidate.py --input DNF.candidate.exe --candidate-dir bastet
```

服务端和客户端需配套使用同一份活动 PVF。更换 PVF 后应按仓库流程重建相应索引，验证事件 2471 和城镇 112、前置任务 8914–8915、引导任务 8918–8924 及地图入口。默认引导逐层推进，普通和困难重复关共享账号每天一次通关，按 UTC+8 06:00 换日。构建器保留道具原始期限，过期活动物品的运营安排需单独决定。

未挂载完整活动资源时保持活动关闭。其他副本仍根据各自 DGN 中明确声明的零经验和禁用通关奖励标记进行结算。验收时同时检查普通副本发奖、引导层重试按钮、通关回城和卢克结算页。
