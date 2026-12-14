# 女圣职者一觉剧情衔接

**待下次 `Script.pvf` 发版窗口合入。** 当前交付离线配方，游戏内表现待验收。

女圣职者变身阶段过早击杀会提前满足 Trigger 1 的怪物计数条件，而 CIN 6017 的 3 秒气泡与 CIN 6019 互斥，Trigger 2 在尝试播放 6019 时耗尽唯一一次 `[LIMIT] 1`，导致剧情无法继续。

## 精确改动

仅修改 `map/cataclysm/firstawakening/priest_f/action/57998.act`。Trigger 1 初始关闭，等 CIN 6017 结束后由 Trigger 16 调用 Behavior 9 开启。原有检测和转职分支继续处理后续剧情，保留 `6017.cmt` 的移动设置。

以下按 token 展示。编号从 0 开始，原 Trigger 0–15、Behavior 0–8 编号不变。原第 33 号 token 后插入 2 项，末尾追加 12 项，共 389 → 403 项。

```diff
@@ Trigger 1 @@
 [TRIGGER]
+[ENABLE]
+[OFF]
 [WHICH]
 [MONSTER]
 [CHECKUP]
 [IS INDEX]
 65495
 [/IS INDEX]
 [/CHECKUP]
 [CHECKED NO]
 [=]
 0
 [DO BEHAVIOR]
 [ME]
 1
 [/TRIGGER]
@@ Behavior 8 之后追加 Trigger 16 和 Behavior 9 @@
 [BEHAVIOR]
 [SET ACTION]
 [CUSTOM]
 1
 [NOW]
 [/BEHAVIOR]
+[TRIGGER]
+[ON END CINEMATIC]
+6017
+[DO BEHAVIOR]
+[ME]
+9
+[/TRIGGER]
+[BEHAVIOR]
+[TRIGGER]
+1
+[ON]
+[/BEHAVIOR]
```

## 离线应用

在本目录使用 Python 3.10+ 和支持 schema 2 的 PVF-CLI。将输入指向本次打包的累计版本，输出选用支持硬链接的目录和新文件名。

```text
python apply_57998_pvf.py --input Script.pvf --output new/Script.pvf --cli pvf.exe
python -m unittest discover -s . -v
```

省略 `--cli` 时先读环境变量 `PVF_CLI`，默认使用 `pvf.exe`。脚本按目标条目的原始 SHA256 `b365f6c17410f2545524925bf1a8aa15ce56b139927d1a199f78e1c083388e4f` 识别基线，允许其他条目已更新。新增标签由 CLI 按文本写入字符串表。执行 `patch`、`verify` 并逐项读回通过后才创建输出。

已应用相同补丁时提示 `already patched` 并成功退出，不生成新文件。遇到其他版本或输出已存在时停止，保留原文件。

## 实机复现与对照验收

在隔离环境使用相同客户端和任务进度，对原包和候选包分别执行下列场景。每次重置至女圣职者一觉任务对应房间，优先使用触发 CIN 6019 的分支。

1. 变身后前 6 秒内击杀，记录 CIN 6017 结束后剧情是否继续。
2. 在 CIN 6017 的 3 秒气泡显示期间击杀，检查原包是否停在当前房间。候选包应等气泡结束，再播放一次 CIN 6019。
3. 等气泡结束再击杀，核对两包均能正常推进。检查候选包在气泡期间仍可移动。

逐项确认候选包无剧情重叠、漏播或重复播放，并能进入 `53663.map`。其余转职分支按各自的 CIN 6018–6022 核对后续剧情和转场。
