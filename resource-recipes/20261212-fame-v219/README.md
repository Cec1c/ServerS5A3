# V219 名望客户端配方

在精确匹配的 V218 Pack A 或 Pack B 上重建名望侧栏、七段位职业纹章、八项双页明细、全服排行榜入口和内嵌浏览器中文输入。补丁代码以可读 x86 汇编指令保存，常量与三份 UTF-8 XUI 独立可审计；运行配方不需要参照客户端或网络连接。

需要 Windows、Python 3.10+，以及 `pefile==2023.2.7`、`capstone==5.0.7`、`keystone-engine==0.9.2`、`unicorn==2.1.4`。

```powershell
python -m pip install pefile==2023.2.7 capstone==5.0.7 keystone-engine==0.9.2 unicorn==2.1.4
python patch_dnf_fame.py V218-PackA-DNF.exe V219-PackA-DNF.exe --receipt patch-A.json
python verify_fame_v219.py V218-PackA-DNF.exe V219-PackA-DNF.exe --npk fame.NPK --evidence verify-A.json
```

Pack B 使用相同命令，替换输入、输出和回执文件名。输出文件已存在时，配方拒绝覆盖。输入只读。

| 输入 | 字节数 | SHA-256 |
| --- | ---: | --- |
| V218 Pack A DNF.exe | 113922048 | `1b457d1e7e77a844279529adf25158eb236caaaf924a08b560e3076e48f3b400` |
| V218 Pack B DNF.exe | 114200576 | `b04b5a4d6c0f4957787130da3eb842a24943c9f802d9e292ff57f5ed91329258` |
| fame.NPK | 209370 | `61cc809ab3f2fb335f12af38e8ce1f49374471ec35b728ed249cdffc451c3f88` |

打包时将对应 V219 DNF.exe 与该 NPK 放回各自累计包；NPK 路径为 `ImagePacks2/sprite_interface_private_features20261113.NPK`。保持对应 Script.pvf、DLL 和其他游戏资源原样，A/B 资源不可混用。

验证器检查精确输入、可复现输出、所有未授权区间逐字节不变、PE 校验和、Capstone 分支目标、Unicorn 协议/绘制/锁流转及 Windows `SEC_IMAGE_NO_EXECUTE` 映像映射。旧战力槽仍会由原逻辑读取，最终名望显示字段取 FAM1；无 FAM1 或有效标志未置位时清有效状态并绘制 `--`。

`.cftext` VirtualSize 为 `0x26bc0`，完整覆盖 IME 的三字节返回指令；RawSize 仍为 `0x27000`。`.cfdata` VirtualSize 为 `0x3700`，防抖时间戳位于加载器清零的 BSS。默认窗口标题位于 `0x07147684`，与职业纹章控件名 `J` 的常量区间分离。Tick 只调用 `0x071479b0` 的名望窗口包装器。

新增区和 XUI 没有固定服务器地址；排行榜地址由服务端 INVR 消息下发。验证器按固定位置和完整字节保留底座已有的公开库及官方链接。仿真和不执行代码的 PE 映射不覆盖实际游戏内 WebView、中文输入或服务端连接验收。
