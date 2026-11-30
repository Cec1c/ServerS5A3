package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/adventuregroup"
	dnfcharstat "longheng.io/server/internal/modules/dnf/charstat"
	"longheng.io/server/internal/modules/dnf/dungeoncmd"
	"longheng.io/server/internal/modules/dnf/guild"
	dnfhonor "longheng.io/server/internal/modules/dnf/honor"
	"longheng.io/server/internal/modules/dnf/premium"
	"longheng.io/server/internal/modules/dnf/progression"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func partyMonsterExperienceFixture(t *testing.T) (*Service, *gameSession, *gameSession) {
	return partyMonsterExperienceFixtureWithMonsters(t, 2)
}

func partyMonsterExperienceFixtureWithMonsters(t testing.TB, monsters int) (*Service, *gameSession, *gameSession) {
	t.Helper()
	s, leader, member, left, right := partyDungeonDeathFixture(t, monsters, func(s *Service, leader, _ *gameSession) {
		if _, ok := s.bootstrapManagedRuntimePartyForSession(leader); !ok {
			t.Fatal("party bootstrap")
		}
	})
	catalog, err := s.dungeonMonsterCatalog()
	if err != nil {
		t.Fatal(err)
	}
	source := catalog.source.(bridgePVFSource)
	installCurrentDungeonMonsterExperienceTestPVF(source)
	s.characterStats, err = dnfcharstat.Load(context.Background(), source, dnfcharstat.Options{})
	if err != nil {
		t.Fatal(err)
	}
	repositories, _ := s.repositoryGroup()
	for i, p := range []*gameSession{leader, member} {
		id := strconv.Itoa(int(p.selectedCharacterID))
		c, _, _ := repositories.Character.Load(context.Background(), id)
		c.Job = "0"
		c.Stats["exp"] = 0
		if err := repositories.Character.Save(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if err := repositories.Skill.Save(context.Background(), repo.SkillRecord{CharacterID: id, Points: repo.SkillPointState{TotalSP: 20, RemainingSP: 20, SyncedLevel: c.Level}}); err != nil {
			t.Fatal(err)
		}
		[]*runtimeDungeonState{left, right}[i].Character = repo.CloneCharacter(c)
		p.conn.(*bufferConn).write.Reset()
	}
	return s, leader, member
}

func TestPartyMonsterExperienceCreditsBothMembersRegardlessOfKiller(t *testing.T) {
	for _, killerID := range []uint16{99, 100} {
		t.Run(strconv.Itoa(int(killerID)), func(t *testing.T) {
			s, leader, member := partyMonsterExperienceFixture(t)
			killer := leader
			if killerID == 100 {
				killer = member
			}
			runtime := killer.dungeon.runtime
			monster := runtime.Room.Snapshot().Monsters[0]
			resources, err := s.currentDungeonExperienceCommitResources()
			if err != nil {
				t.Fatal(err)
			}
			award, err := currentDungeonMonsterExperienceAwardFor(runtime, monster, resources.Sources)
			if err != nil || award.Gain == 0 {
				t.Fatalf("fixture gain=%d err=%v", award.Gain, err)
			}
			request := make([]byte, dungeoncmd.DieMonsterRequestSize)
			binary.LittleEndian.PutUint32(request, monster.ObjectKey)
			binary.LittleEndian.PutUint16(request[4:], killerID)
			if err := s.handleDungeonMonsterDeath(killer, request); err != nil {
				t.Fatal(err)
			}
			repositories, _ := s.repositoryGroup()
			for _, p := range []*gameSession{leader, member} {
				c, _, _ := repositories.Character.Load(context.Background(), strconv.Itoa(int(p.selectedCharacterID)))
				if c.Stats["exp"] != int64(award.Gain) || p.dungeon.runtime.Character.Stats["exp"] != int64(award.Gain) {
					t.Fatalf("killer=%d recipient=%d persisted/runtime exp=%d/%d, want %d", killerID, p.selectedCharacterID, c.Stats["exp"], p.dungeon.runtime.Character.Stats["exp"], award.Gain)
				}
				found := false
				for _, frame := range splitUpperFrames(t, p.conn.(*bufferConn).write.Bytes()) {
					found = found || frame.msgID == currentDungeonCharacterStateMsgID
				}
				if !found {
					t.Fatalf("recipient %d received no experience state", p.selectedCharacterID)
				}
			}
			for _, p := range []*gameSession{leader, member, killer} {
				binary.LittleEndian.PutUint16(request[4:], p.selectedCharacterID)
				if err := s.handleDungeonMonsterDeath(p, request); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{"99", "100"} {
				c, _, _ := repositories.Character.Load(context.Background(), id)
				if c.Stats["exp"] != int64(award.Gain) {
					t.Fatalf("duplicate death re-awarded recipient %s", id)
				}
			}
		})
	}
}

func TestPartyMonsterExperienceSkipsIneligiblePeers(t *testing.T) {
	for _, reason := range []string{"left_party", "other_room", "dead", "returning"} {
		t.Run(reason, func(t *testing.T) {
			s, leader, member := partyMonsterExperienceFixture(t)
			switch reason {
			case "left_party":
				s.runtimePartyManagerForService().Leave(member.selectedCharacterID, member.characterGeneration)
			case "other_room":
				member.dungeon.runtime.Room = &runtimeDungeonRoom{}
			case "dead":
				markPartyDungeonLife(member.dungeon.runtime, member.selectedCharacterID, true)
			case "returning":
				member.dungeon.runtime.townReturnPending = true
			}
			monster := leader.dungeon.runtime.Room.Snapshot().Monsters[0]
			request := make([]byte, dungeoncmd.DieMonsterRequestSize)
			binary.LittleEndian.PutUint32(request, monster.ObjectKey)
			binary.LittleEndian.PutUint16(request[4:], leader.selectedCharacterID)
			if err := s.handleDungeonMonsterDeath(leader, request); err != nil {
				t.Fatal(err)
			}
			repositories, _ := s.repositoryGroup()
			c, _, _ := repositories.Character.Load(context.Background(), "100")
			if c.Stats["exp"] != 0 || member.dungeon.runtime.Character.Stats["exp"] != 0 {
				t.Fatal("ineligible peer was awarded kill experience")
			}
		})
	}
}

func TestPartyMonsterExperienceReceiptSurvivesFailedNotification(t *testing.T) {
	s, leader, member := partyMonsterExperienceFixture(t)
	member.conn = &failNthDungeonWriteConn{failAt: 1, err: fmt.Errorf("injected peer write failure")}
	runtime := leader.dungeon.runtime
	monster := runtime.Room.Snapshot().Monsters[0]
	request := make([]byte, dungeoncmd.DieMonsterRequestSize)
	binary.LittleEndian.PutUint32(request, monster.ObjectKey)
	binary.LittleEndian.PutUint16(request[4:], leader.selectedCharacterID)
	if err := s.handleDungeonMonsterDeath(leader, request); err != nil {
		t.Fatal(err)
	}
	repositories, _ := s.repositoryGroup()
	before, _, _ := repositories.Character.Load(context.Background(), "100")
	if before.Stats["exp"] == 0 {
		t.Fatal("failed notification rolled back committed experience")
	}
	member.conn = &bufferConn{}
	s.dispatchCurrentDungeonMonsterExperienceToPeersLocked(leader, runtime, monster)
	after, _, _ := repositories.Character.Load(context.Background(), "100")
	if before.Stats["exp"] != after.Stats["exp"] {
		t.Fatal("notification retry awarded experience twice")
	}
}

type partyExperienceSettlementProbe struct {
	base  repo.CharacterSettlementUnitOfWork
	mu    sync.Mutex
	calls map[string]int
}

type partyExperienceProgressionProbe struct {
	base  repo.CharacterProgressionUnitOfWork
	mu    sync.Mutex
	calls map[string]int
}

func (p *partyExperienceProgressionProbe) WithinCharacterProgression(ctx context.Context, id string, apply func(repo.CharacterRepository, repo.SkillRepository) error) error {
	p.mu.Lock()
	if p.calls == nil {
		p.calls = make(map[string]int)
	}
	p.calls[id]++
	p.mu.Unlock()
	return p.base.WithinCharacterProgression(ctx, id, apply)
}

func (p *partyExperienceProgressionProbe) callCount(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[id]
}

func (p *partyExperienceSettlementProbe) WithinCharacterSettlement(ctx context.Context, id string, apply func(repo.Group) error) error {
	p.mu.Lock()
	if p.calls == nil {
		p.calls = make(map[string]int)
	}
	p.calls[id]++
	p.mu.Unlock()
	return p.base.WithinCharacterSettlement(ctx, id, apply)
}

func (p *partyExperienceSettlementProbe) callCount(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[id]
}

type partyExperienceAccountMetadataProbe struct {
	repo.AccountRepository
	mu    sync.Mutex
	calls int
}

func (p *partyExperienceAccountMetadataProbe) LoadMetadataEntry(ctx context.Context, accountID, key string) (string, bool, error) {
	if key != premium.MetadataKey(premium.TypeBonusExp) {
		return "", false, nil
	}
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	account, found, err := p.AccountRepository.Load(ctx, accountID)
	if err != nil || !found {
		return "", found, err
	}
	value, found := account.Metadata[key]
	return value, found, nil
}

func (p *partyExperienceAccountMetadataProbe) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func partyExperienceKillMonsters(t testing.TB, s *Service, killer *gameSession, count int) {
	t.Helper()
	monsters := killer.dungeon.runtime.Room.Snapshot().Monsters
	if len(monsters) < count {
		t.Fatalf("monsters=%d want at least %d", len(monsters), count)
	}
	for _, monster := range monsters[:count] {
		size := dungeoncmd.DieMonsterRequestSize
		if s.options.currentClientVersion == "official-24.9" {
			size = dungeoncmd.Official249DieMonsterBaseSize
		}
		request := make([]byte, size)
		binary.LittleEndian.PutUint32(request, monster.ObjectKey)
		binary.LittleEndian.PutUint16(request[4:], killer.selectedCharacterID)
		if err := s.handleDungeonMonsterDeath(killer, request); err != nil {
			t.Fatal(err)
		}
	}
}

func partyExperienceRunBatchedKills(t testing.TB, s *Service, killer, receiver *gameSession, count int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.startGameSessionEvents(ctx, receiver); err != nil {
		t.Fatal(err)
	}
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer stopCancel()
			_ = s.stopGameSessionEvents(stopCtx, receiver)
			cancel()
		}
	})
	gateStarted := make(chan struct{})
	releaseGate := make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(releaseGate) }) }
	defer unblock()
	if err := s.tryPostGameSessionCharacterEvent(receiver, "test-party-experience-gate",
		receiver.selectedCharacterID, receiver.characterGeneration, func() error {
			close(gateStarted)
			<-releaseGate
			return nil
		}); err != nil {
		t.Fatal(err)
	}
	<-gateStarted
	partyExperienceKillMonsters(t, s, killer, count)
	finished := make(chan struct{})
	if err := s.tryPostGameSessionCharacterEvent(receiver, "test-party-experience-fence",
		receiver.selectedCharacterID, receiver.characterGeneration, func() error {
			close(finished)
			return nil
		}); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("party experience batch did not drain")
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := s.stopGameSessionEvents(stopCtx, receiver); err != nil {
		t.Fatal(err)
	}
	stopped = true
	cancel()
}

