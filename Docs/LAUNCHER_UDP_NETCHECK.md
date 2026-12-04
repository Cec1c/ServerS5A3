# 登录器 UDP 体检接口

`POST /api/diagnostics/netcheck` 与游戏 UDP 中继独立，默认关闭。
配置 `DNFBRIDGE_DIAG_UDP_ECHO_PORT=0` 时返回
`{"version":1,"enabled":false,"disabled_reason":"server_disabled"}`。

启用时选择 `1024..65535` 的独立端口，例如默认 64 个中继端口之外的
`30064`。扩大中继范围后需要重新选择，不能重叠频道、bootstrap、管理、
账号 API、数据库或原生中继探针端口。直接启动时监听地址沿用
`DNFBRIDGE_GAME_LISTEN_HOST`，未指定时为 IPv4 全接口。

Docker 实例配置使用 `"diag_udp_echo_port": 30064`。生成器仅在非零时
增加 UDP 映射；缺省或零值保留原端口清单。独立 GM 若共享主机，可通过
`gm_port` 声明其保留端口，此项不会安装或启动 GM。生成器检查失败不会写入
运行配置。宿主机防火墙及云安全组还须放行所选 **UDP** 端口；TCP 放行不等价。
网关需另行批准并透传该 POST 路由；本改动不修改网关。

请求为 `application/json`，最大 4096 字节；支持 `{}`、两个空字符串或
同时提供 `read_token` 与 `correlation_id`，拒绝未知字段、半残凭据和尾随 JSON。
未命中有效且活跃的游戏连接时仍可体检，作用域为 `http_egress_only`、世代 0。
游戏作用域使用真实 TCP 远端 IPv4 及连接世代；连接替换、断开或失效后，旧
Grant 不再回复，客户端应重新签发。HTTP IP 沿用账号 API 的受信代理规则。

启用响应含版本 1、`enabled`、16 位十六进制 `grant_id`、32 位十六进制
`mac_key`、`probe_port`、UTC 到期时间、`comparison_scope` 与
`connection_generation`。不返回目标地址；客户端仅向已批准的游戏主机发送。
Grant 最多 512 项，30 秒过期，每个序号 0/1/2 仅使用一次。Grant 和密钥仅在
内存与本次 API 响应中使用，不写日志、上下文或导出包。表满或限流返回
503/429 及 `busy`/`rate_limited`。

PMU1 请求、回复均为 32 字节。请求以 `PMU1`、版本、序号、两个零标志字节
开头，随后为原始 8 字节 Grant ID、8 字节 nonce、
`HMAC-SHA256(key, "PMU1-REQ" || request[0:24])[:8]`。
回复前 8 字节为 magic、版本、序号、结果标志及零保留字节，随后回显 nonce，
末尾为 `HMAC-SHA256(key, "PMU1-RSP" || grant_id || reply[0:16])[:16]`。
结果标志 bit0/1 为 HTTP 比对/命中，bit2/3 为游戏 TCP 比对/命中，bit4 为
远端中继模式；高三位为零。客户端必须验证来源、nonce、序号及 MAC 后使用结果。

每源令牌桶 burst 12、每秒补充 6，全局每秒 200；同 NAT 四客户端每隔
500 ms 各发一包可完成三包体检。HTTP 签发独立限流，来源状态均有硬上限。
非法、超长、过期、伪造、重放及限流 UDP 报文静默丢弃，不产生放大回复。
远端中继标志只说明运行模式；本探针验证的是至游戏服务的链路。

上下文 `context-v2` 的八个 `party_udp_*` 字段只读取本地内存，完整字段数为
26（原 18 项加 8 项）。中继计数聚合同角色世代的当前有向腿；没有可用腿时
标记 unavailable。多个有向监听端口不能表示为单一 advertised port，返回
`multiple_directed_ports`。远端后端不提供流量计数时返回
`remote_stats_unavailable`，不会发起远端查询。
