package dnfbridge

import (
	"context"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfskill "longheng.io/server/internal/modules/dnf/skill"
)

// repairCurrentSwordGhostFreeGrants 仅补剑影现有记录中缺失的CHR免费授予。
// 不跳过觉醒阶段，不从技能价格猜自动学习，不退款或重置现有加点。
func (s *Service) repairCurrentSwordGhostFreeGrants(ctx context.Context, repos dnfrepo.Group, character dnfrepo.CharacterRecord, job byte, record dnfrepo.SkillRecord) (dnfrepo.SkillRecord, error) {
	growth := characterGrowType(character)
	if job != 0 || !growth.InDomain || growth.Branch != 5 || growth.Awakening > 2 {
		return record, nil
	}
	s.initialSkillsMu.Lock()
	enabled := s.skillCatalog.SwordGhostEnabled()
	s.initialSkillsMu.Unlock()
	if !enabled {
		return record, nil
	}
	profiles, catalog, err := s.currentProfessionResources(ctx)
	if err != nil {
		return dnfrepo.SkillRecord{}, err
	}
	if !profiles.SwordGhostEnabled() {
		return record, nil
	}
	grants, err := profiles.ResetGrants(catalog, job, byte(growth.Packed), character.Level)
	if err != nil {
		return dnfrepo.SkillRecord{}, err
	}
	levels := make(map[uint16]int, len(grants))
	for _, grant := range grants {
		levels[grant.SkillID] = grant.Level
	}
	owner, err := currentSceneSkillOwner(repos)
	if err != nil {
		return dnfrepo.SkillRecord{}, err
	}
	selected, changed, err := owner.EnsureFreeGrants(ctx, record, dnfskill.EnsureFreeGrantsCommand{
		CharacterID: character.CharacterID,
		Grants:      levels,
		UpdatedAt:   time.Now().UTC(),
	})
	if err != nil {
		return dnfrepo.SkillRecord{}, err
	}
	if changed {
		s.logPacketEvent("game-sword-ghost-chr-free-grants-repaired", "character_id", character.CharacterID, "grow_type", growth.Packed, "source", "runtime_pvf_chr_free_grants")
	}
	return selected, nil
}