func preparePartyExperienceEndgame(t testing.TB, s *Service, sessions ...*gameSession) {
	t.Helper()
	repositories, _ := s.repositoryGroup()
	prepareDeathBurstCapsule(t, s, repositories)
	honorTables, err := dnfhonor.LoadTables(honorServiceTestSource{
		dnfhonor.TablePath: strings.Replace(honorServiceTestDocument(), "1 `100`", "1 `5`", 1),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.honorTable = honorTables
	ctx := context.Background()
	for _, session := range sessions {
		id := strconv.Itoa(int(session.selectedCharacterID))
		character, found, err := repositories.Character.Load(ctx, id)
		if err != nil || !found {
			t.Fatalf("load character %s found=%t err=%v", id, found, err)
		}
		character.Level = currentAdventureCharacterLevelCap
		character.Stats["exp"] = 0
		if err := repositories.Character.Save(ctx, character); err != nil {
			t.Fatal(err)
		}
		skill, found, err := repositories.Skill.Load(ctx, id)
		if err != nil || !found {
			t.Fatalf("load skill %s found=%t err=%v", id, found, err)
		}
		skill.Points.SyncedLevel = currentAdventureCharacterLevelCap
		if err := repositories.Skill.Save(ctx, skill); err != nil {
			t.Fatal(err)
		}
		session.dungeon.runtime.Character = repo.CloneCharacter(character)
	}
}

func enablePartyExperienceGrowthContract(t testing.TB, s *Service) {
	t.Helper()
	s.premiumCatalog = &currentPremiumCatalog{effectsByType: map[int64]currentPremiumEffectInfo{
		premium.TypeBonusExp: {BonusExperiencePercent: 20},
	}}
	repositories, _ := s.repositoryGroup()
	account, found, err := repositories.Account.Load(context.Background(), "account-1")
	if err != nil || !found {
		t.Fatalf("load growth-contract account found=%t err=%v", found, err)
	}
	if account.Metadata == nil {
		account.Metadata = make(map[string]string)
	}
	account.Metadata[premium.MetadataKey(premium.TypeBonusExp)] = "2147483647"
	if err := repositories.Account.Save(context.Background(), account); err != nil {
		t.Fatal(err)
	}
}

func seedPartyExperienceBoundary(t testing.TB, s *Service, sessions ...*gameSession) {
	t.Helper()
	catalog, err := s.dungeonMonsterCatalog()
	if err != nil {
		t.Fatal(err)
	}
	source := catalog.source.(bridgePVFSource)
	source[progression.ExperienceTablePath] = strings.TrimSpace(strings.Repeat("1000 ", 20) + strings.Repeat("10000 ", 70))
	source[progression.SkillPointTablePath] = "[sp table]\n20 20\n21 10\n[/sp table]\n[tp table]\n50 1\n[/tp table]\n"
	resources, err := s.currentDungeonExperienceCommitResources()
	if err != nil {
		t.Fatal(err)
	}
	repositories, _ := s.repositoryGroup()
	ctx := context.Background()
	for _, session := range sessions {
		id := strconv.Itoa(int(session.selectedCharacterID))
		character, found, err := repositories.Character.Load(ctx, id)
		if err != nil || !found {
			t.Fatalf("load character %s found=%t err=%v", id, found, err)
		}
		threshold, err := resources.Progression.ThresholdToNext(character.Level)
		if err != nil || threshold == 0 {
			t.Fatalf("threshold for %s level %d = %d, err=%v", id, character.Level, threshold, err)
		}
		character.Stats["exp"] = int64(threshold - 1)
		if err := repositories.Character.Save(ctx, character); err != nil {
			t.Fatal(err)
		}
		skill, found, err := repositories.Skill.Load(ctx, id)
		if err != nil || !found {
			t.Fatalf("load skill %s found=%t err=%v", id, found, err)
		}
		skill.Points.SyncedLevel = character.Level
		if err := repositories.Skill.Save(ctx, skill); err != nil {
			t.Fatal(err)
		}
		session.dungeon.runtime.Character = repo.CloneCharacter(character)
	}
}

func partyExperienceOp37Bodies(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var bodies [][]byte
	for _, frame := range splitUpperFrames(t, data) {
		if frame.msgID == currentDungeonCharacterStateMsgID {
			bodies = append(bodies, append([]byte(nil), frame.body...))
		}
	}
	return bodies
}

func assertPartyExperienceStatsEqual(t *testing.T, got, want map[string]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("stats len=%d want=%d", len(got), len(want))
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("stat %s=%d want=%d", key, got[key], value)
		}
	}
}

