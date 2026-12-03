# 客户端补丁源码与可重建配方（2026-12-03 精选公开）

本目录公开本次授权范围（N01–N05、N23）的客户端原生修复源码、构建/注入脚本、离线反汇编与 Unicorn 仿真验证套件，以及零外部素材依赖的程序化 NPK 重建器。所有脚本均采用显式 CLI 参数（`--input` / `--output` / `--receipt` 等），不包含本地绝对路径或二进制成品，也不覆盖输入文件。

> 注：**N06（队友进图职业初始化 v4）** 已由 PR #142 在 `resource-recipes/20261127-selected-public/client/party-render/build_party_v4.py` 完整公开，本批不重复提交。

## 目录清单

| 编号 | 目录 | 主题 | 关键交付物 |
|---|---|---|---|
| **N01** | `weapon-skin-sound/` | 武器幻化攻击音效修复 v3（`.wasnd`） | freestanding C++ 源码 `src/weapon_sound.cpp`、分支校验夹具 `test/branch_harness.cpp`、构建器 `build_hook.py`、PE 集成验证 `verify_integration.py`、通用分析脚本 `tools/` |
| **N02** | `imefix/` | 中文输入法按住按键掉帧与 TSF/IMM32 桥接修复 | freestanding C++ 源码 `imefix_carrier.cpp`、构建器 `build_imefix_exe.py`、静态反汇编与 5 组 Unicorn 验证 `verify_imefix_exe.py` |
| **N03 / N04** | `town-fps-and-raid-ui/` | 城镇 FPS 深度优化（P0/P1）+ 团本面板卡顿修复（Raid） | `client-p0/`、`client-p1/`、`client-raid/` 三层无重叠叠加源码、MASM 汇编器、构建器及完整差分/Unicorn 验证套件 |
| **N05** | `fiendwar-rosen-blackscreen-v3/` | 超时空之战罗什黑屏恢复 v3（纯净 14 挂点版） | 仅保留 14 处纯净 D3D9 / 渲染管线恢复挂点的 `build_candidate_v3.py` 与 9 组 Unicorn 校验器 `verify_candidate_v3.py` |
| **N23** | `account-stats-v2/` | DNF 小悦账号统计界面 V2 美化重构（纯净版） | 自包含程序化 NPK 生成器 `build_account_stats_npk.py`（确定性输出 12,530 B，SHA-256 `f064a9a25b58fd6c021875357bc7f56fb2eca39f48283b5883d9b91c0ee1deae`）、`AccountStats.refactored.xui` 与同步钩子注入校验脚本 `patch_dnf_account_stats.py` |

## 依赖安装

Python 侧依赖见 `requirements.txt`：

```text
python -m pip install -r requirements.txt
```

其中 `weapon-skin-sound/`、`imefix/` 与 `town-fps-and-raid-ui/` 另需 Windows 下的 MSVC x86 工具链（`cl.exe`、`link.exe`、`ml.exe` 及 Windows SDK UCRT 头文件）。`fiendwar-rosen-blackscreen-v3/` 与 `account-stats-v2/` 为纯 Python 构建与验证，不依赖 C++ 编译器。

## 推荐叠加与校验顺序

1. **D3D9 黑屏恢复链**：在 `resource-recipes/20261127-selected-public/client/party-render/build_blackscreen.py` 对应的 v1/v2 基础设施之上，运行 `fiendwar-rosen-blackscreen-v3/build_candidate_v3.py` 与 `verify_candidate_v3.py`。
2. **输入法与城镇/团本性能链**：按 `imefix` → `client-p0` → `client-p1` → `client-raid` 顺序叠加；各层在 `.fix101`（RX）与 `.fxstate`（RW）中占用互不重叠的保留区间。
3. **独立专项补丁**：`weapon-skin-sound/` 针对 `.wasnd` 独立节，`account-stats-v2/` 针对 `.bp0` 账号统计 XUI 与 `RefreshUI` 挂点及配套 NPK，可按对应子目录 `README.md` 独立重建与验证。

离线静态审计与 Unicorn 仿真验证不能替代实机渲染、音频与交互验收；在新基线或新工具链上重建后应重新保留构建回执并实机核对。
