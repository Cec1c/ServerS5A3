package dnfbridge

import (
	"bytes"
	"context"
	"testing"

	"longheng.io/server/internal/modules/dnf/guild"
	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/wedding"
)

// The two readers below expose only the requested keys, like the MySQL
// projections. A key sent to the wrong reader falls back to a full load.
type guildMode8ProjectionStore struct {
	r.CharacterRepository
	record              r.CharacterRecord
	full, mirror, extra int
}

func (s *guildMode8ProjectionStore) Load(_ context.Context, id string) (r.CharacterRecord, bool, error) {
	s.full++
	return r.CloneCharacter(s.record), s.record.CharacterID == id, nil
}

func guildMode8MirrorKey(key string) bool {
	switch key {
	case "delete_flag", "grow_type", "exp", "pvp_grade", "pvp_rank_point",
		"expert_job_type", "expert_job_exp", "emotion_index", "skill_tree_index":
		return true
	}
	return false
}

func (s *guildMode8ProjectionStore) readKeys(id string, mirror bool, keys []string) (r.CharacterMirrorStats, bool, error) {
	for _, key := range keys {
		if guildMode8MirrorKey(key) != mirror {
			s.full++
			break
		}
	}
	return r.SelectCharacterMirrorStats(s.record, keys...), id == s.record.CharacterID, nil
}

func (s *guildMode8ProjectionStore) LoadCharacterMirrorStats(_ context.Context, id string, keys ...string) (r.CharacterMirrorStats, bool, error) {
	s.mirror++
	return s.readKeys(id, true, keys)
}

func (s *guildMode8ProjectionStore) LoadCharacterExtraStats(_ context.Context, id string, keys ...string) (r.CharacterMirrorStats, bool, error) {
	s.extra++
	return s.readKeys(id, false, keys)
}

type guildMode8SnapshotStore struct {
	*guildMode8ProjectionStore
	snapshots int
}

func (s *guildMode8SnapshotStore) WithinGuildMode8Read(_ context.Context, apply func(r.CharacterRepository, bool) error) error {
	s.snapshots++
	return apply(s.guildMode8ProjectionStore, true)
}

// Reference the full-record construction at 242aadc2 independently of the
// candidate's field selection. All wire encoders are shared with production.
func guildMode8FullRecordReference(t *testing.T, c r.CharacterRecord, g *guild.Guild, key uint16, owner, route byte) []byte {
	t.Helper()
	c = r.CloneCharacter(c)
	c.Roster.Entry.EquipSummary = nil
	delete(c.Stats, "name_tag_item_id")
	delete(c.Stats, "name_tag_expire_time")
	mode0 := buildCurrentSceneObjectListBodyWithCreatureAndAdventureNameInContext(key, c, true, c.Name,
		currentEquippedCreatureSnapshot{}, "", owner, route, currentSceneGuildProjectionFromGuild(g))
	body, err := buildCurrentCrossSceneUserInfoBody(mode0, buildCurrentLightweightUserInfoMode3Body(route, owner, key, c))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestGuildMode8ColdProjectionMatchesFullRecordWithoutFullLoad(t *testing.T) {
	for _, scenario := range []string{"married", "invalid_wedding_receipt", "legacy_missing_stats", "deleted", "no_snapshot"} {
		t.Run(scenario, func(t *testing.T) {
			f, repos := guildMemberProfileFixture(t)
			s := f.service
			ctx := context.Background()
			actor := s.gameSessions[17]
			g := &guild.Guild{ID: 1, Name: "测试公会", Mark: 9}
			a := p2GuildMemberAccessForTest(t, s, f.target, actor, g.ID)
			c := r.CharacterRecord{CharacterID: "17", AccountID: a.actorAccount, Job: "14", Level: 90, Name: "公会角色"}
			c.Roster.Entry.EquipSummary = []r.CharacterRosterEquipSummary{{Slot: 12, ItemIDOrIcon: 10010001, RawEntry: []byte{1, 2, 3}}}
			c.Roster.Entry.Flags = []int64{19, 23}
			c.Roster.Entry.LinkedIDBlock = []int64{27}
			c.Stats = map[string]int64{
				"grow_type": 0x21, "exp": 123456, "pvp_grade": 17, "pvp_rank_point": 54321,
				"expert_job_type": 3, "expert_job_exp": 789, "emotion_index": 27,
				"skill_tree_expanded": 1, "skill_tree_index": 1, "wire_seria_returnee_active": 1,
				"honor_expert_level": 13, "honor_expert_progress_experience": 987654,
				"wedding_v1_phase": int64(wedding.Married), "wedding_v1_partner": 29, "wedding_v1_ring": 3,
				"wedding_v1_room_points": 78901, "wedding_v1_relation_token": 25,
				"name_tag_item_id": 34567, "name_tag_expire_time": 123456789,
			}
			switch scenario {
			case "invalid_wedding_receipt":
				c.Stats["wedding_v1_relation_token"] = -1
			case "legacy_missing_stats":
				c.Stats = nil
			case "deleted":
				c.Stats["delete_flag"] = 1
			}
			store := &guildMode8ProjectionStore{CharacterRepository: repos.Character, record: c}
			snapshot := &guildMode8SnapshotStore{guildMode8ProjectionStore: store}
			if scenario == "no_snapshot" {
				repos.Character = store
			} else {
				repos.Character = snapshot
			}
			s.repositoryProvider = func() (r.Group, bool) { return repos, true }
			owner, route := a.request.channel, a.request.directory
			body, _, _, _, ok, err := s.loadOrBuildGuildCacheOnlyMode8(ctx, a, owner, g)
			if err != nil || ok != (scenario != "deleted") {
				t.Fatalf("cold build ok=%v err=%v", ok, err)
			}
			if ok {
				want := guildMode8FullRecordReference(t, c, g, currentSceneActorObjectKey(a.actor.character), owner, route)
				if !bytes.Equal(body, want) {
					t.Fatalf("mode8 differs from full-record reference: got %x, want %x", body, want)
				}
			} else if len(body) != 0 {
				t.Fatalf("deleted actor emitted %d bytes", len(body))
			}
			if scenario == "no_snapshot" {
				if store.full != 1 || store.mirror != 0 || store.extra != 0 {
					t.Fatalf("without snapshot: full=%d mirror=%d extra=%d, want 1/0/0", store.full, store.mirror, store.extra)
				}
				return
			}
			wantExtra := 1
			if scenario == "deleted" {
				wantExtra = 0
			}
			if snapshot.snapshots != 1 || store.full != 0 || store.mirror != 1 || store.extra != wantExtra {
				t.Fatalf("snapshots=%d full=%d mirror=%d extra=%d, want 1/0/1/%d", snapshot.snapshots, store.full, store.mirror, store.extra, wantExtra)
			}
		})
	}
}