func partyExperienceEndgameState(t *testing.T, s *Service, session *gameSession) (repo.CharacterRecord, repo.SkillRecord, uint64, uint64) {
	t.Helper()
	repositories, _ := s.repositoryGroup()
	id := strconv.Itoa(int(session.selectedCharacterID))
	character, found, err := repositories.Character.Load(context.Background(), id)
	if err != nil || !found {
		t.Fatalf("load character %s found=%t err=%v", id, found, err)
	}
	skill, found, err := repositories.Skill.Load(context.Background(), id)
	if err != nil || !found {
		t.Fatalf("load skill %s found=%t err=%v", id, found, err)
	}
	account, found, err := repositories.Account.Load(context.Background(), "account-1")
	if err != nil || !found {
		t.Fatalf("load account found=%t err=%v", found, err)
	}
	state, err := adventuregroup.ParseRuntimeState(account, s.adventureGroupTable.Runtime(), s.gameplayNow())
	if err != nil {
		t.Fatal(err)
	}
	return character, skill, account.HonorExp, state.GrowthExperience
}

func TestPartyMonsterExperienceBatchesEightKillsLikeSerialCredits(t *testing.T) {
	batchService, batchLeader, batchMember := partyMonsterExperienceFixtureWithMonsters(t, 8)
	serialService, serialLeader, serialMember := partyMonsterExperienceFixtureWithMonsters(t, 8)
	for _, s := range []*Service{batchService, serialService} {
		s.options.currentClientVersion = "official-24.9"
	}
	preparePartyExperienceEndgame(t, batchService, batchLeader, batchMember)
	preparePartyExperienceEndgame(t, serialService, serialLeader, serialMember)
	enablePartyExperienceGrowthContract(t, batchService)
	enablePartyExperienceGrowthContract(t, serialService)
	batchRepos, _ := batchService.repositoryGroup()
	serialRepos, _ := serialService.repositoryGroup()
	batchProbe := &partyExperienceSettlementProbe{base: batchRepos.CharacterSettlement}
	serialProbe := &partyExperienceSettlementProbe{base: serialRepos.CharacterSettlement}
	batchRepos.CharacterSettlement = batchProbe
	serialRepos.CharacterSettlement = serialProbe
	batchService.repositoryProvider = func() (repo.Group, bool) { return batchRepos, true }
	serialService.repositoryProvider = func() (repo.Group, bool) { return serialRepos, true }

	partyExperienceRunBatchedKills(t, batchService, batchLeader, batchMember, 8)
	partyExperienceKillMonsters(t, serialService, serialLeader, 8)

	if got := batchProbe.callCount("100"); got != 1 {
		t.Fatalf("batched recipient transactions=%d want 1", got)
	}
	if got := serialProbe.callCount("100"); got != 8 {
		t.Fatalf("serial recipient transactions=%d want 8", got)
	}
	batchCharacter, batchSkill, _, batchCapsule := partyExperienceEndgameState(t, batchService, batchMember)
	serialCharacter, serialSkill, _, serialCapsule := partyExperienceEndgameState(t, serialService, serialMember)
	if batchCharacter.Level != serialCharacter.Level || batchSkill.Points != serialSkill.Points {
		t.Fatalf("endgame mismatch batch=%d/%+v serial=%d/%+v",
			batchCharacter.Level, batchSkill.Points, serialCharacter.Level, serialSkill.Points)
	}
	if batchCapsule != serialCapsule {
		t.Fatalf("capsule batch=%d serial=%d", batchCapsule, serialCapsule)
	}
	assertPartyExperienceStatsEqual(t, batchCharacter.Stats, serialCharacter.Stats)
	battlePassKey := fmt.Sprintf("%s%s:1:-1", repo.BattlePassCounterPrefix, repo.ActivityDay(batchService.gameplayNow()))
	if batchCharacter.Stats[currentHonorExpertProgressExperienceStatKey] <= 0 ||
		batchCharacter.Stats[battlePassKey] <= 0 || batchCapsule == 0 {
		t.Fatalf("cap coverage honor=%d battle_pass=%d capsule=%d",
			batchCharacter.Stats[currentHonorExpertProgressExperienceStatKey],
			batchCharacter.Stats[battlePassKey], batchCapsule)
	}
	batchStates := partyExperienceOp37Bodies(t, batchMember.conn.(*bufferConn).write.Bytes())
	serialStates := partyExperienceOp37Bodies(t, serialMember.conn.(*bufferConn).write.Bytes())
	if len(batchStates) != 1 || len(serialStates) != 8 {
		t.Fatalf("op37 batch=%d serial=%d", len(batchStates), len(serialStates))
	}
	if !bytes.Equal(batchStates[0], serialStates[len(serialStates)-1]) {
		t.Fatalf("final op37 differs batch=%x serial=%x", batchStates[0], serialStates[len(serialStates)-1])
	}
}

