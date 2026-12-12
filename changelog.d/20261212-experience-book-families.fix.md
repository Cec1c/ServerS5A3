---
category: 功能修复
---

# 经验书三条发放链路：人物、决斗与公会

## 变更

人物经验书（`stackable/book_exp1..6.stk`）此前落到 `ENUM_CMDPACKET_INCREASE_STATUS` 的 `not_a_skill_book` 拒绝分支，客户端提示“未知错误”。新增 `experienceitem.ParseExperienceBook`，按运行期 PVF 的 `[use wav] EXPERIENCE_UP_ITEM` 与“增加N点经验值”文案识别固定经验值，与经验胶囊共用 `@increase status` 结算路径。

决斗经验书（`[use wav] ABILITY_UP_ITEM` + “增加N点决斗经验值”）与公会经验书（`增加N点公会经验值`）此前完全不被识别。新增 `experienceitem.ParsePVPBook` 与 `guild.Owner.UseExperienceBook`：决斗书在角色结算事务内同时扣物品并写 `pvp_experience`/`pvp_grade`/`pvp_max_grade`，按 PVF 段位表重算段位；公会书在公会事务内同时扣物品并写公会 `experience`/`level`。

运行期 PVF 不含公会等级表，等级阶梯由服务端内置 `1000 × (level-1)²`（17 级封顶），可用 `DNFBRIDGE_GUILD_LEVEL_LADDER` 覆盖。三类书均只在识别失败时回落到原有 `not_a_skill_book` 拒绝路径，SP/TP 技能书行为不变。

## 验证

单测覆盖三类书解析、公会等级阶梯与覆盖值；`go vet` 通过；`GOOS=linux GOARCH=amd64 go build ./...` 通过。真实 V218 `Script.pvf` 上 `book_exp1..6`、`book_expguild1..3`（500/1000/2000）与 `10093724`（50000 决斗经验）均按预期识别，事件类 `[action type] [increase guild exp fund]` 公会经验书保持不识别。实机验证人物经验书、决斗经验书与公会经验书均使用成功，`game-*-experience-book-committed` 事件带出前后数值。
