# 武器幻化攻击音效修复 v3（`.wasnd`）

本目录公开 N01 武器幻化攻击音效修复的 freestanding x86 C++ 源码、分支校验夹具、节注入与 PE 布局验证脚本。

## 修复原理

原生 `0x0277A57A` 处调用 `0x0255E600` 检查武器自身音效标记。武器幻化启用时，若原武器标记为 0，攻击音效会丢失。`src/weapon_sound.cpp` 编译到独立代码节 `.wasnd`（默认 `0x072E5000`）：

1. 先调用原生 `0x0255E600`（Native-first）：若原生已返回 `true`，直接返回，不依赖角色或幻化表状态。
2. 仅当原生返回 `false` 时，通过 IAT `VirtualQuery`（`0x06F21038`）做可读性校验，依次验证武器 vtable（`0x049D0B14`）、角色槽位 12 装备指针、`kSceneData`（`0x072E4140`）哈希桶中的活跃绑定以及 `sample + 0xFDC` 覆盖层指针是否匹配。
3. 全部校验通过后返回 `true`，且完整保留寄存器与标志位。

## 文件说明

- `src/weapon_sound.cpp`：`.wasnd` 钩子主体与 `WeaponSoundHook` 裸函数入口。
- `test/branch_harness.cpp`：独立 x86 分支/寄存器/栈/边界指针校验程序（覆盖 13 组用例）。
- `build_hook.py`：使用 MSVC x86 编译 `weapon_sound.cpp`，产出 `.wasnd` 二进制载荷、`manifest.json` 与构建回执。
- `build_test.py`：使用 MSVC x86 编译 `test/branch_harness.cpp`。
- `verify_integration.py`：扩充 PE 节表头、追加 `.wasnd` 节、重写 `0x0277A57A` 调用点，校验校验和、虚拟/物理节不重叠及反汇编结果。
- `manifest.json`：参考节配置与挂点清单。
- `tools/`：通用 PE 节、导入表、常量扫描与 Capstone 反汇编辅助脚本。

## 构建与校验

需在 Windows 下安装 MSVC x86 工具链（如 Visual Studio 14.44 x86）及 Python 依赖（`pefile`、`capstone`）。所有输出路径须显式指定，不覆盖输入文件：

```text
python build_hook.py --input baseline.exe --output-bin out/wasnd.bin --manifest out/manifest.json --receipt out/build_receipt.json
python verify_integration.py --input baseline.exe --wasnd-bin out/wasnd.bin --build-receipt out/build_receipt.json --output out/DNF.wasnd.exe --receipt out/layoutcheck.json
python build_test.py --vcvars "C:\Program Files\Microsoft Visual Studio\18\Community\VC\Auxiliary\Build\vcvarsall.bat" --output out/branch_harness.exe
```

注：默认基线 SHA-256 为 `0f27b90d920c0a871c59fbe2956602dfa6855d2e3e57d72469cf69fd3d47fe3a`。如移植到其他累计版本，请重新核对 `src/weapon_sound.cpp` 中的 `kSceneData` / `kVirtualQuerySlot` 与挂点 `0x0277A57A`，并传入 `--expected-base-sha256 ""`。
