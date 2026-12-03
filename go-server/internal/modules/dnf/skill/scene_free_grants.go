package skill

import (
	"context"
	"fmt"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// EnsureFreeGrantsCommand 只补足由当前职业CHR明确授予的免费等级。
// 它不是洗点或转职：高等级、点数、技能栏与冷却均保持。
type EnsureFreeGrantsCommand struct {
	CharacterID string
	Grants      map[uint16]int
	UpdatedAt   time.Time
}

// EnsureFreeGrants 使用同一技能仓储刚加载的快照判断是否需要补齐。
// 缺项时重新在事务内读取，避免覆盖并行加点。
func (o *SceneOwner) EnsureFreeGrants(ctx context.Context, snapshot dnfrepo.SkillRecord, command EnsureFreeGrantsCommand) (dnfrepo.SkillRecord, bool, error) {
	characterID := strings.TrimSpace(command.CharacterID)
	if characterID == "" {
		return dnfrepo.SkillRecord{}, false, ErrCharacterRequired
	}
	if o == nil || o.skills == nil {
		return dnfrepo.SkillRecord{}, false, ErrSceneOwnerUnavailable
	}
	for id, level := range command.Grants {
		if id == 0 || level < 1 || level > 255 {
			return dnfrepo.SkillRecord{}, false, fmt.Errorf("非法职业免费技能：id=%d level=%d", id, level)
		}
	}
	ctx = normalizedSceneContext(ctx)
	if err := ctx.Err(); err != nil {
		return dnfrepo.SkillRecord{}, false, err
	}
	if snapshot.CharacterID == characterID && len(snapshot.Skills) > 0 &&
		hasSceneFreeGrants(snapshot.Skills, command.Grants) &&
		(!snapshot.Trees.Expanded || hasSceneFreeGrants(snapshot.Trees.Other.Skills, command.Grants)) {
		return snapshot, false, nil
	}
	var selected dnfrepo.SkillRecord
	persisted := false
	err := o.skills.WithinCharacterSkill(ctx, characterID, func(skills dnfrepo.SkillRepository) error {
		current, found, err := skills.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !found || len(current.Skills) == 0 {
			return fmt.Errorf("%w: character=%s", ErrSkillRecordMissing, characterID)
		}
		current = dnfrepo.CloneSkill(current)
		changed := mergeSceneFreeGrants(&current.Skills, command.Grants)
		fields := []dnfrepo.SkillField{dnfrepo.SkillFieldSkills}
		if current.Trees.Expanded && mergeSceneFreeGrants(&current.Trees.Other.Skills, command.Grants) {
			changed = true
			fields = append(fields, dnfrepo.SkillFieldTrees)
		}
		if changed {
			current.UpdatedAt = normalizedSceneTime(command.UpdatedAt)
			if err := dnfrepo.SaveSkillFields(ctx, skills, current, fields...); err != nil {
				return err
			}
			persisted = true
		}
		selected = dnfrepo.CloneSkill(current)
		return nil
	})
	if err != nil {
		return dnfrepo.SkillRecord{}, false, err
	}
	return selected, persisted, nil
}

func hasSceneFreeGrants(states map[int64]dnfrepo.SkillState, grants map[uint16]int) bool {
	for id, level := range grants {
		if !satisfiesSceneFreeGrant(states[int64(id)], level) {
			return false
		}
	}
	return true
}

func satisfiesSceneFreeGrant(state dnfrepo.SkillState, level int) bool {
	return state.Enabled && state.Level >= level
}

func mergeSceneFreeGrants(states *map[int64]dnfrepo.SkillState, grants map[uint16]int) bool {
	if len(grants) == 0 {
		return false
	}
	if *states == nil {
		*states = make(map[int64]dnfrepo.SkillState, len(grants))
	}
	changed := false
	for id, level := range grants {
		state := (*states)[int64(id)]
		if satisfiesSceneFreeGrant(state, level) {
			continue
		}
		if state.Level < level {
			state.Level = level
		}
		state.Enabled = true
		(*states)[int64(id)] = state
		changed = true
	}
	return changed
}
