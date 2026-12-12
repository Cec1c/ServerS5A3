---
category: 功能修复
---

# 新版名望、全服排行与独立只读端口

## 变更

- 增加可配置的 8 项名望评分与 FAM1 快照，保留 V218 旧战力字段。默认不排除账号，无新增数据库表。
- 增加纯 FMRK/INVR 排行协议、独立短期签名、排行榜页面与只读 HTTP 端口；账号、管理和补丁接口保持隔离。
- 角色快照采用 2 秒缓存，角色/装备状态更新立即失效；环境变量 `DNFBRIDGE_PRIVATE_COMBAT_CACHE_TTL_MS=0` 可关闭缓存。
- Docker 配置增加可选 `webview_public_port` 和 `webview_public_base_url`，校验保留端口冲突；补登记 V218 Pack B Dec-05 客户端摘要并保留旧版本。
- V219 最终 Pack A/B 摘要、资源配方与发布表在客户端构建完成后填实；当前新增的 `V219_FAME_CLIENTS` 为空，不接受占位摘要。

## 验证

- Go 1.26.5 本机 Fame/仓储/bridge 全量回归：17177 个测试条目通过、2861 项依条件跳过；仅既有 `TestLauncherUDPListenerIOAndShutdown` 在 Windows 超长报文路径出现 WSAEMSGSIZE/超时，UDP 文件未修改，Linux CI 待验。
- 最终名望/模块注册/缓存/他人属性检查专项：12 项通过，需显式真实 PVF 的 1 项在常规测试中跳过；另分别使用 V218 Pack A/B 的真实 Script.pvf 执行该项，均通过。
- 本机命令构建、Linux amd64 全包交叉构建及相关包 go vet 通过；构建使用与 Dockerfile 相同的 `-buildvcs=false` 参数。
- Docker 配置生成器回归共 91 项，82 项通过、9 项因需要 POSIX root 环境跳过；端口隔离、冲突拒绝与 Dec-05 客户端自动配对通过。未启动 Docker。
- 公开内容、图片元数据及服务端/GM 边界检查通过。
- 本批尚未发布或部署，V219 客户端真机显示与中文输入法验收随客户端产物完成。