func TestPartyMonsterExperienceEightKillsSplitsOnlyAtLevelBoundary(t *testing.T) {
	batchService, batchLeader, batchMember := partyMonsterExperienceFixtureWithMonsters(t, 8)
	serialService, serialLeader, serialMember := partyMonsterExperienceFixtureWithMonsters(t, 8)
	for _, s := range []*Service{batchService, serialService} {
		s.options.currentClientVersion = "official-24.9"
	}
	seedPartyExperienceBoundary(t, batchService, batchMember)
	seedPartyExperienceBoundary(t, serialService, serialMember)
	batchRepositories, _ := batchService.repositoryGroup()
	serialRepositories, _ := serialService.repositoryGroup()
	batchProbe := &partyExperienceProgressionProbe{base: batchRepositories.CharacterProgression}
	serialProbe := &partyExperienceProgressionProbe{base: serialRepositories.CharacterProgression}
	batchRepositories.CharacterProgression = batchProbe
	serialRepositories.CharacterProgression = serialProbe
	batchService.repositoryProvider = func() (repo.Group, bool) { return batchRepositories, true }
	serialService.repositoryProvider = func() (repo.Group, bool) { return serialRepositories, true }

	partyExperienceRunBatchedKills(t, batchService, batchLeader, batchMember, 8)
	partyExperienceKillMonsters(t, serialService, serialLeader, 8)

	if got := batchProbe.callCount("100"); got != 2 {
		t.Fatalf("boundary recipient transactions=%d want 2", got)
	}
	if got := serialProbe.callCount("100"); got != 8 {
		t.Fatalf("serial boundary transactions=%d want 8", got)
	}
	batchCharacter, batchFound, err := batchRepositories.Character.Load(context.Background(), "100")
	serialCharacter, serialFound, err := serialRepositories.Character.Load(context.Background(), "100")
	if err != nil || !batchFound || !serialFound {
		t.Fatalf("load recipients batch=%t serial=%t err=%v", batchFound, serialFound, err)
	}
	batchSkill, batchSkillFound, err := batchRepositories.Skill.Load(context.Background(), "100")
	serialSkill, serialSkillFound, err := serialRepositories.Skill.Load(context.Background(), "100")
	if err != nil || !batchSkillFound || !serialSkillFound || batchSkill.Points != serialSkill.Points {
		t.Fatalf("skill batch=%t/%+v serial=%t/%+v err=%v", batchSkillFound, batchSkill.Points, serialSkillFound, serialSkill.Points, err)
	}
	assertPartyExperienceStatsEqual(t, batchCharacter.Stats, serialCharacter.Stats)
	if batchCharacter.Level != serialCharacter.Level {
		t.Fatalf("level batch=%d serial=%d", batchCharacter.Level, serialCharacter.Level)
	}
	batchStates := partyExperienceOp37Bodies(t, batchMember.conn.(*bufferConn).write.Bytes())
	serialStates := partyExperienceOp37Bodies(t, serialMember.conn.(*bufferConn).write.Bytes())
	if len(batchStates) != 1 || len(serialStates) != 8 || !bytes.Equal(batchStates[0], serialStates[len(serialStates)-1]) {
		t.Fatalf("boundary op37 batch=%d serial=%d", len(batchStates), len(serialStates))
	}
}

