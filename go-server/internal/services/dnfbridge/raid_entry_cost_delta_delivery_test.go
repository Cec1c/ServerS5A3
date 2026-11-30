package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/platform/eventloop"
)

const raidEntryCostDeltaTestItem = 10096296

type raidEntryCostDeltaConn struct {
	syncBufferConn
	wrote chan struct{}
}

func newRaidEntryCostDeltaConn() *raidEntryCostDeltaConn {
	return &raidEntryCostDeltaConn{wrote: make(chan struct{}, 4)}
}

func (c *raidEntryCostDeltaConn) Write(data []byte) (int, error) {
	n, err := c.syncBufferConn.Write(data)
	if n > 0 {
		select {
		case c.wrote <- struct{}{}:
		default:
		}
	}
	return n, err
}

type raidEntryCostDeltaFixture struct {
	service       *Service
	leader        *gameSession
	peer          *gameSession
	leaderConn    *raidEntryCostDeltaConn
	peerConn      *raidEntryCostDeltaConn
	bystanderConn *raidEntryCostDeltaConn
	state         runtimeRaidState
}

func newRaidEntryCostDeltaFixture(t testing.TB, leaderSlots, peerSlots map[string]dnfrepo.ItemStack) *raidEntryCostDeltaFixture {
	t.Helper()
	repos := dnfrepomemory.NewMemoryGroup()
	ctx := context.Background()
	for id, account := range map[string]string{"19": "account-a", "20": "account-b", "30": "account-c"} {
		if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: id, AccountID: account}); err != nil {
			t.Fatal(err)
		}
	}
	for id, slots := range map[string]map[string]dnfrepo.ItemStack{"19": leaderSlots, "20": peerSlots} {
		if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{CharacterID: id, Slots: slots}); err != nil {
			t.Fatal(err)
		}
	}
	leaderConn := newRaidEntryCostDeltaConn()
	peerConn := newRaidEntryCostDeltaConn()
	bystanderConn := newRaidEntryCostDeltaConn()
	leader := &gameSession{conn: leaderConn, accountID: "account-a", channel: channelcatalog.Channel{ID: 23, Type: dnfenum.RaidChannelType}}
	peer := &gameSession{conn: peerConn, accountID: "account-b", channel: leader.channel}
	bystander := &gameSession{conn: bystanderConn, accountID: "account-c", channel: leader.channel}
	service := &Service{
		options: options{
			currentClientVersion: "official-24.9",
			gameUpperHeader:      gameUpperHeaderChannel13,
			gameUpperBodyCodec:   gameUpperBodyCodecPlain,
		},
		repositoryProvider: func() (dnfrepo.Group, bool) { return repos, true },
	}
	service.bindGameSessionCharacter(leader, 19)
	service.bindGameSessionCharacter(peer, 20)
	service.bindGameSessionCharacter(bystander, 30)
	state := runtimeRaidState{RaidKey: 23<<16 | 99, LeaderID: 19, Members: []runtimeRaidMemberState{{CharID: 19}, {CharID: 20}}}
	return &raidEntryCostDeltaFixture{
		service:       service,
		leader:        leader,
		peer:          peer,
		leaderConn:    leaderConn,
		peerConn:      peerConn,
		bystanderConn: bystanderConn,
		state:         state,
	}
}

func TestRaidEntryCostInventoryChangesAreMemberScopedAndInlineWithoutLoop(t *testing.T) {
	f := newRaidEntryCostDeltaFixture(t,
		map[string]dnfrepo.ItemStack{},
		map[string]dnfrepo.ItemStack{"0:12": {ItemID: raidEntryCostDeltaTestItem, Count: 2}},
	)
	changes := raidEntryCostChanges{
		19: {{ListType: 0, SlotIndex: 41}},
		20: {{ListType: 0, SlotIndex: 12}},
	}

	f.service.postRuntimeRaidEntryCostInventoryChanges(f.leader, f.state, changes)

	// The leader's ticket slot was removed by the committed debit. Keep the
	// established op14 deletion marker rather than turning it into a live row.
	assertRaidEntryCostDeltaPacket(t, f.leader, 41, math.MaxUint32, 0)
	assertRaidEntryCostDeltaPacket(t, f.peer, 12, raidEntryCostDeltaTestItem, 2)
	if f.leader.events != nil || f.peer.events != nil {
		t.Fatal("fixture unexpectedly installed an event loop")
	}
	if f.leader.selectedItemListRefreshSent || f.peer.selectedItemListRefreshSent {
		t.Fatal("entry-cost delta unexpectedly used a full container refresh")
	}
	if got := len(f.bystanderConn.take()); got != 0 {
		t.Fatalf("non-member received %d entry-cost bytes", got)
	}
}

