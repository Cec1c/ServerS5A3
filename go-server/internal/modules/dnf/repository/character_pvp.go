package repository

const PVPPrivateCharacterKey = "pvp_private_character"

// IsPVPPrivateCharacter 供决斗场和任务资格共用同一角色标记。
func IsPVPPrivateCharacter(c CharacterRecord) bool {
	return c.Stats[PVPPrivateCharacterKey] == 1
}
