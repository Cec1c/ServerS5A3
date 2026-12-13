package dnfbridge

import (
	"context"
	"encoding/binary"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
	town "longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func advanceFakeDeathQueue(q *fakeCurrentDungeonDeathTimerQueue, d time.Duration) {
	q.mu.Lock()
	q.now = q.now.Add(d)
	q.mu.Unlock()
}

func fireFakeDeathTaskAtNow(q *fakeCurrentDungeonDeathTimerQueue, task *fakeCurrentDungeonDeathTimerTask) {
	q.mu.Lock()
	if q.active[task.name] == task {
		delete(q.active, task.name)
	}
	cancelled := task.cancelled
	due := q.now
	q.mu.Unlock()
	if cancelled {
		return
	}
	task.callback(due)
}

func lastFakeDeathTask(t *testing.T, q *fakeCurrentDungeonDeathTimerQueue) *fakeCurrentDungeonDeathTimerTask {
	t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.tasks) == 0 {
		t.Fatal("no scheduled death timer tasks")
	}
	return q.tasks[len(q.tasks)-1]
}

func TestFiendWarPartyWipeAfterCoinExhaustionReturnsBothBossRoomsToStart(t *testing.T) {
	f, peers := r134N1FixtureMembers(t, 4)
	s := f.service
	queue := newFakeCurrentDungeonDeathTimerQueue()
	queue.now = time.Now()
	s.gameplayTimers = queue

	b, runs := prepareTwoCurrentFiendWarBossRuns(t, f, peers)
	for pair := 0; pair < 2; pair++ {
		inst := runs[pair*2].partyInstance
		inst.id = uint64(pair + 1)
		inst.members = map[uint16]time.Time{}
		inst.sessions = map[uint16]*gameSession{}
		inst.memberRuntimes = map[uint16]*runtimeDungeonState{}
		inst.deadMembers = map[uint16]bool{}
		inst.deathDueAt = map[uint16]time.Time{}
		for i := pair * 2; i < pair*2+2; i++ {
			p := peers[i]
			r := runs[i]
			r.Dungeon.SourceSections = []worldmap.RawSection{{Name: "coin limit", Tokens: []pvf.Token{{Kind: pvf.TokenInt, Int: 2}}}}
			r.lifecycleToken = uint64(100 + i)
			p.dungeon.runToken = r.lifecycleToken
			inst.members[p.selectedCharacterID] = time.Now()
			inst.sessions[p.selectedCharacterID] = p
			inst.memberRuntimes[p.selectedCharacterID] = r
			b.Participation[p.selectedCharacterID] = currentRaidParticipation{RunID: r.raidEntry.RunID, Runtime: r, Session: p}
		}
	}

	dieBody := make([]byte, currentDungeonDieCharacterBodySize)
	useCoin := func(p *gameSession) []byte {
		buf := make([]byte, 2)
		binary.LittleEndian.PutUint16(buf, currentSceneActorObjectKey(p.selectedCharacterID))
		return buf
	}

	// Team 0 uses both coins (limit=2): peer[0] dies + revives, peer[1] dies + revives.
	if err := s.handleDungeonDieCharacter(peers[0], dieBody); err != nil {
		t.Fatal(err)
	}
	if err := s.handleDungeonUseCoin(peers[0], useCoin(peers[0])); err != nil {
		t.Fatal(err)
	}
	if err := s.handleDungeonDieCharacter(peers[1], dieBody); err != nil {
		t.Fatal(err)
	}
	if err := s.handleDungeonUseCoin(peers[1], useCoin(peers[1])); err != nil {
		t.Fatal(err)
	}
	if got := b.RunCoins[runs[0].raidEntry.RunID]; got != 2 {
		t.Fatalf("expected 2 coins recorded for FiendWar run, got %d", got)
	}

	// Now peer[0] dies first (peer[1] still alive) -> timer fires -> peer[0] retained as spectator, NOT kicked.
	if err := s.handleDungeonDieCharacter(peers[0], dieBody); err != nil {
		t.Fatal(err)
	}
	taskPeer0 := lastFakeDeathTask(t, queue)
	// Attempting a 3rd coin must be rejected because coin limit=2 is reached.
	if err := s.handleDungeonUseCoin(peers[0], useCoin(peers[0])); err != nil {
		t.Fatal(err)
	}
	if !runs[0].deathReturnWaiting || !runs[0].partyInstance.deadMembers[peers[0].selectedCharacterID] {
		t.Fatal("3rd revive coin bypassed FiendWar coin limit=2")
	}
	// Fire peer[0]'s timer while peer[1] is still alive.
	advanceFakeDeathQueue(queue, currentDungeonDeathReturnDelay)
	fireFakeDeathTaskAtNow(queue, taskPeer0)
	if runs[0].townReturnPending || runs[0].townReturnOp24Sent {
		t.Fatal("first dead member returned to town while partner was still alive")
	}

	// Now peer[1] (last survivor on Team 0, follower!) dies -> coins exhausted -> 3s delay -> wipe triggers!
	if err := s.handleDungeonDieCharacter(peers[1], dieBody); err != nil {
		t.Fatal(err)
	}
	taskPeer1 := lastFakeDeathTask(t, queue)
	delay := runs[1].deathReturnDueAt.Sub(queue.Now())
	if delay != currentFiendWarCoinExhaustedReturnDelay {
		t.Fatalf("expected coin-exhausted return delay %v, got %v", currentFiendWarCoinExhaustedReturnDelay, delay)
	}
	advanceFakeDeathQueue(queue, currentFiendWarCoinExhaustedReturnDelay)
	fireFakeDeathTaskAtNow(queue, taskPeer1)

	if !runs[1].townReturnPending || !runs[1].townReturnOp24Sent || int(runs[1].townReturnTransition.AreaID) != b.FiendWar.Config.WaitingArea {
		t.Fatalf("last dead member did not return to FiendWar WaitingArea: pending=%v op24=%v area=%d want=%d",
			runs[1].townReturnPending, runs[1].townReturnOp24Sent, runs[1].townReturnTransition.AreaID, b.FiendWar.Config.WaitingArea)
	}
	if !b.FiendWarRetreatRuns[runs[0].raidEntry.RunID] || !b.FiendWarRetreatRuns[runs[2].raidEntry.RunID] {
		t.Fatalf("boss wipe did not mark both boss runs for retreat: %+v", b.FiendWarRetreatRuns)
	}
	// Maintenance ejects teammate peer[0] AND coupled boss team peers[2], peers[3] to WaitingArea.
	for _, idx := range []int{0, 2, 3} {
		if err := s.maintainCurrentFiendWarSession(peers[idx]); err != nil {
			t.Fatalf("maintain peer[%d]: %v", idx, err)
		}
		if !runs[idx].townReturnPending || !runs[idx].townReturnOp24Sent || int(runs[idx].townReturnTransition.AreaID) != b.FiendWar.Config.WaitingArea {
			t.Fatalf("peer[%d] not returned to WaitingArea after boss wipe: pending=%v op24=%v area=%d",
				idx, runs[idx].townReturnPending, runs[idx].townReturnOp24Sent, runs[idx].townReturnTransition.AreaID)
		}
	}
}

