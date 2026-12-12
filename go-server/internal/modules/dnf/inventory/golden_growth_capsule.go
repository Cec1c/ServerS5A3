package inventory

import (
	"context"
	"time"

	"longheng.io/server/internal/modules/dnf/profession"
	"longheng.io/server/internal/modules/dnf/progression"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skill"
)

const GoldenGrowthCapsuleItemID = 490702738

type GoldenGrowthCapsuleOptions struct {
	Branch       byte
	Profiles     *profession.Profiles
	Skills       *skill.Table
	SourceUsable func(repo.ItemStack) bool
}

// ApplyGoldenGrowthCapsule shares the atomic experience and inventory settlement
// with upgrade tickets. Its profession choice is scoped to the native capsule.
func ApplyGoldenGrowthCapsule(ctx context.Context, g repo.Group, tables *progression.Tables, req LevelUpTicketRequest, options GoldenGrowthCapsuleOptions, now time.Time) (LevelUpTicketResult, error) {
	d := req.Definition
	if d.ItemID != GoldenGrowthCapsuleItemID || d.TargetLevel == 0 || options.Branch > 15 || options.SourceUsable == nil ||
		(options.Branch != 0 && (options.Profiles == nil || options.Skills == nil)) {
		return LevelUpTicketResult{}, ErrLevelUpTicket
	}
	return applyLevelUpTicket(ctx, g, tables, nil, req, now, &options)
}

func (o GoldenGrowthCapsuleOptions) applyProfession(job byte, c *repo.CharacterRecord, record *repo.SkillRecord) (bool, error) {
	current := byte(c.Stats["grow_type"])
	branch, stage := profession.Decode(current)
	if o.Branch == 0 || o.Branch == branch {
		return false, nil
	}
	var transition profession.Transition
	var err error
	if branch == 0 && stage == 0 {
		transition, err = o.Profiles.PlanTransition(job, current, profession.Request{
			Kind: profession.KindClassChange, ChainType: 1, GrowNumber: o.Branch, JobChangeQuest: 1,
		})
	} else {
		transition, err = o.Profiles.PlanBranchChange(o.Skills, job, current, o.Branch, true)
	}
	if err != nil {
		return false, err
	}
	next, err := o.Profiles.ApplySkillTransition(o.Skills, job, c.Level, transition, *record, record.Points)
	if err != nil {
		return false, err
	}
	*record = next
	c.Stats["grow_type"] = int64(transition.NewGrowType)
	return true, nil
}