func TestCurrentDungeonMonsterExperienceBonusCacheReusesEntitlements(t *testing.T) {
	s, runtime, repositories := prepareCurrentDungeonMonsterExperienceTest(t)
	ctx := context.Background()
	s.premiumCatalog = &currentPremiumCatalog{effectsByType: map[int64]currentPremiumEffectInfo{
		premium.TypeBonusExp: {BonusExperiencePercent: 20},
	}}
	account, found, err := repositories.Account.Load(ctx, "account-1")
	if err != nil {
		t.Fatalf("load account err=%v", err)
	}
	if !found {
		account = repo.AccountRecord{AccountID: "account-1"}
	}
	account.Metadata = map[string]string{premium.MetadataKey(premium.TypeBonusExp): "2147483647"}
	if err := repositories.Account.Save(ctx, account); err != nil {
		t.Fatal(err)
	}
	probe := &partyExperienceAccountMetadataProbe{AccountRepository: repositories.Account}
	repositories.Account = probe
	s.repositoryProvider = func() (repo.Group, bool) { return repositories, true }
	character, _, _ := repositories.Character.Load(ctx, "99")
	character.Name = "经验会员"
	if err := repositories.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	registry := guild.NewRegistry()
	group, err := registry.Create(character, "经验公会", s.gameplayNow())
	if err != nil {
		t.Fatal(err)
	}
	group.Benefits = map[byte]guild.Benefit{1: {Type: 1, Value: 10, ExpiresAt: s.gameplayNow().Add(time.Hour)}}
	if err := guild.Save(ctx, repositories.Settings, registry, s.gameplayNow()); err != nil {
		t.Fatal(err)
	}
	session := &gameSession{selectedCharacterID: 99, dungeon: dungeonSessionState{runtime: runtime}}
	cache := newCurrentDungeonMonsterExperienceBonusCache()
	for i := 0; i < 8; i++ {
		result, err := s.prepareCurrentDungeonMonsterExperienceBonusesWithCache(ctx, session, runtime,
			currentDungeonMonsterExperienceCommitResult{Award: currentDungeonMonsterExperienceAward{Gain: 100}}, cache)
		if err != nil {
			t.Fatal(err)
		}
		if result.GrowthContractBonus != 20 || result.GuildBonus != 10 {
			t.Fatalf("kill %d growth=%d guild=%d", i, result.GrowthContractBonus, result.GuildBonus)
		}
	}
	if got := probe.callCount(); got != 1 {
		t.Fatalf("growth entitlement reads=%d want 1 per wave", got)
	}
	if _, err := s.prepareCurrentDungeonMonsterExperienceBonusesWithCache(ctx, session, runtime,
		currentDungeonMonsterExperienceCommitResult{Award: currentDungeonMonsterExperienceAward{Gain: 100}},
		newCurrentDungeonMonsterExperienceBonusCache()); err != nil {
		t.Fatal(err)
	}
	if got := probe.callCount(); got != 2 {
		t.Fatalf("fresh wave reused stale entitlement reads=%d want 2", got)
	}
}

