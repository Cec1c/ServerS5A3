# 中文输入法按住按键掉帧与 TSF/IMM32 桥接修复（ImeFix）

本目录公开 N02 客户端静态 TSF/IMM32 兼容桥接源码、构建注入脚本及 Unicorn 离线仿真校验脚本。

## 修复原理

1. **战斗/非输入态快速直通（消除按住技能键掉帧）**：DNF 原生在关闭聊天框后仍会将聊天 `CEdit` ID 留在全局焦点槽位 `[0x055ADB00]` 中，导致开启中文输入法按住技能键时持续触发大量候选窗与 IMM32 查询开销。`ImeFixWndProc` 以原生捕获标志 `[0x0659063E]` 为权威判定：当未处于输入法捕获且无未完成桥接状态时零开销直接回落 `kOrigWndProcChain`。
2. **TSF 结果提交与回车同步修复**：处理仅发 `WM_IME_COMPOSITION(GCS_RESULTSTR)` 不发 `WM_CHAR` 的现代中文输入法场景，及时刷新活跃单行/多行编辑器、关闭残留候选窗并同步修复光标区间与回车提交。
3. **活跃编辑器安全追踪与 `.cftext` 共存**：挂接 `CEdit::Process`（`0x0385B7E0`）、`CMultiLineEdit::Process`（`0x0385E8B0`）与 `CControl::~CControl`（`0x038285A0`）防止悬空指针，并在 `.cftext` 自定义文本回调激活时完全让出控制权。

## 内存与节布局约定

- RX 代码腔：`.fix101` 节内 `0x072E8000..0x072F0000`（上限 `0x8000` 字节，由 `build_imefix_exe.py` 编译并重定位）。
- RW 状态块：`.fxstate` 节内 `0x072FCE00..0x072FCF00`（`0x100` 字节，必要时将 `.fxstate` 的 `VirtualSize` 扩展至 `0xF00`）。
- WndProc 入口链：从输入 EXE 的 `0x023E1850` 解码并校验现有 `E9 rel32`。公开 V217 的原目标为 `0x06E83910`，既有 `0x072E5880` 链也可沿用。构建脚本通过 `IMEFIX_ORIG_WNDPROC` 编译宏将实际目标注入 carrier，并在回执中记录 `original_wndproc` 与入口原字节；验证脚本按同一回执执行续链仿真。
- 输入须为 x86 PE32，入口和原目标须有可执行节内的文件字节；非 E9、未映射/非执行目标以及指向本次补丁区的重复挂接均拒绝。其余挂点原字节、代码腔和状态块检查保持不变；自动解码一处跳转不代表任意 EXE 都兼容此配方。

## 构建与校验

需在 Windows 下安装 MSVC x86 工具链、Windows SDK UCRT 头文件，以及 Python 依赖（`pefile`、`capstone`、`unicorn`）：

```text
python build_imefix_exe.py --input baseline.exe --output out/DNF.imefix.exe --receipt out/build_receipt.json
python verify_imefix_exe.py --candidate out/DNF.imefix.exe --receipt out/build_receipt.json
```

如需显式指定工具链路径，可附加 `--msvc-dir` 与 `--ucrt-include`。

可加 `--orig-wndproc 0x06E83910` 断言输入链身份；该参数必须与解码结果一致，不用于覆盖原目标。已有回执若包含 `WndProc_entry` 原始 E9 字节，也可由验证脚本还原续链目标。这里只生成独立候选，保留原 EXE；双包客户端联验和正式资源发布单独进行。
