---
category: 功能修复
---

# 识别 V218 包 B 热修 EXE，恢复 Buff 换装与黑钻相关开关

## 变更

- `deploy/docker/manage.py` 的 `RAID_SHOP_CLIENTS` 增加 V218 包 B 热修版 EXE 摘要 `b04b5a4d…91329258`（2026-12-05 进图闪退热修补丁随包发布）。此前只登记了初版 `670f9d23…`，用热修包的部署会被当作未知身份，`--apply-recommended` 把 `DNFBRIDGE_TAG_BUFF_GROUP_SYNC` 与 `DNFBRIDGE_BLACK_DIAMOND_SECRET_SHOP` 解析成 `off`，帝国竞技场 Buff 换装投影随之关闭。
- 归纳：`DNFBRIDGE_TAG_BUFF_GROUP_SYNC` 只在 `official-24.9`、双组同步开启且该键为 `on` 时生效，是帝国竞技场 Buff 换装投影的门闩，关闭后登记与重放都不再投影。

## 验证

- `python3 -m unittest discover -s deploy/docker -p "test_*.py" -v`
- 线上实测：热修 EXE 部署 `prepare --apply-recommended` 后 `server.env` 的 `DNFBRIDGE_TAG_BUFF_GROUP_SYNC=on`、`DNFBRIDGE_BLACK_DIAMOND_SECRET_SHOP=on`，进程日志 `buff_swap_registration_enabled=true`；频道目录 `serverId=1`、93 条、0 条端口不符。
- 游戏内换装登记/切装重放与帝国竞技场空组入场待玩家实机验收。