func TestCurrentDungeonDeathBurstExperienceProjectionUsesAllBonusFields(t *testing.T) {
	s, runtime, _ := prepareCurrentDungeonMonsterExperienceTest(t)
	resources, err := s.currentDungeonExperienceCommitResources()
	if err != nil {
		t.Fatal(err)
	}
	result := currentDungeonMonsterExperienceCommitResult{
		Award:               currentDungeonMonsterExperienceAward{Gain: 40},
		WelcomeBonus:        20,
		LuckyCharacterBonus: 20,
		FatigueBurnBonus:    20,
	}
	projected, crossing, err := currentDungeonDeathBurstExperienceProjection(
		runtime.Character, resources.Progression, 900, result,
	)
	if err != nil || projected != 1000 || !crossing {
		t.Fatalf("projected=%d crossing=%t err=%v", projected, crossing, err)
	}
}

func TestCurrentPartyMonsterExperienceQueueRejectsStaleAndDetachesOneGeneration(t *testing.T) {
	session := &gameSession{}
	q := &currentPartyMonsterExperienceQueue{}
	first := boundGameSessionCharacter{session: session, character: 100, generation: 2}
	key := currentPartyMonsterExperienceKey{
		partyID:  12,
		instance: &dungeonPartyInstance{},
		room:     &runtimeDungeonRoom{},
		scene:    &worldmap.DungeonSession{},
	}
	for i := 0; i < 3; i++ {
		result := q.enqueue(currentPartyMonsterExperienceItem{identity: first, key: key, monster: runtimeDungeonMonster{ObjectKey: uint32(i + 1)}})
		if result.post != (i == 0) || result.stale || result.full {
			t.Fatalf("enqueue %d=%+v", i, result)
		}
	}
	items := q.detach(1)
	if len(items) != 3 || items[0].monster.ObjectKey != 1 || items[2].monster.ObjectKey != 3 {
		t.Fatalf("detached items=%+v", items)
	}
	q.enqueue(currentPartyMonsterExperienceItem{identity: first, key: key})
	old := boundGameSessionCharacter{session: session, character: 100, generation: 1}
	if result := q.enqueue(currentPartyMonsterExperienceItem{identity: old, key: key}); !result.stale {
		t.Fatalf("old generation was accepted: %+v", result)
	}
	newer := boundGameSessionCharacter{session: session, character: 100, generation: 3}
	replacement := q.enqueue(currentPartyMonsterExperienceItem{identity: newer, key: key})
	if !replacement.post || replacement.stale {
		t.Fatalf("new generation did not replace old queue: %+v", replacement)
	}
	items = q.detach(replacement.token)
	if len(items) != 1 || items[0].identity.generation != 3 {
		t.Fatalf("replacement group=%+v", items)
	}
	grouped := &currentPartyMonsterExperienceQueue{}
	grouped.enqueue(currentPartyMonsterExperienceItem{identity: newer, key: key})
	secondKey := key
	secondKey.room = &runtimeDungeonRoom{}
	grouped.enqueue(currentPartyMonsterExperienceItem{identity: newer, key: secondKey})
	detached := grouped.detach(1)
	if len(detached) != 2 || detached[0].key != key || detached[1].key != secondKey {
		t.Fatalf("detached groups=%+v", detached)
	}
	if result := grouped.enqueue(currentPartyMonsterExperienceItem{identity: newer, key: key}); !result.post {
		t.Fatalf("arrival after detach did not get its own event: %+v", result)
	}
	for i := 0; i < currentPartyMonsterExperienceQueueLimit; i++ {
		q.enqueue(currentPartyMonsterExperienceItem{identity: newer, key: key})
	}
	if result := q.enqueue(currentPartyMonsterExperienceItem{identity: newer, key: key}); !result.full {
		t.Fatalf("full queue did not request overflow fallback: %+v", result)
	}
}

