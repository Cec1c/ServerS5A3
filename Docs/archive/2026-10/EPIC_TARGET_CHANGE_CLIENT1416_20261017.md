# 史诗制作目标切换应答1416配套客户端

> 历史验证记录：本页所述旧探针已退役，命令保留用于追溯；实现见 [verify_client_epic_target_change_1416.py](https://github.com/Cec1c/ServerS5A3/blob/b2e223d344c35099aa6ebfd78b8633b8bf089bb4/scripts/verify_client_epic_target_change_1416.py)。

当前v113 EXE（b5b4642f…bad9）消息过滤函数6e83610、bitmap6e92300未放行1416。当前COMMAND注册链B21915 push B210D0、B2191A push588、B21926 call251E1C0；helper内2524210为COMMAND单例，进入25242A0存表。1354是另一个NOTI状态包，不混用同号不同分类。

2026-10-16T17:17:09.782776421Z（香港次日01:17:09），角色47实际change-applied，wire_opcode1416，目标101030760；该角色先前1354目标101040510、charge1000，17:18:42重新进入后1354目标已经101030760。只读日志证明服务端已保存切换。01:18:21的target0属于角色1，不是角色47被清零；该精确01:18窗口没有1415..1419请求，不能把此次修复扩大为首次选目标全路径已证。

COMMAND1416成功体为状态1加u32 target，B210D0根据dispatcher传入status分支，实际37E83C0读取一个u32、B21189写5656E8C，随后对存在的制作窗取当前pane，调用116A4B0，进一步调用1168870和1161310刷新。失败状态不读取target、不覆盖当前target或charge；当前native error18为默认无提示分支，3/4/22/123走错误通知，保留现有行为，不增加服务端错误码映射。

配套v114以v113为基线，仅偏移111748017（0x6a923b1）字节06→07，新增1416接收位。EXE大小111779840，SHA256 b76f38da5bf75c479cb05bacd28a02574900b82f01270abbc6e433e1c2355b68。其余消息位、塔557、跨图254、PVF与launcher保持。

离线脚本scripts/verify_client_epic_target_change_1416.py要求Python与unicorn，显式提供before(v113)、exe(v114)、receipt路径。哈希固定、逐字节差异固定；实际x86过滤函数对65536编号旧新比较只新增1416。连接过滤结果与实际B210D0处理器、真正u32 reader、单例赋值和116A4B0 wrapper，3个target×有/无制作窗×旧/新过滤共12成功路径，加5错误码×有/无制作窗10失败路径。旧过滤保持原目标且不读body；新过滤读4字节，保留charge1000，有窗时两个最终刷新入口看到已提交新target；错误保持目标与charge不变。

此验证已桩掉GUI查找/关闭、RTTI、最终刷新渲染、错误消息和cookie校验依赖；测试框架手工连接gate与receiver，未执行完整dispatcher。不能称原生界面验收、首次选目标修复或全史诗制作完成。当前验收服ce3efb1已包含official-24.9的1415..1419/1354 profile，master80642a1源码仍为legacy编号；本MR只交付客户端接收补丁证据与复验脚本，不重写或重复合并既有服务端兼容代码，不需重启服务器。

客户端不入服务端源码库，通过独立generic包和preview签名feed发布；最终地址、线上下载验签与健康回执追加MR说明。用户恢复后先更新至v114，验证已有目标时按合法材料切换目标后即时显示；首次选择无反应继续保留开放直到复验，不扣额外资产、不手改玩家数据。MR待用户验收后自行合并。
