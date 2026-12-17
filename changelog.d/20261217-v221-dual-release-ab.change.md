---
category: 功能修复
---

# 发布 V221 公开双版本客户端累计导入包（剑影分 A/B 版本）并更新配对白名单与部署文档

## 变更

- 在 `deploy/docker/manage.py` 登记 **V221 Pack A（无剑影纯净版，`ce8680879abc...`）** 与 **V221 Pack B（含剑影完整版，`df23a3f19731...`）** 的 `DNF.exe` / `Script.pvf` 配对白名单与跨包混搭拦截，并在 `deploy/docker/test_manage.py` 补充单元测试。
- 新增 `Docs/PUBLIC_DUAL_CLIENT_RELEASE_20261217_V221.md` 完整记录 V221 A/B 累计包内容（安徒恩/卢克战况表与团长 Buff 收包放行、契魔者平 A 攻击盒重挂、女圣职者一觉 `57998.act` PVF 修复）、选包指南与 SHA-256 摘要表，并同步更新 `README.md` 顶部入口与快速开始指引。

## 验证

- `deploy/docker/test_manage.py` 全部单元测试通过（含 V221 Pack A/B 跨包混搭拦截）；
- `scripts/check_channel_table.py`（120 频道）与 `scripts/ci/changelog_fragments.py check --base origin/master` 通过；
- GitHub Release `client-v221-public-dual-release-20261217` 三个资产上传与大小核对通过，GitHub Actions `Verify` 全绿。