func TestFiendWarPartyWipeWaitsForLastDeadMemberCountdownWhenCoinsRemain(t *testing.T) {
	f, peers := r134N1FixtureMembers(t, 2)
	s, b := f.service, f.state.Battle
	queue := newFakeCurrentDungeonDeathTimerQueue()
	queue.now = time.Now()
	s.gameplayTimers = queue

	table, err := town.Load(context.Background(), s.initialEquipmentArchive, town.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.townCatalog = table

	area := 0
	for id, a := range b.FiendWar.Config.Areas {
		if a.Dungeon > 0 && b.FiendWar.AreaOpen(id) && a.MemberMax >= 2 {
			area = id
			break
		}
	}
	if area == 0 {
		t.Fatal("missing open multi-member FiendWar area")
	}
	dungeonID := int64(b.FiendWar.Config.Areas[area].Dungeon)
	managed, ok := s.replaceManagedRuntimeParty(runtimeRaidGroupPartyState(*f.state, f.state.Members[:2]))
	if !ok {
		t.Fatal("failed to create temporary party")
	}
	instance := &dungeonPartyInstance{
		id:             1,
		key:            dungeonPartyRunKey{PartyID: uint16(managed.PartyID), DungeonID: dungeonID},
		members:        map[uint16]time.Time{},
		sessions:       map[uint16]*gameSession{},
		memberRuntimes: map[uint16]*runtimeDungeonState{},
		deadMembers:    map[uint16]bool{},
		deathDueAt:     map[uint16]time.Time{},
	}
	runs := make([]*runtimeDungeonState, 2)
	for i := 0; i < 2; i++ {
		p := peers[i]
		_, r := prepareTutorialScopeRuntime(t, tutorialScopeFixtureOptions{disableTutorial: true, singleMonster: true})
		r.Dungeon.ID = dungeonID
		r.Dungeon.SourceSections = []worldmap.RawSection{{Name: "coin limit", Tokens: []pvf.Token{{Kind: pvf.TokenInt, Int: 8}}}}
		r.AccountID = p.accountID
		r.Character = repo.CharacterRecord{CharacterID: strconv.Itoa(int(p.selectedCharacterID)), AccountID: p.accountID}
		r.lifecycleToken = uint64(200 + i)
		p.dungeon.runtime = r
		p.dungeon.runToken = r.lifecycleToken
		runs[i] = r
		b.FiendWar.MemberAreas[p.selectedCharacterID] = area
		setCurrentFiendWarTestOrigin(p, area)
		p.townSceneReadyCharacterID = p.selectedCharacterID
		r.partyInstance = instance
		instance.members[p.selectedCharacterID] = time.Now()
		instance.sessions[p.selectedCharacterID] = p
		instance.memberRuntimes[p.selectedCharacterID] = r
	}
	if err := s.freezeCurrentRaidDungeonGroupEntry(peers[0], runs[0], []*runtimePartyPreparedDungeonEntry{{session: peers[1], runtime: runs[1]}}); err != nil {
		t.Fatal(err)
	}
	b.Participation = map[uint16]currentRaidParticipation{
		peers[0].selectedCharacterID: {RunID: runs[0].raidEntry.RunID, Runtime: runs[0], Session: peers[0]},
		peers[1].selectedCharacterID: {RunID: runs[1].raidEntry.RunID, Runtime: runs[1], Session: peers[1]},
	}

	dieBody := make([]byte, currentDungeonDieCharacterBodySize)
	// t=0: peer[0] dies (due at t=10s)
	if err := s.handleDungeonDieCharacter(peers[0], dieBody); err != nil {
		t.Fatal(err)
	}
	task0 := lastFakeDeathTask(t, queue)
	// t=9s: peer[1] dies (due at t=19s) while coins still remain (0/8)
	advanceFakeDeathQueue(queue, 9*time.Second)
	if err := s.handleDungeonDieCharacter(peers[1], dieBody); err != nil {
		t.Fatal(err)
	}
	task1 := lastFakeDeathTask(t, queue)
	// t=10s: peer[0]'s timer fires at exact due=t+10s -> MUST NOT kick yet because peer[1] still has 9s left!
	advanceFakeDeathQueue(queue, 1*time.Second)
	fireFakeDeathTaskAtNow(queue, task0)
	if runs[0].townReturnPending || runs[1].townReturnPending {
		t.Fatal("wipe triggered prematurely before last dead member's 10s countdown expired")
	}
	// t=19s: peer[1]'s timer fires at exact due=t+19s -> all dead & expired -> triggers wipe return!
	advanceFakeDeathQueue(queue, 9*time.Second)
	fireFakeDeathTaskAtNow(queue, task1)
	if !runs[1].townReturnPending || !runs[1].townReturnOp24Sent || int(runs[1].townReturnTransition.AreaID) != b.FiendWar.Config.WaitingArea {
		t.Fatal("wipe did not return last dead member after 10s countdown expired")
	}
	if err := s.maintainCurrentFiendWarSession(peers[0]); err != nil {
		t.Fatal(err)
	}
	if !runs[0].townReturnPending || !runs[0].townReturnOp24Sent || int(runs[0].townReturnTransition.AreaID) != b.FiendWar.Config.WaitingArea {
		t.Fatal("teammate was not returned to WaitingArea after wipe")
	}
}