func benchmarkPartyMonsterExperienceEightAwards(b *testing.B, endgame bool, batched bool) {
	b.Helper()
	b.ReportAllocs()
	transactionTotal := 0
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		s, leader, receiver := partyMonsterExperienceFixtureWithMonsters(b, 8)
		s.options.currentClientVersion = "official-24.9"
		if endgame {
			preparePartyExperienceEndgame(b, s, leader, receiver)
		} else {
			seedPartyExperienceBoundary(b, s, receiver)
		}
		repositories, _ := s.repositoryGroup()
		var transactionCallCount func() int
		if endgame {
			probe := &partyExperienceSettlementProbe{base: repositories.CharacterSettlement}
			repositories.CharacterSettlement = probe
			transactionCallCount = func() int { return probe.callCount("100") }
		} else {
			probe := &partyExperienceProgressionProbe{base: repositories.CharacterProgression}
			repositories.CharacterProgression = probe
			transactionCallCount = func() int { return probe.callCount("100") }
		}
		s.repositoryProvider = func() (repo.Group, bool) { return repositories, true }
		func() {
			var releaseGate chan struct{}
			if batched {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if err := s.startGameSessionEvents(ctx, receiver); err != nil {
					b.Fatal(err)
				}
				gateStarted := make(chan struct{})
				releaseGate = make(chan struct{})
				if err := s.tryPostGameSessionCharacterEvent(receiver, "benchmark-party-experience-gate",
					receiver.selectedCharacterID, receiver.characterGeneration, func() error {
						close(gateStarted)
						<-releaseGate
						return nil
					}); err != nil {
					b.Fatal(err)
				}
				<-gateStarted
			}
			b.StartTimer()
			partyExperienceKillMonsters(b, s, leader, 8)
			if batched {
				finished := make(chan struct{})
				if err := s.tryPostGameSessionCharacterEvent(receiver, "benchmark-party-experience-fence",
					receiver.selectedCharacterID, receiver.characterGeneration, func() error {
						close(finished)
						return nil
					}); err != nil {
					b.Fatal(err)
				}
				close(releaseGate)
				select {
				case <-finished:
				case <-time.After(15 * time.Second):
					b.Fatal("party experience benchmark batch did not drain")
				}
			}
			b.StopTimer()
			if batched {
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer stopCancel()
				if err := s.stopGameSessionEvents(stopCtx, receiver); err != nil {
					b.Fatal(err)
				}
			}
		}()
		transactions := transactionCallCount()
		if transactions == 0 {
			b.Fatal("benchmark did not execute recipient progression")
		}
		transactionTotal += transactions
	}
	b.ReportMetric(float64(transactionTotal)/float64(b.N), "txn/op")
}

func BenchmarkPartyMonsterExperienceEightAwards(b *testing.B) {
	for _, scenario := range []struct {
		name    string
		endgame bool
	}{
		{name: "level_boundary"},
		{name: "actual_cap", endgame: true},
	} {
		for _, implementation := range []struct {
			name    string
			batched bool
		}{
			{name: "serial_per_kill"},
			{name: "batched", batched: true},
		} {
			b.Run(scenario.name+"/"+implementation.name, func(b *testing.B) {
				benchmarkPartyMonsterExperienceEightAwards(b, scenario.endgame, implementation.batched)
			})
		}
	}
}
