---
category: 功能修复
---

# 账号级键位同步：保存一次，同账号角色跟随

## 变更

- 新增环境开关 `DNFBRIDGE_HOTKEY_ACCOUNT_SYNC`（`off`/`on`，默认 `off`，可在 `instance.json` 的 `runtime_compatibility` 中配置）。开启后，玩家在选项窗口内保存键位（`op198`）时，服务端把同一份布局重放到该账号的其他角色，并记为账号母版；新建角色成功时直接继承母版，不再从 PVF 默认布局开始。
- 只在该次保存是本角色显式操作（`gameOptionSaveWindowOpen`）时广播，避免进城初始化模板互相覆盖；源角色与内容相同的角色不重复写入。
- 新增私有管理 API v1 动作 `account_hotkey_mode`：`{"version":1,"action":"account_hotkey_mode","accountId":"dnf:10006"}` 查询，带 `"hotkeyMode":"all"|"single"` 写入。`single` 表示只保存当前角色、不广播也不更新母版，用于个别玩家的自定义需求。
- 广播失败只写日志，不影响原角色保存；没有账号或仓储不可用时静默跳过。

## 验证

- `go test ./internal/services/dnfbridge -run TestHotkeyAccountSync|TestHotkeyAdminAccountHotkeyMode|TestHotkeyNewCharacter`
- 线上（V218 包 B，Linux Docker）实测：改一次键位后同账号其他角色跟随、新建角色继承母版、`account_hotkey_mode` 查询/写入往返正常。
