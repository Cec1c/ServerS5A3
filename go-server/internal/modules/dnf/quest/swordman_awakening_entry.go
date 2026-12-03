package quest

import dnfrepo "longheng.io/server/internal/modules/dnf/repository"

const swordmanLegacyFirstAwakeningStart = 5153
const swordmanLegacyFirstAwakeningEnd = 5156

// SwordGhostEnabled reports the optional branch declared by this catalog's PVF.
func (c *Catalog) SwordGhostEnabled() bool {
	return c != nil && c.swordGhostEnabled
}

// IsSwordmanLegacyFirstAwakeningQuest 标记剑影旧版一觉的四个任务。
func IsSwordmanLegacyFirstAwakeningQuest(id int64) bool {
	return id >= swordmanLegacyFirstAwakeningStart && id <= swordmanLegacyFirstAwakeningEnd
}

// swordmanAwakeningEntryAcceptable 只为剑影首次一觉选择入口。有进行中
// 的旧任务时保留原接续，普通放弃后可切换新版，不删除已完成的旧步骤。
// 旧角色的3367普通剧情记录由配套7102 QST解除碰撞，真实完成记录不改。
func (c *Catalog) swordmanAwakeningEntryAcceptable(definition Definition, character CharacterEligibility,
	record dnfrepo.QuestRecord, completed, active map[int64]struct{}) bool {
	if !c.SwordGhostEnabled() || character.Job != 0 || character.GrowType != 5 ||
		(definition.ID != 7102 && !IsSwordmanLegacyFirstAwakeningQuest(definition.ID)) {
		return true
	}
	if _, held := active[definition.ID]; held {
		return true
	}
	renewal, valid := c.swordmanFirstAwakeningReplacement()
	if !valid {
		return true
	}
	if definition.ID == 7102 {
		// 旧终点已完成代表已经结算过一觉。前三步完成只证明做过旧剧情。
		if _, settled := completed[swordmanLegacyFirstAwakeningEnd]; settled {
			return false
		}
		for id := int64(swordmanLegacyFirstAwakeningStart); id <= swordmanLegacyFirstAwakeningEnd; id++ {
			if _, held := active[id]; held {
				return false
			}
		}
		return true
	}
	if _, held := active[7102]; held {
		return false
	}
	// 只从旧链查询一次新版。新版分支在上面返回，不再查询旧链，不会递归。
	// 复用全部等级、前置、碰撞和角色条件；新版不可用时保留旧入口。
	return !c.definitionAcceptable(renewal, character, record, completed, active, false)
}

func (c *Catalog) swordmanFirstAwakeningReplacement() (Definition, bool) {
	d, found := c.Find(7102)
	if !found || normalizeQuestTag(d.Grade) != "epic" || d.JobChangeQuest != 2 ||
		normalizeQuestTag(d.Job) != "swordman" || !d.HasGrowType || d.GrowType != 5 ||
		d.LevelMin != 50 || d.LevelMax != 99 || normalizeQuestTag(d.Type) != "clear map" ||
		len(d.IntData) != 1 || d.IntData[0] != 53546 ||
		normalizeQuestTag(d.RewardType) != "awakening type" ||
		len(d.RewardIntData) != 1 || d.RewardIntData[0] != 1 ||
		len(d.PreRequiredGroups) != 1 || len(d.PreRequiredGroups[0]) != 1 || d.PreRequiredGroups[0][0] != 3356 ||
		declaresQuestCollision(d, 3367) {
		return Definition{}, false
	}
	return d, true
}
