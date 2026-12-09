# 账号级键位同步

厂商协议把键盘快捷键按**角色**保存：客户端改键位后发 `op198 SAVE_GAME_OPTION_2`（`u32` 长度前缀的文本布局），服务端写入 `character:<角色ID>:hotkey_config`；账号级只保留布局开头的 `AccountScopedHotkeySlotCount = 1` 个槽位（2 字节）。因此原版行为是「改一次只对当前角色生效」，新建角色一律从 PVF 默认布局开始。

本功能提供一个可选开关，在服务端侧实现「改一次，同账号所有角色跟随」，并让新建角色继承最近一次布局。

## 开关

- 环境变量 `DNFBRIDGE_HOTKEY_ACCOUNT_SYNC`：`on`/`1`/`true`/`yes` 开启，其余（含缺省）关闭。
- Docker 部署写在 `runtime/docker/instance.json` 的 `runtime_compatibility` 中，再执行 `deploy/docker/manage.sh prepare` 重新生成配置：

```json
"runtime_compatibility": {
  "DNFBRIDGE_HOTKEY_ACCOUNT_SYNC": "on"
}
```

- 直接运行时（`DNF90Server` 裸进程）直接设置同名环境变量即可。

## 行为

1. **显式保存才广播**：只有 `gameOptionSaveWindowOpen` 认为这是玩家在选项窗口内的显式保存时才重放，进城初始化下发的模板不会互相覆盖。
2. **重放范围**：同一账号的其他角色（`Character.ListByAccount`，上限 64）；源角色与内容一致的角色跳过。
3. **母版**：每次广播同时把布局写入账号设置 `account:<账号>:game_option` 的 `hotkey_master_hex`。
4. **新建角色继承**：角色创建成功后把母版写入新角色的 `character:<角色ID>:hotkey_config`，客户端首次推送选项时不会覆盖它。
5. **失败只记日志**：广播失败不影响原角色的保存，也不向客户端回报错误。

写入的字段与客户端原生保存一致：`hotkey_config_hex`、`hotkey_config_len`、`source`（`current_exe_op198_account_sync` / `new_character_inherit_account_master`）。

## 每账号开关（管理 API）

个别玩家想保留「每个角色一套键位」时，用私有管理 API v1 为该账号设置 `single`：

```text
POST /api/game/admin
Authorization: Bearer <admin token>

查询：{"version":1,"action":"account_hotkey_mode","accountId":"dnf:10006"}
写入：{"version":1,"action":"account_hotkey_mode","accountId":"dnf:10006","hotkeyMode":"single"}
恢复：{"version":1,"action":"account_hotkey_mode","accountId":"dnf:10006","hotkeyMode":"all"}
```

响应在 `hotkeyMode` 字段返回生效值，缺省为 `all`。`single` 下不广播、也不更新母版；`hotkeyMode` 支持 `character`/`per-character` 等别名，统一归一为 `single`。

## 验证

- `go test ./internal/services/dnfbridge -run "TestHotkey"`：覆盖开关解析、模式归一、同账号重放、相同布局跳过、`single` 模式不广播、管理动作往返、新角色继承与关闭时不写入。
- 游戏内：改一次键位并保存 → 切到同账号其他角色确认键位一致 → 新建角色确认继承；把账号设为 `single` 后重复上述步骤，应只影响当前角色。

## 注意

- 开关只影响服务端保存策略，不改变客户端协议；关闭后行为与上游一致。
- 客户端的账号级 2 字节槽位仍按原逻辑保存，未改动。
- 广播在保存请求的同一处理流程内完成，角色数量较多时写入条数随角色数增长；上限 64 用于约束最坏情况。
