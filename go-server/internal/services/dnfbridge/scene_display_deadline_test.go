package dnfbridge

import (
	"bytes"
	"context"
	"errors"
	r "longheng.io/server/internal/modules/dnf/repository"
	"net"
	"testing"
)

type sceneDeadlineSkill struct {
	r.SkillRepository
	calls, failures int
	err             error
}

// Initialization probes presence independently; inject failure into the full
// skill read used by op37, not the preceding optional initialization probe.
func (s *sceneDeadlineSkill) Exists(ctx context.Context, id string) (bool, error) {
	_, found, err := s.SkillRepository.Load(ctx, id)
	return found, err
}

func (s *sceneDeadlineSkill) Load(ctx context.Context, id string) (r.SkillRecord, bool, error) {
	s.calls++
	if s.calls <= s.failures {
		return r.SkillRecord{}, false, s.err
	}
	return s.SkillRepository.Load(ctx, id)
}

type sceneDeadlineEquipment struct {
	r.EquipmentRepository
	field string
	calls int
	err   error
}

func (s *sceneDeadlineEquipment) LoadEquipmentEntrySubset(ctx context.Context, id string, keys []string, slots []int) (r.EquipmentEntrySubset, bool, error) {
	if s.field == "name_tag" && len(keys) == 1 && keys[0] == "30" || s.field == "creature" && len(slots) == 1 && slots[0] == 26 {
		s.calls++
		return r.EquipmentEntrySubset{}, false, s.err
	}
	return r.LoadEquipmentEntrySubset(ctx, s.EquipmentRepository, id, keys, slots)
}
func TestSceneObjectProjectionAuxiliaryDeadlineStillSendsCompleteMode0(t *testing.T) {
	for _, field := range []string{"name_tag", "skill_page", "creature", "guild"} {
		t.Run(field, func(t *testing.T) {
			s, p, repos := newTownMoveTest(t)
			p.selectedCharacterID = 29
			id, name, char, found := s.selectedCharacterForEnter(context.Background(), p)
			if !found {
				t.Fatal("character missing")
			}
			eq := &sceneDeadlineEquipment{EquipmentRepository: repos.Equipment, field: field, err: context.DeadlineExceeded}
			skill := &sceneDeadlineSkill{SkillRepository: repos.Skill, failures: 10, err: context.DeadlineExceeded}
			switch field {
			case "name_tag", "creature":
				repos.Equipment = eq
			case "skill_page":
				repos.Skill = skill
			case "guild":
				repos.Settings = &packetErrorSettings{SettingsRepository: repos.Settings, err: context.DeadlineExceeded}
			}
			s.repositoryProvider = func() (r.Group, bool) { return repos, true }
			body, err := s.buildCurrentSceneObjectListBodyForSessionInContextStrict(context.Background(), p, id, name, char, true, currentSceneObjectContext)
			if err != nil {
				t.Fatal(err)
			}
			fallback := s.buildCurrentSceneObjectListBodyForSessionInContext(context.Background(), p, id, name, char, true, currentSceneObjectContext)
			if !bytes.Equal(body, fallback) {
				t.Fatal("degraded mode0 differs from established display defaults")
			}
			if _, _, ok := currentSceneObjectTailSummaryForLog(body); !ok {
				t.Fatal("incomplete mode0 tail")
			}
			if err = s.sendGameUpperRawClass(p, 2, body, 0); err != nil {
				t.Fatal(err)
			}
			frames := splitAllCurrentGameServerUpperPackets(t, p.conn.(*bufferConn).write.Bytes())
			if len(frames) != 1 || !bytes.Equal(frames[0].Body, body) {
				t.Fatal("mode0 wire incomplete")
			}
			if field == "name_tag" || field == "creature" {
				if eq.calls != 3 {
					t.Fatalf("read attempts %d", eq.calls)
				}
			}
			if field == "skill_page" && skill.calls != 3 {
				t.Fatal(skill.calls)
			}
		})
	}
}
func TestSceneObjectProjectionNeverDegradesTransportOrMissingCore(t *testing.T) {
	for _, tc := range []struct {
		err   error
		found bool
	}{{&net.OpError{Op: "read", Net: "tcp", Err: context.DeadlineExceeded}, true}, {context.DeadlineExceeded, false}} {
		s, p, repos := newTownMoveTest(t)
		p.selectedCharacterID = 29
		id, name, char, _ := s.selectedCharacterForEnter(context.Background(), p)
		repos.Skill = &sceneDeadlineSkill{SkillRepository: repos.Skill, failures: 10, err: tc.err}
		s.repositoryProvider = func() (r.Group, bool) { return repos, true }
		if _, err := s.buildCurrentSceneObjectListBodyForSessionInContextStrict(context.Background(), p, id, name, char, tc.found, currentSceneObjectContext); err == nil {
			t.Fatal("fatal read degraded")
		}
	}
}
func TestFinishLoadingSkillDeadlineRetriesOnceWithoutInventingPoints(t *testing.T) {
	for _, failures := range []int{1, 2} {
		s, p, repos := newTownMoveTest(t)
		p.selectedCharacterID = 29
		if err := repos.Skill.Save(context.Background(), r.SkillRecord{CharacterID: "29", Points: r.SkillPointState{TotalSP: 123, RemainingSP: 45, TotalTP: 67, RemainingTP: 8}}); err != nil {
			t.Fatal(err)
		}
		expected, err := s.prepareCurrentFinishLoadingCharacterStateSnapshot(p, "before")
		if err != nil {
			t.Fatal(err)
		}
		skill := &sceneDeadlineSkill{SkillRepository: repos.Skill, failures: failures, err: context.DeadlineExceeded}
		repos.Skill = skill
		s.repositoryProvider = func() (r.Group, bool) { return repos, true }
		body, err := s.prepareCurrentFinishLoadingCharacterStateSnapshot(p, "retry")
		if failures == 1 && (err != nil || !bytes.Equal(body, expected)) {
			t.Fatal("retry changed persisted points", err)
		}
		if failures == 2 && (!errors.Is(err, context.DeadlineExceeded) || body != nil) {
			t.Fatal("failed retry fabricated state", err)
		}
		if skill.calls != 2 {
			t.Fatal("retry count", skill.calls)
		}
	}
}