func TestRaidEntryCostInventoryFanoutUsesRecipientLoopAndRetriesFullQueue(t *testing.T) {
	tests := []struct {
		name           string
		fillQueue      bool
		changeIdentity bool
		wantDelivery   bool
	}{
		{name: "held_loop_delivers_scoped_delta", wantDelivery: true},
		{name: "held_loop_rejects_changed_generation", changeIdentity: true},
		{name: "full_queue_retries_until_delivery", fillQueue: true, wantDelivery: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newRaidEntryCostDeltaFixture(t,
				map[string]dnfrepo.ItemStack{},
				map[string]dnfrepo.ItemStack{"0:12": {ItemID: raidEntryCostDeltaTestItem, Count: 2}},
			)
			ctx, cancel := context.WithCancel(context.Background())
			f.peer.ctx = ctx
			if err := f.service.startGameSessionEvents(ctx, f.peer); err != nil {
				cancel()
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cancel()
				stopTestGameSessionEvents(t, f.service, f.peer)
			})

			entered := make(chan struct{})
			releaseCh := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseCh) }) }
			t.Cleanup(release)
			holdDone := make(chan error, 1)
			go func() {
				holdDone <- f.service.callGameSession(ctx, f.peer, "raid-entry-cost-hold", func() error {
					close(entered)
					<-releaseCh
					if test.changeIdentity {
						f.service.mu.Lock()
						advanceGameSessionCharacterGeneration(f.peer)
						f.service.mu.Unlock()
					}
					return nil
				})
			}()
			waitTestSignal(t, entered, "recipient event loop was not held")

			if test.fillQueue {
				for i := 0; i < gameSessionEventQueueSize; i++ {
					if err := f.service.tryPostGameSessionCharacterEvent(f.peer, "raid-entry-cost-filler", f.peer.selectedCharacterID, f.peer.characterGeneration, func() error { return nil }); err != nil {
						t.Fatalf("fill recipient queue %d/%d: %v", i+1, gameSessionEventQueueSize, err)
					}
				}
				if got := f.peer.events.loop.QueueLengths().Medium; got != gameSessionEventQueueSize {
					t.Fatalf("recipient medium queue=%d want=%d", got, gameSessionEventQueueSize)
				}
				if err := f.service.tryPostGameSessionCharacterEvent(f.peer, "raid-entry-cost-overflow-probe", f.peer.selectedCharacterID, f.peer.characterGeneration, func() error { return nil }); !errors.Is(err, eventloop.ErrQueueFull) {
					t.Fatalf("recipient queue overflow error=%v, want %v", err, eventloop.ErrQueueFull)
				}
			}

			changes := raidEntryCostChanges{20: {{ListType: 0, SlotIndex: 12}}}
			fanoutDone := make(chan struct{})
			go func() {
				f.service.postRuntimeRaidEntryCostInventoryChanges(f.leader, f.state, changes)
				close(fanoutDone)
			}()
			select {
			case <-fanoutDone:
			case <-time.After(time.Second):
				t.Fatal("entry-cost fanout waited for the held recipient loop")
			}
			if len(f.peerConn.take()) != 0 {
				t.Fatal("recipient received entry-cost wire before its loop was released")
			}
			if len(f.leaderConn.take()) != 0 {
				t.Fatal("leader received another member's entry-cost delta")
			}

			release()
			if err := <-holdDone; err != nil {
				t.Fatal(err)
			}
			if test.wantDelivery {
				select {
				case <-f.peerConn.wrote:
				case <-time.After(3 * time.Second):
					t.Fatal("entry-cost delta was not delivered after the recipient queue recovered")
				}
			}
			if err := f.service.callGameSession(ctx, f.peer, "raid-entry-cost-drain", func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			if test.wantDelivery {
				assertRaidEntryCostDeltaPacket(t, f.peer, 12, raidEntryCostDeltaTestItem, 2)
			} else if wire := f.peerConn.take(); len(wire) != 0 {
				t.Fatalf("stale generation received the deferred entry-cost delta: generation=%d wire=%x", f.peer.characterGeneration, wire)
			}
			if f.peer.selectedItemListRefreshSent {
				t.Fatal("entry-cost loop delivery used a full container refresh")
			}
			if len(f.leaderConn.take()) != 0 || len(f.bystanderConn.take()) != 0 {
				t.Fatal("entry-cost delta escaped its owning member")
			}
		})
	}
}

func assertRaidEntryCostDeltaPacket(t *testing.T, session *gameSession, slot int16, itemID, count uint32) {
	t.Helper()
	conn := session.conn.(*raidEntryCostDeltaConn)
	packets := splitAllGameServerUpperPackets(t, conn.take())
	if len(packets) != 1 {
		t.Fatalf("member %d packets=%+v, want one scoped refresh", session.selectedCharacterID, packets)
	}
	packet := packets[0]
	if packet.Header.MsgID != uint16(dnfenum.CmdPacketWalkoutPartyMember) || packet.Header.Classification != 0 || len(packet.Body) != 3+currentItemListEntryWireSize {
		t.Fatalf("member %d packet=%+v body=%x", session.selectedCharacterID, packet.Header, packet.Body)
	}
	if packet.Body[0] != 0 || binary.LittleEndian.Uint16(packet.Body[1:3]) != 1 || int16(binary.LittleEndian.Uint16(packet.Body[3:5])) != slot || binary.LittleEndian.Uint32(packet.Body[5:9]) != itemID || binary.LittleEndian.Uint32(packet.Body[9:13]) != count {
		t.Fatalf("member %d delta body=%x want list=0 slot=%d item=%d count=%d", session.selectedCharacterID, packet.Body, slot, itemID, count)
	}
}

// Compare the old and new post-commit send paths on the same persisted bag.
func BenchmarkRaidEntryCostRefresh(b *testing.B) {
	for _, full := range []bool{true, false} {
		name := "one_slot"
		if full {
			name = "all_containers"
		}
		b.Run(name, func(b *testing.B) {
			f := newRaidEntryCostDeltaFixture(b, map[string]dnfrepo.ItemStack{"0:41": {ItemID: raidEntryCostDeltaTestItem, Count: 2}}, nil)
			slots := []alignedcmd.ItemSlotRefresh{{ListType: 0, SlotIndex: 41}}
			var total int64
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if full {
					err = f.service.sendSelectedCurrentContainerListsRefresh(f.leader, "raid_entry_cost_after_commit")
				} else {
					err = f.service.sendSelectedIncrementalItemSlotRefreshes(f.leader, "raid_entry_cost_after_commit", slots)
				}
				if err != nil {
					b.Fatal(err)
				}
				total += int64(len(f.leaderConn.take()))
			}
			b.ReportMetric(float64(total)/float64(b.N), "wire-B/op")
		})
	}
}
