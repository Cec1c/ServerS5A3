# 巴斯泰托试炼引导关结果页再次挑战置灰

固定输入为 2026-12-03 本地客户端 SHA256 `8df745005c3725546b8f5dcf4b1d693080ee95efd179929795a3669b29d0891e`（116,269,056 字节，已含 Luke 二阶段 `.lkrtry` 钩子），输出 SHA256 `dffdb6fc32748973826976360c87616c2a385b16e20fa05db42b92c0fb6e0958`。

共享结果面板（getter `0x32B49C0`）且当前地下城（`0x1FA2790`→`0x2525F90`，记录号 `+0x19C`）为 4979–4985 七个引导关时，retry 按钮只调用原生启用槽 `+0xC(0)`，与 refresh `0x359EE40` 在不可重试时的置灰方式相同，按钮保持可见。既有 Luke 鼠标/快捷键及默认入口钩子对非零判定拦截 index0 提交，选择其他地下城和返回城镇不变。服务端仍按任务进度拒绝重进，作为旧客户端的兜底。

改动只在 `.lkrtry` 节原有 0x203 字节之后的空白区追加 150 字节，并把 Luke 判定入口 `0x6EB1000` 与应用入口 `0x6EB1128` 改为跳转；Luke 二阶段仍隐藏并禁用 retry，其他地下城行为不变。PE 仅改该节 VirtualSize 与校验和，不新增节。

```text
python build_candidate.py --input DNF.exe --output build
python verify_candidate.py --input DNF.exe --candidate-dir build
```

验证器需 Unicorn，独立复建逐字节一致后执行 32 项原生片段检查：七关判定与只置灰、相邻/反复副本不变、任意面板状态、他面板/无地下城/空面板、index0 输入拦截、Luke 二阶段隐藏加禁用与一阶段不变、栈和被调用者保存寄存器。叶函数使用夹具，不替代 GUI 实机验收。
