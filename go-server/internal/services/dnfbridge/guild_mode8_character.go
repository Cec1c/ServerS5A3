package dnfbridge

import (
	"context"
	"maps"

	r "longheng.io/server/internal/modules/dnf/repository"
)

// Inputs of the cache-only mode0 and mode3 encoders and their ownership check.
var guildMode8MirrorKeys = []string{
	"delete_flag", "grow_type", "exp", "pvp_grade", "pvp_rank_point",
	"expert_job_type", "expert_job_exp", "emotion_index", "skill_tree_index",
}

// wedding.Read validates the relationship as well as the visible ring fields.
var guildMode8ExtraKeys = []string{
	"skill_tree_expanded", currentReturneeSceneFlagKey, currentHonorExpertLevelStatKey, currentHonorExpertProgressExperienceStatKey,
	"wedding_v1_phase", "wedding_v1_partner", "wedding_v1_ring", "wedding_v1_kind", "wedding_v1_ceremony_at",
	"wedding_v1_married_at", "wedding_v1_cooldown_until", "wedding_v1_wedding_day", "wedding_v1_love_day",
	"wedding_v1_room_points", "wedding_v1_love_points", "wedding_v1_ceremony_channel", "wedding_v1_ceremony_area",
	"wedding_v1_ceremony_ready_at", "wedding_v1_relation_token",
}

type guildMode8CharacterSnapshot interface {
	WithinGuildMode8Read(context.Context, func(r.CharacterRepository, bool) error) error
}

func loadGuildMode8Character(ctx context.Context, store r.CharacterRepository, id, account string) (r.CharacterRecord, bool, error) {
	if snapshot, ok := store.(guildMode8CharacterSnapshot); ok {
		var c r.CharacterRecord
		var found bool
		err := snapshot.WithinGuildMode8Read(ctx, func(scoped r.CharacterRepository, narrow bool) error {
			var err error
			c, found, err = readGuildMode8Character(ctx, scoped, id, account, narrow)
			return err
		})
		return c, found, err
	}
	return readGuildMode8Character(ctx, store, id, account, false)
}

func readGuildMode8Character(ctx context.Context, store r.CharacterRepository, id, account string, narrow bool) (r.CharacterRecord, bool, error) {
	mirror, hasMirror := store.(r.CharacterMirrorStatsReader)
	extra, hasExtra := store.(r.CharacterExtraStatsReader)
	if !narrow || !hasMirror || !hasExtra {
		c, found, err := store.Load(ctx, id)
		if err != nil || !found || c.CharacterID != id || c.AccountID != account || c.Stats["delete_flag"] != 0 {
			return r.CharacterRecord{}, false, err
		}
		c.Roster.Entry.EquipSummary = nil
		c.Stats = maps.Clone(c.Stats)
		delete(c.Stats, "name_tag_item_id")
		delete(c.Stats, "name_tag_expire_time")
		return c, true, nil
	}
	base, found, err := mirror.LoadCharacterMirrorStats(ctx, id, guildMode8MirrorKeys...)
	if err != nil || !found || base.CharacterID != id || base.AccountID != account || base.Stats["delete_flag"] != 0 {
		return r.CharacterRecord{}, false, err
	}
	fields, found, err := extra.LoadCharacterExtraStats(ctx, id, guildMode8ExtraKeys...)
	if err != nil || !found || fields.CharacterID != id || fields.AccountID != account {
		return r.CharacterRecord{}, false, err
	}
	stats := make(map[string]int64, len(base.Stats)+len(fields.Stats))
	maps.Copy(stats, base.Stats)
	maps.Copy(stats, fields.Stats)
	return r.CharacterRecord{CharacterID: id, AccountID: account, Name: base.Name, Job: base.Job, Level: base.Level, Stats: stats}, true, nil
}
