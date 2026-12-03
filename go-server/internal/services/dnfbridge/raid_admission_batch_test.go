package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/raid"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

type admissionTextFixture struct {
	version uint64
	count int
	reads int
}

func (s *admissionTextFixture) AdmissionRuleVersion() uint64 { return s.version }
func (s *admissionTextFixture) ReadText(path string) (string, error) {
	s.reads++
	item := 11
	if path == "etc/raid/luke/luke.etc" { item = 12 }
	return fmt.Sprintf("[ENTRY COST]\n%d %d\n[WAITING ROOM]\n1 0\n[RAID START MINIMUM MEMBER]\n2\n[SINGLE RAID START MINIUM MEMBER]\n1\n[RAID MEMBER MAX]\n20\n", item, s.count), nil
}

func TestRaidAdmissionRuleCacheSourceVersionAndRoute(t *testing.T) {
	src := &admissionTextFixture{count: 1}
	s := &Service{dungeonRuleSource: src}
	p := &gameSession{}
	check := func(channel byte, item uint32, count int64, reads int) {
		t.Helper()
		p.channel.Type = channel
		r, err := s.currentRaidAdmissionRule(p)
		if err != nil || r.ItemID != item || r.Count != count || src.reads != reads {
			t.Fatalf("route %d rule=%+v err=%v reads=%d want %d", channel,r,err,src.reads,reads)
		}
	}
	check(dnfenum.RaidChannelType,11,1,1)
	check(dnfenum.RaidChannelType,11,1,1)
	check(dnfenum.HiddenRaidType,12,1,2)
	check(dnfenum.RaidChannelType,11,1,2)
	src.version++
	src.count=0
	if _,err:=s.currentRaidAdmissionRule(p);err==nil {t.Fatal("invalid revision reused an old rule")}
	src.count=3
	check(dnfenum.RaidChannelType,11,3,4)
	src=&admissionTextFixture{version:src.version,count:5}
	s.dungeonRuleSource=src
	check(dnfenum.RaidChannelType,11,5,1)
}

type fakeAdmissionOwnerBatchTrade struct {
	dnfrepo.CharacterTradeUnitOfWork
	calls [][]string
	items []int64
	rows  map[string]dnfrepo.InventoryItemOwner
}

func (f *fakeAdmissionOwnerBatchTrade) LoadInventoryItemOwners(_ context.Context, ids []string, itemID int64) (map[string]dnfrepo.InventoryItemOwner, error) {
	f.calls = append(f.calls, slices.Clone(ids))
	f.items = append(f.items, itemID)
	return f.rows, nil
}

type countingAdmissionInventoryRepo struct {
	dnfrepo.InventoryRepository
	loads int
}

func (r *countingAdmissionInventoryRepo) Load(ctx context.Context, id string) (dnfrepo.InventoryRecord, bool, error) {
	r.loads++
	return r.InventoryRepository.Load(ctx, id)
}

func TestRaidAdmissionBatchConverts2NToSingleCallAndPreservesThreeStatesAndSaturation(t *testing.T) {
	s, viewer, actor, conn, _, state := prepareApprovedCurrentRaid(t)
	s.dungeonRuleSource = &admissionTextFixture{count: 5}
	viewerID := strconv.Itoa(int(viewer.selectedCharacterID))
	actorID := strconv.Itoa(int(actor.selectedCharacterID))
	thirdCharID := uint16(actor.selectedCharacterID + 10)
	thirdID := strconv.Itoa(int(thirdCharID))

	// Add a 3rd member to prove roster ordering and 0-matching-slots state.
	s.raidMu.Lock()
	live := s.raids[state.RaidKey]
	s.appendRuntimeRaidMemberLocked(live, runtimeRaidMemberState{CharID: thirdCharID, Name: "ZeroTicket", Level: 90, Job: 1})
	state = cloneRuntimeRaidQueryState(*live)
	s.raidMu.Unlock()

	repos, _ := s.repositoryGroup()
	invCounter := &countingAdmissionInventoryRepo{InventoryRepository: repos.Inventory}
	batchTrade := &fakeAdmissionOwnerBatchTrade{
		CharacterTradeUnitOfWork: repos.CharacterTrade,
		rows: map[string]dnfrepo.InventoryItemOwner{
			viewerID: {
				AccountID:      viewer.accountID,
				InventoryFound: true,
				SlotCounts: map[string]int64{
					"0:1": 60000,
					"0:2": 10000, // saturates to 65535
					"1:0": 999,   // non-main inventory ignored
				},
			},
			actorID: {
				AccountID:      actor.accountID,
				InventoryFound: true,
				SlotCounts: map[string]int64{
					"0:3": 5,
				},
			},
			thirdID: {
				AccountID:      "dnf:99999",
				InventoryFound: true,
				SlotCounts:     nil, // valid inventory, zero matching items
			},
		},
	}
	repos.Inventory = invCounter
	repos.CharacterTrade = batchTrade
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	// 1) CMD 658 uses single batch read instead of 2*3 sequential calls.
	conn.write.Reset()
	if err := s.handleOnlineRaidEntryCostInfo(viewer, 658, []byte{0}); err != nil {
		t.Fatalf("cmd658 err=%v", err)
	}
	if len(batchTrade.calls) != 1 || invCounter.loads != 0 {
		t.Fatalf("cmd658 batch_calls=%d inv_loads=%d", len(batchTrade.calls), invCounter.loads)
	}
	if !slices.Equal(batchTrade.calls[0], []string{viewerID, actorID, thirdID}) {
		t.Fatalf("cmd658 ids=%v", batchTrade.calls[0])
	}
	frames := splitAllGameServerUpperPackets(t, conn.write.Bytes())
	if len(frames) != 2 || frames[0].Header.MsgID != 658 || frames[1].Header.MsgID != 598 {
		t.Fatalf("cmd658 frames=%d", len(frames))
	}
	want := raid.BuildEntryCostStatusBody([]raid.EntryCostStatus{
		{CharacterID: viewer.selectedCharacterID, Ready: true, OwnedCount: 65535},
		{CharacterID: actor.selectedCharacterID, Ready: true, OwnedCount: 5},
		{CharacterID: thirdCharID, Ready: false, OwnedCount: 0},
	})
	if !slices.Equal(frames[1].Body, want) {
		t.Fatalf("cmd658 598 body=%x want=%x", frames[1].Body, want)
	}

	// 2) CMD 1359 also uses single batch read for its 598 tail.
	conn.write.Reset()
	req := []byte{1, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(req[1:], state.RaidKey)
	if ok, err := s.handleOnlineRaidCommand(viewer, 1359, req); err != nil || !ok {
		t.Fatalf("cmd1359 ok=%v err=%v", ok, err)
	}
	if len(batchTrade.calls) != 2 || invCounter.loads != 0 {
		t.Fatalf("cmd1359 batch_calls=%d inv_loads=%d", len(batchTrade.calls), invCounter.loads)
	}

	// 3) Missing inventory row -> failure (3-state: InventoryFound=false).
	batchTrade.rows[thirdID] = dnfrepo.InventoryItemOwner{AccountID: "dnf:99999", InventoryFound: false}
	if _, _, err := s.runtimeRaidEntryCostStatuses(viewer, state); err == nil {
		t.Fatal("expected error when member inventory is missing")
	}

	// 4) Missing character -> failure (3-state: absent map entry).
	delete(batchTrade.rows, thirdID)
	if _, _, err := s.runtimeRaidEntryCostStatuses(viewer, state); err == nil {
		t.Fatal("expected error when member character is missing")
	}
}
