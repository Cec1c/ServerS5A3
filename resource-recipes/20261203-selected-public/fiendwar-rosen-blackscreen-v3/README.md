# 超时空之战罗什黑屏恢复补丁 v3（纯净 14 挂点版）

本目录公开 N05 超时空罗什非切屏黑屏问题的客户端 D3D9 恢复 v3 构建器与离线校验器，仅包含 14 处纯净 D3D9 / 渲染管线恢复挂点。

## 与已公开 `build_blackscreen.py` 的叠加关系

本补丁叠加在既有的 D3D9 黑屏恢复基础层之上（对照已公开的 `resource-recipes/20261127-selected-public/client/party-render/build_blackscreen.py`）：

- **前序基础层（v1 / v2）**：在 `.a4rx`（`0x06EAF980..0x06EAFFFF`）与 `.a4rw`（`0x06EB0200..0x06EB027F`）中提供设备丢失统一恢复入口 `V1_PRESENT_SELFHEAL`（`0x06EAFAB0`）、自愈核心 `V1_PRESENT_SELFHEAL_BODY`（`0x06EAFAF7`）、恢复标记 `V1_DATA_NEED_RECOVERY`（`0x06EB0228`）及 `ScreenEffect`/`Upscale` 渲染成功状态位（`0x06EB0240..0x06EB0258`）。
- **本批 v3 增量（14 处挂点）**：写入 `.vrreset` 剩余 RX 空间（`0x06EC9100..0x06EC9FFF`）与 `.a4rw` 剩余 RW 空间（`0x06EB0280..0x06EB02FF`），在 v1/v2 基础上补齐五类深层渲染故障恢复：
  1. `SpriteBatch::Flush`（`0x0387D180`）：`m_pIB->Lock()` 失败时安全释放队列纹理、清空 12 个桶与计数器，避免永久黑屏及 `0x6590be0[8000]` 越界崩溃，并置位 `V1_DATA_NEED_RECOVERY`。
  2. `SpriteBatch::Draw`（`0x0387EE05` / `0x0387EFA8`）：捕获 `m_pVB->Lock()` 静默失败与队列容量上限 `0x1F40` 保护并触发恢复。
  3. `CND3D::Present`（`0x03815ADF`）：对非 `D3DERR_DEVICELOST` 的负 `HRESULT` 走限速自愈，而非死锁黑屏。
  4. `present_sh_v3`（`0x03815B78`）：将 RenderTarget 健康探针从 `RT[0..1]` 扩展到 `RT[2]`（UI 层）与 `RT[3]`（顶层）。
  5. `ScreenEffectShader::Render`（`0x0384A08C` / `0x0384A12E` / `0x0384A19B` / `0x03849049`）与 `UpscaleShader::Render`（`0x038E7BAC` / `0x038E7C5F` / `0x038E7CE2` / `0x038E7D74`）与 `Matrix_038477b0`（`0x03847BB9`）：补全 VB/IB/VertexDecl 空指针校验，校验 `SetRenderTarget` 与 `SetTexture` 的 `HRESULT` 后再置位渲染成功，并修正 1x `RT[1]` 回退时的缩放比例。

## 构建与校验

需安装 Python 依赖 `pefile`、`capstone`、`unicorn`：

```text
python build_candidate_v3.py --input baseline-v2.exe --output out/DNF.fiendwar_v3.exe --receipt out/build_receipt_v3.json
python verify_candidate_v3.py --baseline baseline-v2.exe --candidate out/DNF.fiendwar_v3.exe --build-receipt out/build_receipt_v3.json --report out/verify_receipt_v3.json
```

`verify_candidate_v3.py` 会执行全文件差异范围审计、PE 校验和验证、14 处挂点及全部 helper 的 Capstone 反汇编验证，以及 9 组 Unicorn x86-32 仿真测试（T1–T9）。
