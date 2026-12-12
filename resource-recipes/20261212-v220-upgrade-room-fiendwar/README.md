# V220 公开客户端补丁配方（凯莉强化直播 74B RX 放行 + 超时空 UDP 78B 防闪退）

本目录提供 **V219 → V220** 公开双版本客户端（Pack A 无剑影 / Pack B 含剑影）的完全开源、可逐字节复现的 x86 补丁构建与验证脚本。

## 补丁内容（零新增 PE 节、零文件体积增长）

所有新增机器码均写入 `.rack` 可执行节末端已有的全零空洞（`0x07112840..0x071128F8`，位于节 `VirtualSize` 与 `SizeOfRawData` 范围内）：

1. **凯莉强化直播间 74B RX 放行适配器（E06）**：
   - Hook `0x02523A13`（5B）：`call 0x072F0B00` → `call 0x07112840`。
   - 适配器 `0x07112840`（74B）：放行强化直播相关 `C0`（`511, 512, 515, 516, 518..526`，掩码 `0xFFB3`）与 `C1`（`576..580, 588..591`，掩码 `0xF01F`）；其余操作码无损 `jmp 0x072F0B00` 链入 V219 名望 RX 适配器（`C1 / 0x05D8`）及原 RX Gate（`0x071119AC`）。
2. **超时空联机 UDP 稳定性防护（G01，合计 64B 桩代码 + 20B 跳板）**：
   - `0x0329F4E1` → `0x071128A0`（20B）与 `0x0329F5BA` → `0x071128C0`（20B）：对副本 UDP 装备同步路径的 `FindActor` 返回值增加 `test eax, eax; je 0x0329F603` 空指针防护，消除远端角色尚未就绪时的 `0xC0000005` 崩溃。
   - `0x038FAD69` → `0x071128E0`（24B）：在 `SetPeerMTU` 中对 `ecx` 增加下限钳位 `>= 1472`（`0x5C0`），作为客户端侧兜底防止分片循环卡死。
3. **PE `CheckSum`（4B）**：按标准 PE 算法重算更新。

## 复现与校验命令

依赖 Python 3.10+、`pefile`、`capstone`、`unicorn`：

```sh
# 1. 从对应 V219 Pack A 或 Pack B 的 DNF.exe 生成 V220 DNF.exe
python3 resource-recipes/20261212-v220-upgrade-room-fiendwar/patch_dnf_v220.py \
  --input /path/to/V219/DNF.exe \
  --output /path/to/V220/DNF.exe

# 2. 独立复现校验（字节一致、0 未授权改动、Capstone 反汇编、41 项 Unicorn x86 仿真、Windows SEC_IMAGE_NO_EXECUTE 映射）
python3 resource-recipes/20261212-v220-upgrade-room-fiendwar/verify_v220.py \
  --input /path/to/V219/DNF.exe \
  --candidate /path/to/V220/DNF.exe
```
