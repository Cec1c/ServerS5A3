# 城镇 FPS 深度优化（P0 / P1）与团本面板卡顿修复（Raid）

本目录公开 N03（城镇 FPS 深度优化 P0/P1）与 N04（团本面板卡顿修复）的客户端 freestanding 源码、MASM 汇编叠加器、挂点定义与离线 Unicorn 验证套件。

## 叠加顺序与内存分区

三层补丁基于已整合 `imefix` 的固定基址（`0x00400000`）x86 客户端按 **`imefix` → `P0` → `P1` → `Raid`** 顺序无重叠叠加，各自占用 `.fix101`（RX）与 `.fxstate`（RW）中互不冲突的保留区间：

| 层次 | 子目录 | `.fix101` RX 区间 | `.fxstate` RW 区间 | 核心优化内容 |
|---|---|---|---|---|
| **P0** | `client-p0/` | `0x072E9000..0x072EC000` (12 KiB) | `0x072FCF00..0x072FCF60` (96 B) | P0-B：城镇人群隐藏判定通道缓存（`crowd.inc`），降低城镇密集人群每帧渲染开销。 |
| **P1** | `client-p1/` | `0x072EC000..0x072F0000` (16 KiB) | `0x072FCF60..0x072FCFC0` (96 B) | SpriteBatch 影子顶点缓冲合并（减少 >95% `VB->Lock`）；角色/公会名 `%s` 快速格式化（`p1_format.inc`）；城镇名牌 LRU 字体图集缓存（`p1_names.inc`）。 |
| **Raid** | `client-raid/` | `0x072F0000..0x072F1000` (4 KiB) | `0x072FCFC0..0x072FD000` (64 B) | 团本成员列表按需脏标记与缩容尾项同步；构造期延迟加载 `MemberWindow.img` 并在路由 2 下缓存单次加载结果（含失败负缓存）。 |

## 依赖

- Windows MSVC x86 工具链：`cl.exe`、`link.exe`（P0/P1）与 `ml.exe`（Raid），以及 Windows SDK UCRT 头文件。
- Python 3.11+ 与 `pefile`、`capstone`、`unicorn`。

## 叠加构建与离线验证

所有路径均需显式传入，不会覆盖输入文件：

```text
# 1. 构建并验证 P0
python client-p0/build_p0_exe.py --input DNF.imefix.exe --output out/DNF.p0.exe --receipt out/p0_build.json
python client-p0/verify_p0_exe.py --input DNF.imefix.exe --candidate out/DNF.p0.exe --build-receipt out/p0_build.json --report out/p0_verify.json

# 2. 在 P0 之上叠加 P1 并验证
python client-p1/build_p1_exe.py --input out/DNF.p0.exe --reference DNF.imefix.exe --output out/DNF.p0_p1.exe --receipt out/p1_build.json
python client-p1/verify_p1_exe.py --input out/DNF.p0.exe --reference DNF.imefix.exe --candidate out/DNF.p0_p1.exe --build-receipt out/p1_build.json --report out/p1_verify.json

# 3. 在 P0+P1 之上叠加 Raid 并验证
python client-raid/build_raid_exe.py --input out/DNF.p0_p1.exe --reference DNF.imefix.exe --output out/DNF.p0_p1_raid.exe --receipt out/raid_build.json
python client-raid/verify_raid_exe.py --input out/DNF.p0_p1.exe --reference DNF.imefix.exe --candidate out/DNF.p0_p1_raid.exe --build-receipt out/raid_build.json --report out/raid_verify.json
```

> 说明：本公开版本仅包含通用客户端优化（P0-B 城镇人群判定缓存、P1 批量渲染与名牌缓存、Raid 面板卡顿修复）；针对未公开宠物外观模块的热路径补丁已按公开边界剥离。`verify_p0_exe.py` 默认执行可复现构建、PE 契约、边界叠加探测与 P0-B 群聚差分测试。
