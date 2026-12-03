# DNF 小悦账号统计界面 V2 美化重构（纯净配方版）

本目录公开 N23 DNF 小悦账号统计界面 V2 重构的完整可重建配方：自包含程序化 NPK 生成器、重构后的 `AccountStats.refactored.xui` 以及 `AccountStatsBeautifySync` 同步钩子注入与验证脚本。

## 内容说明

- `build_account_stats_npk.py`：零外部图片素材依赖，基于 Pillow 与 NumPy 程序化绘制全部 48 帧 `D3DFMT_A4R4G4B4` 精确对齐（通道值全为 17 的倍数，避免暗色通道下溢与色带）像素精灵图，直接打包并回环校验 `sprite_interface_privateaccountstats001.NPK`（内置 `sprite/interface/privateaccountstats001/accountstats.img`）。
- `AccountStats.refactored.xui`：重构后的 644×514（内部 630×502）界面布局定义，与上述 NPK 1:1 像素对齐。
- `patch_dnf_account_stats.py`：
  1. 在 `.bp0` 的嵌入式 XUI 槽位（`0x06F21300..0x06F2B49A`）原地写入重构版 `AccountStats.xui`（校验必需控件 ID 与槽位容量）。
  2. 在 `.bp0` 尾部空闲区（`0x06F20560`）写入 `AccountStatsBeautifySync` 钩子，并挂接 `0x06F1E08D` 处的 `RefreshUI` 调用：按 `[0x06F64170]`（周期页）与 `[0x06F64014]`（分组页）动态切换高亮框 `PS_TAB_ACT_0..2`、`PS_GRP_ACT_0..4` 及各分组对应的 KPI 卡片数量 `PS_CARD_0..4`（2/3/3/4/5 张）。
  3. 自动执行 XML 校验、Capstone 反汇编、PE CheckSum 重算、Windows `SEC_IMAGE_NO_EXECUTE` 映射检验及 17 组 Unicorn x86-32 仿真测试。

## 重建与校验

1. 独立重建配套 NPK（需 Python 3.11+、`Pillow`、`numpy`，零外部图片素材依赖；确定性输出 `12,530` 字节，SHA-256 `f064a9a25b58fd6c021875357bc7f56fb2eca39f48283b5883d9b91c0ee1deae`）：

```text
python build_account_stats_npk.py --output out/sprite_interface_privateaccountstats001.NPK --receipt out/npk_receipt.json
```

如需导出 A4R4G4B4 量化模拟预览图，可附加 `--preview-dir out/preview`。

2. 对包含账号统计 `.bp0` 节的基线客户端执行补丁与离线校验（需 `pefile`、`capstone`、`unicorn`）：

```text
python patch_dnf_account_stats.py --input baseline.exe --output out/DNF.accountstats.exe --receipt out/client_patch_report.json
```

将生成的 `sprite_interface_privateaccountstats001.NPK` 放入客户端 `ImagePacks2/` 目录并与输出的 `DNF.exe` 配对使用。
