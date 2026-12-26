package repository

// 结算事务仅允许访问当前角色的技能和角色选项，禁止跨角色或任意设置写入。
func CharacterSkillSettingsScope(characterID, scope string) bool {
	if characterID == "" {
		return false
	}
	prefix := "character:" + characterID + ":"
	switch scope {
	case prefix + "dark_knight_combo", prefix + "pvp_dojo_skills_v1",
		prefix + "skill_commands", prefix + "pvp_skill_commands_v1",
		prefix + "character_option", prefix + "pvp_skill_option_v1":
		return true
	}
	return false
}
