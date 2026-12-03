# 中文输入法按住按键掉帧与 TSF/IMM32 桥接修复（ImeFix）

本目录公开 N02 客户端静态 TSF/IMM32 兼容桥接源码、构建注入脚本及 Unicorn 离线仿真校验脚本。

## 修复原理

1. **战斗/非输入态快速直通（消除按住技能键掉帧）**：DNF 原生在关闭聊天框后仍会将聊天 `CEdit` ID 留在全局焦点槽位 `[0x055ADB00]` 中，导致开启中文输入法按住技能键时持续触发大量候选窗与 IMM32 查询开销。`ImeFixWndProc` 以原生捕获标志 `[0x0659063E]` 为权威判定：当未处于输入法捕获且无未完成桥接状态时零开销直接回落 `kOrigWndProcChain`。
2. **TSF 结果提交与回车同步修复**：处理仅发 `WM_IME_COMPOSITION(GCS_RESULTSTR)` 不发 `WM_CHAR` 的现代中文输入法场景，及时刷新活跃单行/多行编辑器、关闭残留候选窗并同步修复光标区间与回车提交。
3. **活跃编辑器安全追踪与 `.cftext` 共存**：挂接 `CEdit::Process`（`0x0385B7E0`）、`CMultiLineEdit::Process`（`0x0385E8B0`）与 `CControl::~CControl`（`0x038285A0`）防止悬空指针，并在 `.cftext` 自定义文本回调激活时完全让出控制权。

## 内存与节布局约定

- RX 代码腔：`.fix101` 节内 `0x072E8000..0x072F0000`（上限 `0x8000` 字节，由 `build_imefix_exe.py` 编译并重定位）。
- RW 状态块：`.fxstate` 节内 `0x072FCE00..0x072FCF00`（`0x100` 字节，必要时将 `.fxstate` 的 `VirtualSize` 扩展至 `0xF00`）。
- WndProc 入口链：`0x023E1850` 需为既有的 `jmp 0x072E5880`（`e9 2b 40 f0 04`），`imefix_carrier.cpp` 通过 `kOrigWndProcChain = 0x072E5880` 续链。

## 构建与校验

需在 Windows 下安装 MSVC x86 工具链、Windows SDK UCRT 头文件，以及 Python 依赖（`pefile`、`capstone`、`unicorn`）：

```text
python build_imefix_exe.py --input baseline.exe --output out/DNF.imefix.exe --receipt out/build_receipt.json
python verify_imefix_exe.py --candidate out/DNF.imefix.exe --receipt out/build_receipt.json
```

如需显式指定工具链路径，可附加 `--msvc-dir` 与 `--ucrt-include`。
