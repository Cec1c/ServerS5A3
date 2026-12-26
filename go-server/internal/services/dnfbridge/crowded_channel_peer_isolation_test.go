package dnfbridge

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/platform/config"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfexpertjob "longheng.io/server/internal/modules/dnf/expertjob"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	"longheng.io/server/internal/modules/dnf/party"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnftown "longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/modules/dnf/wedding"
	"longheng.io/server/internal/platform/eventloop"
)

func TestGuildMemberProfileReleasesActorLocksDuringViewerSocketWrite(t *testing.T) {
	cases := []struct {
		name   string
		frames []currentGuildMemberProfileFrame
	}{
		{
			name:   "single_frame_mode8_priming",
			frames: []currentGuildMemberProfileFrame{{opcode: 2, class: 0, body: []byte{8, 1, 2, 3}}},
		},
		{
			name: "two_frame_mode8_and_mode3_inspect",
			frames: []currentGuildMemberProfileFrame{
				{opcode: 2, class: 0, body: []byte{8, 1, 2, 3}},
				{opcode: 2, class: 0, body: []byte{3, 4, 5, 6}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := guildMemberProfileFixture(t)
			left, right := net.Pipe()
			defer left.Close()
			defer right.Close()

			conn := &crossSceneProfileObservedConn{Conn: left, writing: make(chan struct{})}
			f.target.conn = conn

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			a, err := f.service.loadCurrentGuildMemberProfileAccess(ctx, f.target, currentGuildMemberProfileRequest{
				channel:   11,
				character: 17,
				directory: 1,
			})
			if err != nil {
				t.Fatal(err)
			}

			done := make(chan error, 1)
			go func() {
				done <- f.service.sendCurrentGuildMemberProfileFrames(ctx, a, f.actor.crossSceneAppearanceRevision, tc.frames)
			}()

			select {
			case <-conn.writing:
			case <-time.After(time.Second):
				t.Fatal("viewer write did not reach socket")
			}

			// Viewer's own wireMu must remain held across the socket write so no
			// unrelated upper frame interleaves on the viewer stream.
			if f.target.wireMu.TryLock() {
				f.target.wireMu.Unlock()
				t.Fatal("viewer.wireMu was unexpectedly released during active socket write")
			}

			// 1. actor.crossSceneAppearanceMu must already be released.
			if !f.actor.crossSceneAppearanceMu.TryLock() {
				t.Fatal("actor.crossSceneAppearanceMu remained held while viewer was blocked in socket write")
			}
			f.actor.crossSceneAppearanceMu.Unlock()

			// 2. actor's character asset reservation must already be released.
			shortCtx, shortCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer shortCancel()
			reservation, err := f.service.reserveCurrentCharacterAssets(shortCtx, a.actor, a.actorAccount)
			if err != nil {
				t.Fatalf("reserveCurrentCharacterAssets(actor) blocked while viewer was writing: %v", err)
			}
			f.service.releaseCurrentCharacterAssets(reservation)

			// 3. lockCurrentCharacterBindingMutation (op7 character switch) must not block.
			bindingDone := make(chan struct{})
			go func() {
				f.service.lockCurrentCharacterBindingMutation(a.actor.session, 0)
				f.service.mu.Unlock()
				close(bindingDone)
			}()
			select {
			case <-bindingDone:
			case <-time.After(150 * time.Millisecond):
				t.Fatal("lockCurrentCharacterBindingMutation(actor) blocked while viewer was writing")
			}

			// Drain the pipe so the viewer's write completes cleanly.
			go func() { _, _ = io.Copy(io.Discard, right) }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("sendCurrentGuildMemberProfileFrames failed after draining: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("sendCurrentGuildMemberProfileFrames did not finish after draining pipe")
			}

			if !f.target.wireMu.TryLock() {
				t.Fatal("viewer.wireMu retained after write completed")
			}
			f.target.wireMu.Unlock()
		})
	}
}

func TestGuildMemberProfilePreOccupiedViewerWireDoesNotHoldActorLocks(t *testing.T) {
	assertActorLocksFree := func(t *testing.T, f *townPartyActorHPFixture, a currentGuildMemberProfileAccess) {
		t.Helper()
		if !f.actor.crossSceneAppearanceMu.TryLock() {
			t.Fatal("actor.crossSceneAppearanceMu held while waiting for pre-occupied viewer.wireMu")
		}
		f.actor.crossSceneAppearanceMu.Unlock()

		shortCtx, shortCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer shortCancel()
		reservation, err := f.service.reserveCurrentCharacterAssets(shortCtx, a.actor, a.actorAccount)
		if err != nil {
			t.Fatalf("reserveCurrentCharacterAssets(actor) blocked while waiting for viewer.wireMu: %v", err)
		}
		f.service.releaseCurrentCharacterAssets(reservation)

		bindingDone := make(chan struct{})
		go func() {
			f.service.lockCurrentCharacterBindingMutation(a.actor.session, 0)
			f.service.mu.Unlock()
			close(bindingDone)
		}()
		select {
		case <-bindingDone:
		case <-time.After(150 * time.Millisecond):
			t.Fatal("lockCurrentCharacterBindingMutation(actor) blocked while waiting for viewer.wireMu")
		}
	}

	t.Run("delivers_after_viewer_wire_released", func(t *testing.T) {
		f, _ := guildMemberProfileFixture(t)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		a, err := f.service.loadCurrentGuildMemberProfileAccess(ctx, f.target, currentGuildMemberProfileRequest{
			channel: 11, character: 17, directory: 1,
		})
		if err != nil {
			t.Fatal(err)
		}

		f.target.wireMu.Lock()
		done := make(chan error, 1)
		go func() {
			done <- f.service.sendCurrentGuildMemberProfileFrames(ctx, a, f.actor.crossSceneAppearanceRevision, []currentGuildMemberProfileFrame{
				{opcode: 2, class: 0, body: []byte{8, 1, 2, 3}},
			})
		}()

		// Give the goroutine time to block inside s.lockGameWire(viewer, prepCtx).
		time.Sleep(25 * time.Millisecond)
		assertActorLocksFree(t, f, a)

		f.target.wireMu.Unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("sendCurrentGuildMemberProfileFrames failed after wire unlock: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("sendCurrentGuildMemberProfileFrames did not complete after wire unlock")
		}
		if f.targetConn.write.Len() == 0 {
			t.Fatal("expected profile frame after viewer.wireMu was released")
		}
	})

	t.Run("drops_if_membership_removed_while_waiting_for_viewer_wire", func(t *testing.T) {
		f, repos := guildMemberProfileFixture(t)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		a, err := f.service.loadCurrentGuildMemberProfileAccess(ctx, f.target, currentGuildMemberProfileRequest{
			channel: 11, character: 17, directory: 1,
		})
		if err != nil {
			t.Fatal(err)
		}

		f.target.wireMu.Lock()
		done := make(chan error, 1)
		go func() {
			done <- f.service.sendCurrentGuildMemberProfileFrames(ctx, a, f.actor.crossSceneAppearanceRevision, []currentGuildMemberProfileFrame{
				{opcode: 2, class: 0, body: []byte{8, 1, 2, 3}},
			})
		}()

		time.Sleep(25 * time.Millisecond)
		assertActorLocksFree(t, f, a)

		reg, err := dnfguild.Load(ctx, repos.Settings)
		if err != nil {
			t.Fatal(err)
		}
		g, _, _ := reg.GuildForCharacter("17")
		delete(g.Members, "17")
		if err := dnfguild.Save(ctx, repos.Settings, reg, f.service.gameplayNow()); err != nil {
			t.Fatal(err)
		}

		f.target.wireMu.Unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("removed member returned unexpected error: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("sendCurrentGuildMemberProfileFrames did not finish after wire unlock")
		}
		if f.targetConn.write.Len() != 0 {
			t.Fatal("removed guild member leaked profile frame after wire wait")
		}
	})
}

func syntheticExpertJobCatalogForTest(t *testing.T) (*dnfexpertjob.Catalog, *dnftown.Table, pr1MemorySource) {
	t.Helper()
	source := pr1MemorySource{
		"town/town.lst":          "38 `new_Elvengard.twn`\n",
		"town/new_Elvengard.twn": "[area]\n0 `new_Elvengard.map` `[normal]`\n[/area]\n[name]\n`Elvengard`\n",
		"map/new_Elvengard.map":  "[virtual movable area]\n0 0 1000 1000\n",
		"stackable/stackable.lst": "" +
			"1001 `recipe_enchanter.stk`\n" +
			"1002 `product_enchanter.stk`\n" +
			"1003 `card_recipe.stk`\n" +
			"1004 `monster_card.stk`\n" +
			"1005 `bead.stk`\n" +
			"1011 `recipe_alchemist.stk`\n" +
			"1012 `product_alchemist.stk`\n" +
			"1021 `recipe_doll.stk`\n" +
			"1022 `product_doll.stk`\n" +
			"2001 `mat.stk`\n",
		"equipment/equipment.lst":   "",
		"equipment/pricetable.tbl":  "[rate]\n200\n",
		"character/expertjob.etc":   "[expertjob level limit]\n1 20\n",
		"stackable/recipe_enchanter.stk": "" +
			"[stackable type]\n`[recipe]`\n" +
			"[item category]\n`expertjob recipe`\n" +
			"[need skill]\n101 1\n" +
			"[input item]\n2001 1\n" +
			"[output item]\n1002 1\n",
		"stackable/product_enchanter.stk": "" +
			"[expertjob only]\n`enchanter` 1\n" +
			"[enchanter extraction]\n1\n",
		"stackable/card_recipe.stk": "" +
			"[stackable type]\n`[recipe]`\n" +
			"[expertjob only]\n`enchanter` 1\n" +
			"[need skill]\n101 1\n" +
			"[input item]\n2001 1\n",
		"stackable/monster_card.stk": "[item category]\n`monster card`\n",
		"stackable/bead.stk":         "[stackable type]\n`[material]`\n",
		"stackable/recipe_alchemist.stk": "" +
			"[stackable type]\n`[recipe]`\n" +
			"[item category]\n`expertjob recipe`\n" +
			"[need skill]\n102 1\n" +
			"[input item]\n2001 1\n" +
			"[output item]\n1012 1\n",
		"stackable/product_alchemist.stk": "" +
			"[expertjob only]\n`alchemist` 1\n" +
			"[alchemist extraction]\n1\n",
		"stackable/recipe_doll.stk": "" +
			"[stackable type]\n`[recipe]`\n" +
			"[item category]\n`expertjob recipe`\n" +
			"[need skill]\n103 1\n" +
			"[input item]\n2001 1\n" +
			"[output item]\n1022 1\n",
		"stackable/product_doll.stk": "" +
			"[expertjob only]\n`doll_controller` 1\n" +
			"[doll_controller extraction]\n1\n",
		"stackable/mat.stk": "[stackable type]\n`[material]`\n",
		dnfexpertjob.EnchanterPVFPath: "" +
			"[expertness exp]\n10 0 0\n" +
			"[giveup cost]\n1000\n" +
			"[auto learn recipe]\n1 1001\n" +
			"[skill]\n101 1\n" +
			"[compound rate]\n1 100 1 1\n" +
			"[extract exp]\n1002 1 1\n" +
			"[items]\n0 1001 1002 1\n" +
			"[extraction result]\n1002 0 0 2001 1.0 0 0 0\n" +
			"[enchanter extraction result item]\n2001 100\n" +
			"[limit store charge]\n50000\n" +
			"[endurance initial value]\n300\n" +
			"[endurance reduce]\n1 3\n" +
			"[endurance repair cost]\n1 100\n" +
			"[rarity recipe]\n" +
			"[rarity]\n1\n[recipe]\n1003\n[expert job level]\n1\n[base result]\n1004 1005\n[/rarity]\n" +
			"[/rarity recipe]\n" +
			"[monstercard bind info]\n1 1000\n" +
			"[monstercard exp]\n1 100 100 100 100 100 0 1 1\n",
		dnfexpertjob.AlchemistPVFPath: "" +
			"[expertness exp]\n10 0 0\n" +
			"[giveup cost]\n1000\n" +
			"[auto learn recipe]\n1 1011\n" +
			"[skill]\n102 1\n" +
			"[compound rate]\n1 100 1 1\n" +
			"[extract exp]\n1012 1 1\n" +
			"[items]\n0 1011 1012 1\n" +
			"[extraction result]\n1012 0 0 2001 1.0 0 0 0\n",
		dnfexpertjob.DollControllerPVFPath: "" +
			"[expertness exp]\n10 0 0\n" +
			"[giveup cost]\n1000\n" +
			"[auto learn recipe]\n1 1021\n" +
			"[skill]\n103 1\n" +
			"[compound rate]\n1 100 1 1\n" +
			"[extract exp]\n1022 1 1\n" +
			"[items]\n0 1021 1022 1\n" +
			"[extraction result]\n1022 0 0 2001 1.0 0 0 0\n",
		dnfexpertjob.DisjointerPVFPath: "" +
			"[endurance initial value]\n300\n" +
			"[limit store charge]\n50000\n" +
			"[giveup cost]\n1000\n" +
			"[base const]\n100\n" +
			"[endurance reduce]\n1 1\n" +
			"[gain exp]\n1 1\n" +
			"[disjoint self service]\n100 2001 1\n" +
			"[disjoint result]\n1 0 0 2001 1.0 0 0 0\n" +
			"[endurance repair cost]\n1 100\n" +
			"[expertness exp]\n10 0 0\n" +
			"[upgrade cost]\n1 1000\n",
	}
	catalog, err := dnfexpertjob.Load(context.Background(), source)
	if err != nil {
		t.Fatalf("load synthetic expert job catalog: %v", err)
	}
	townTable, err := dnftown.Load(context.Background(), source, dnftown.Options{})
	if err != nil {
		t.Fatalf("load synthetic town catalog: %v", err)
	}
	return catalog, townTable, source
}

func buildExpertJobStoreCreateRequestBodyForTest(kind byte, name string, cost uint32, x, y int16) []byte {
	var w packetWriter
	w.writeByte(kind)
	w.writeRawDstr([]byte(name))
	w.writeUint32(cost)
	w.writeUint16(uint16(x))
	w.writeUint16(uint16(y))
	w.writeUint16(0xffff)
	return w.bytes()
}

type crowdedChannelTownFixture struct {
	service       *Service
	repos         dnfrepo.Group
	actor         *gameSession
	actorConn     *bufferConn
	blockedPeer   *gameSession
	blockedPipe   net.Conn
	blockedDone   chan error
	healthyPeer   *gameSession
	healthyConn   *bufferConn
	actorInfo     onlinePlayerInfo
	blockedInfo   onlinePlayerInfo
	healthyInfo   onlinePlayerInfo
}

func newCrowdedChannelTownFixture(t *testing.T) *crowdedChannelTownFixture {
	t.Helper()
	f, repos := guildMemberProfileFixture(t)
	s := f.service
	ctx := context.Background()

	// Align all three characters on channel 11, town 38, area 0.
	f.target.channel = channelcatalog.Channel{ID: 11}
	f.target.residentChannel = channelcatalog.Channel{ID: 11}
	f.target.townActorOwnerChannel = 11
	f.target.connectionTownActorOwnerChannel = 11
	f.target.townSceneReadyCharacterID = 29

	f.actor.channel = channelcatalog.Channel{ID: 11}
	f.actor.residentChannel = channelcatalog.Channel{ID: 11}
	f.actor.townActorOwnerChannel = 11
	f.actor.connectionTownActorOwnerChannel = 11
	f.actor.townSceneReadyCharacterID = 17

	// Blocked peer (char 17): unbuffered net.Pipe whose write blocks and holds wireMu.
	left, right := net.Pipe()
	observed := &crossSceneProfileObservedConn{Conn: left, writing: make(chan struct{})}
	f.actor.conn = observed

	// Healthy peer (char 31): normal bufferConn with active event loop.
	char29, _, err := repos.Character.Load(ctx, "29")
	if err != nil {
		t.Fatal(err)
	}
	char31 := dnfrepo.CloneCharacter(char29)
	char31.CharacterID = "31"
	char31.AccountID = "dnf:3"
	char31.Name = "healthy31"
	if err := repos.Character.Save(ctx, char31); err != nil {
		t.Fatal(err)
	}
	healthyConn := &bufferConn{}
	healthyPeer := &gameSession{
		conn:                            healthyConn,
		connID:                          "ch11-healthy-31",
		accountID:                       "dnf:3",
		channel:                         channelcatalog.Channel{ID: 11},
		residentChannel:                 channelcatalog.Channel{ID: 11},
		selectedCharacterID:             31,
		characterGeneration:             1,
		townSceneReadyCharacterID:       31,
		townActorOwnerChannel:           11,
		connectionTownActorOwnerChannel: 11,
	}

	actorInfo := onlinePlayerInfo{
		CharacterID: 29, AccountID: "dnf:1", Name: char29.Name,
		ChannelID: 11, TownID: 38, AreaID: 0, Session: f.target,
	}
	blockedInfo := onlinePlayerInfo{
		CharacterID: 17, AccountID: "dnf:2", Name: "blocked17",
		ChannelID: 11, TownID: 38, AreaID: 0, Session: f.actor,
	}
	healthyInfo := onlinePlayerInfo{
		CharacterID: 31, AccountID: "dnf:3", Name: "healthy31",
		ChannelID: 11, TownID: 38, AreaID: 0, Session: healthyPeer,
	}

	// Register all three sessions & start real event loops.
	startTownPeerTest(t, s, f.target, &actorInfo)
	startTownPeerTest(t, s, f.actor, &blockedInfo)
	startTownPeerTest(t, s, healthyPeer, &healthyInfo)

	// Drain initial enter co-presence traffic on actor & healthyPeer before stalling blockedPeer.
	drainTownPeerTest(t, s, f.target)
	drainTownPeerTest(t, s, healthyPeer)
	f.targetConn.write.Reset()
	healthyConn.write.Reset()

	// Stall blockedPeer inside an active TCP write holding blockedPeer.wireMu
	// (reproducing live ch=11 game-003471 stuck for 30s holding wireMu).
	blockedDone := make(chan error, 1)
	go func() {
		blockedDone <- s.sendGameUpperRawClassCodec(f.actor, uint16(dnfenum.CmdPacketNotifyUserState), []byte{1, 2, 3, 4}, 0, true)
	}()
	select {
	case <-observed.writing:
	case <-time.After(time.Second):
		t.Fatal("blockedPeer did not enter blocking socket write")
	}

	t.Cleanup(func() {
		_ = right.Close()
		_ = left.Close()
		select {
		case <-blockedDone:
		case <-time.After(time.Second):
		}
	})

	return &crowdedChannelTownFixture{
		service:     s,
		repos:       repos,
		actor:       f.target,
		actorConn:   f.targetConn,
		blockedPeer: f.actor,
		blockedPipe: right,
		blockedDone: blockedDone,
		healthyPeer: healthyPeer,
		healthyConn: healthyConn,
		actorInfo:   actorInfo,
		blockedInfo: blockedInfo,
		healthyInfo: healthyInfo,
	}
}

func TestCrowdedChannelSameAreaPeerIsolation(t *testing.T) {
	t.Run("party_departure", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		previous := alignedcmd.PartyState{
			PartyID: 77,
			UserID:  29,
			Members: []alignedcmd.PartyMemberState{
				{UserID: 29, Slot: 0, UserState: 1, HPPercent: 100, MPPercent: 100},
			},
		}

		started := time.Now()
		if err := f.service.sendRuntimePartyDeparture(f.actor, previous); err != nil {
			t.Fatalf("sendRuntimePartyDeparture failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("sendRuntimePartyDeparture blocked on stalled peer: elapsed=%v", elapsed)
		}

		drainTownPeerTest(t, f.service, f.healthyPeer)
		frames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		wantBody := f.service.buildCurrentPartyDepartureBody(29, currentClientSelectedChannel(f.healthyPeer))
		sawOp9 := false
		for _, fr := range frames {
			if fr.msgID == 9 && bytes.Equal(fr.body, wantBody) {
				sawOp9 = true
				break
			}
		}
		if !sawOp9 {
			t.Fatalf("healthy peer did not receive op9 departure frame; got msgIDs=%v", frameIDs(frames))
		}
	})

	t.Run("party_actor_projection", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		// Put actor (29) in a solo managed runtime party so membershipCurrent stays valid.
		manager := f.service.runtimePartyManagerForService()
		created := manager.Create(party.RuntimePartyMember{
			UserID:            f.actor.selectedCharacterID,
			SessionGeneration: f.actor.characterGeneration,
			State:             alignedcmd.PartyMemberState{UserID: f.actor.selectedCharacterID, UserState: 1, HPPercent: 100, MPPercent: 100},
		}, alignedcmd.PartyState{NameBytes: []byte("ch11"), MaxMembers: 4, UserState: 1})
		if !created.OK {
			t.Fatalf("create runtime party: %s", created.Reason)
		}
		state := created.Party.StateFor(f.actor.selectedCharacterID)
		storeRuntimePartyState(f.actor, state)

		started := time.Now()
		if err := f.service.broadcastCurrentPartyActorProjection(f.actor, state, "ch11_isolation"); err != nil {
			t.Fatalf("broadcastCurrentPartyActorProjection failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("broadcastCurrentPartyActorProjection blocked on stalled peer: elapsed=%v", elapsed)
		}

		drainTownPeerTest(t, f.service, f.healthyPeer)
		frames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		sawOp9 := false
		for _, fr := range frames {
			if fr.msgID == uint16(dnfenum.CmdPacketRecoverStamina) {
				sawOp9 = true
				break
			}
		}
		if !sawOp9 {
			t.Fatalf("healthy peer did not receive op9 party actor projection; got msgIDs=%v", frameIDs(frames))
		}

		// Verify concurrent character switch right after broadcast is race-free.
		if err := f.service.broadcastCurrentPartyActorProjection(f.actor, state, "ch11_race_check"); err != nil {
			t.Fatalf("second broadcastCurrentPartyActorProjection failed: %v", err)
		}
		f.service.resetGameSessionForCharacterSelect(f.actor)
		drainTownPeerTest(t, f.service, f.healthyPeer)
	})

	t.Run("area_chat", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		msg := []byte("ch11 crowded area chat")

		started := time.Now()
		if err := f.service.handleCurrentAreaChat(f.actor, 17, currentPeerChatRequest{
			MessageType: currentAreaChatMessageType,
			Message:     msg,
		}); err != nil {
			t.Fatalf("handleCurrentAreaChat failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("handleCurrentAreaChat blocked on stalled peer: elapsed=%v", elapsed)
		}

		// Speaker immediately received ACK (17) + self echo (12).
		speakerFrames := splitUpperFrames(t, f.actorConn.write.Bytes())
		if len(speakerFrames) < 2 || speakerFrames[0].msgID != 17 || speakerFrames[1].msgID != currentAreaChatNotifyOpcode {
			t.Fatalf("unexpected speaker frames: %v", frameIDs(speakerFrames))
		}

		// Healthy peer receives area chat asynchronously without waiting on blockedPeer.
		drainTownPeerTest(t, f.service, f.healthyPeer)
		peerFrames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		sawChat := false
		for _, fr := range peerFrames {
			if fr.msgID == currentAreaChatNotifyOpcode && bytes.Contains(fr.body, msg) {
				sawChat = true
				break
			}
		}
		if !sawChat {
			t.Fatalf("healthy peer did not receive area chat frame; got msgIDs=%v", frameIDs(peerFrames))
		}
	})

	t.Run("area_chat_queue_full_does_not_close_healthy_peer", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		gate := make(chan struct{})
		gateEntered := make(chan struct{})
		if err := f.service.tryPostGameSessionCharacterEvent(f.healthyPeer, "test-gate", 31, f.healthyPeer.characterGeneration, func() error {
			close(gateEntered)
			<-gate
			return nil
		}); err != nil {
			t.Fatalf("post gate event: %v", err)
		}
		<-gateEntered
		for i := 0; i < gameSessionEventQueueSize+8; i++ {
			if err := f.service.tryPostGameSessionCharacterEvent(f.healthyPeer, "test-fill", 31, f.healthyPeer.characterGeneration, func() error { return nil }); err != nil {
				if err == eventloop.ErrQueueFull {
					break
				}
				t.Fatalf("unexpected fill error: %v", err)
			}
		}
		started := time.Now()
		if err := f.service.handleCurrentAreaChat(f.actor, 17, currentPeerChatRequest{
			MessageType: currentAreaChatMessageType,
			Message:     []byte("overflow-safe"),
		}); err != nil {
			t.Fatalf("handleCurrentAreaChat failed on full peer queue: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("handleCurrentAreaChat blocked on full peer queue: %v", elapsed)
		}
		if f.healthyPeer.gameTransportContext().Err() != nil {
			t.Fatal("replaceable area chat closed healthy peer transport on transient queue-full")
		}
		close(gate)
		drainTownPeerTest(t, f.service, f.healthyPeer)
	})

	t.Run("emotion_change", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		actorIdentity, ok := f.service.boundGameSessionCharacterSnapshot(f.actor)
		if !ok {
			t.Fatal("actor not bound")
		}

		started := time.Now()
		if err := f.service.refreshCurrentEmotionActors(context.Background(), actorIdentity); err != nil {
			t.Fatalf("refreshCurrentEmotionActors failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("refreshCurrentEmotionActors blocked on stalled peer: elapsed=%v", elapsed)
		}

		drainTownPeerTest(t, f.service, f.healthyPeer)
		frames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		sawMode0 := false
		for _, fr := range frames {
			if fr.msgID == uint16(dnfenum.CmdPacketSetUDPIPPort) && len(fr.body) > 0 && fr.body[0] == 0 {
				sawMode0 = true
				break
			}
		}
		if !sawMode0 {
			t.Fatalf("healthy peer did not receive emotion mode0 frame; got msgIDs=%v", frameIDs(frames))
		}
	})

	t.Run("name_tag_refresh", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		started := time.Now()
		if err := f.service.currentSendNameTagActorRefresh(context.Background(), f.actor); err != nil {
			t.Fatalf("currentSendNameTagActorRefresh failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("currentSendNameTagActorRefresh blocked on stalled peer: elapsed=%v", elapsed)
		}

		drainTownPeerTest(t, f.service, f.healthyPeer)
		frames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		sawMode0 := false
		for _, fr := range frames {
			if fr.msgID == uint16(dnfenum.CmdPacketSetUDPIPPort) && len(fr.body) > 0 && fr.body[0] == 0 {
				sawMode0 = true
				break
			}
		}
		if !sawMode0 {
			t.Fatalf("healthy peer did not receive name-tag mode0 frame; got msgIDs=%v", frameIDs(frames))
		}
	})

	t.Run("expert_job_store_create_and_update", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		jobs, townTable, src := syntheticExpertJobCatalogForTest(t)
		f.service.expertJobCatalog = jobs
		f.service.townCatalog = townTable
		f.service.pvfItemCatalog = &pvfDungeonDropCatalog{source: src}
		storeRuntimePartyState(f.actor, alignedcmd.PartyState{})
		char29, _, err := f.repos.Character.Load(context.Background(), "29")
		if err != nil {
			t.Fatal(err)
		}
		if char29.Stats == nil {
			char29.Stats = map[string]int64{}
		}
		char29.Stats["expert_job_type"] = int64(dnfexpertjob.EnchanterType)
		char29.Stats[currentExpertJobMachineEnduranceStat] = 300
		if err := f.repos.Character.Save(context.Background(), char29); err != nil {
			t.Fatal(err)
		}

		// Go through the REAL handleCurrentExpertJobStoreCreate path (which
		// calls createCurrentExpertJobStore and passes a CLONED store pointer
		// to broadcastCurrentExpertJobStoreCreate).
		createReqV1 := buildExpertJobStoreCreateRequestBodyForTest(currentExpertJobEnchantStoreKind, "ch11-store-v1", 1000, 400, 200)
		started := time.Now()
		if err := f.service.handleCurrentExpertJobStoreCreate(f.actor, uint16(dnfenum.CmdPacketCreateExpertJobStore), createReqV1); err != nil {
			t.Fatalf("handleCurrentExpertJobStoreCreate failed: %v", err)
		}
		f.service.expertJobStoreMu.Lock()
		liveV1 := f.service.expertJobStores[29]
		clonedV1 := cloneCurrentExpertJobStore(liveV1)
		f.service.expertJobStoreMu.Unlock()
		if liveV1 == nil || liveV1.InstanceID == 0 {
			t.Fatalf("expected live store with non-zero InstanceID, got %+v", liveV1)
		}
		f.service.broadcastCurrentExpertJobStoreUpdate(clonedV1)
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("real expert job store create+update blocked on stalled peer: elapsed=%v", elapsed)
		}

		drainTownPeerTest(t, f.service, f.healthyPeer)
		frames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		var sawCreateV1, sawUpdateV1 bool
		for _, fr := range frames {
			if fr.msgID == currentExpertJobStoreCreateNotification && bytes.Contains(fr.body, []byte("ch11-store-v1")) {
				sawCreateV1 = true
			}
			if fr.msgID == currentExpertJobStoreUpdateNotification && bytes.Contains(fr.body, []byte("ch11-store-v1")) {
				sawUpdateV1 = true
			}
		}
		if !sawCreateV1 || !sawUpdateV1 {
			t.Fatalf("healthy peer missing cloned-store NOTI538/544 frames: create=%v update=%v msgIDs=%v", sawCreateV1, sawUpdateV1, frameIDs(frames))
		}

		// Close + reopen: stale queued create/update from InstanceID 1 must be
		// dropped once InstanceID 2 is active, while InstanceID 2 delivers cleanly.
		f.healthyConn.write.Reset()
		gate := make(chan struct{})
		gateEntered := make(chan struct{})
		if err := f.service.tryPostGameSessionCharacterEvent(f.healthyPeer, "test-store-gate", 31, f.healthyPeer.characterGeneration, func() error {
			close(gateEntered)
			<-gate
			return nil
		}); err != nil {
			t.Fatalf("post store gate: %v", err)
		}
		<-gateEntered

		// Queue stale v1 create + update behind the gate, then close v1 and open v2.
		f.service.broadcastCurrentExpertJobStoreCreate(clonedV1, buildCurrentExpertJobStoreCreateNotification(clonedV1), "stale_v1_create")
		f.service.broadcastCurrentExpertJobStoreUpdate(clonedV1)

		if err := f.service.handleCurrentExpertJobStoreClose(f.actor, uint16(dnfenum.CmdPacketCloseExpertJobStore), nil); err != nil {
			t.Fatalf("handleCurrentExpertJobStoreClose failed: %v", err)
		}
		createReqV2 := buildExpertJobStoreCreateRequestBodyForTest(currentExpertJobEnchantStoreKind, "ch11-store-v2", 1200, 410, 210)
		if err := f.service.handleCurrentExpertJobStoreCreate(f.actor, uint16(dnfenum.CmdPacketCreateExpertJobStore), createReqV2); err != nil {
			t.Fatalf("reopen handleCurrentExpertJobStoreCreate failed: %v", err)
		}
		f.service.expertJobStoreMu.Lock()
		liveV2 := f.service.expertJobStores[29]
		f.service.expertJobStoreMu.Unlock()
		if liveV2 == nil || liveV2.InstanceID <= liveV1.InstanceID {
			t.Fatalf("reopened store did not advance InstanceID: v1=%d v2=%+v", liveV1.InstanceID, liveV2)
		}

		close(gate)
		drainTownPeerTest(t, f.service, f.healthyPeer)
		reopenFrames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		var sawStaleV1, sawCreateV2 bool
		for _, fr := range reopenFrames {
			if (fr.msgID == currentExpertJobStoreCreateNotification || fr.msgID == currentExpertJobStoreUpdateNotification) &&
				bytes.Contains(fr.body, []byte("ch11-store-v1")) {
				sawStaleV1 = true
			}
			if fr.msgID == currentExpertJobStoreCreateNotification && bytes.Contains(fr.body, []byte("ch11-store-v2")) {
				sawCreateV2 = true
			}
		}
		if sawStaleV1 {
			t.Fatalf("stale queued v1 store create/update leaked after reopen; msgIDs=%v", frameIDs(reopenFrames))
		}
		if !sawCreateV2 {
			t.Fatalf("healthy peer did not receive reopened v2 store NOTI538; msgIDs=%v", frameIDs(reopenFrames))
		}
	})

	t.Run("wedding_peer_body", func(t *testing.T) {
		f := newCrowdedChannelTownFixture(t)
		actorIdentity, _ := f.service.boundGameSessionCharacterSnapshot(f.actor)
		body := buildCurrentWeddingPeerInfo(uint32(actorIdentity.character), 0, wedding.Single, 0, 0)
		receivers := f.service.currentWeddingPeerReceivers(actorIdentity)

		started := time.Now()
		if err := f.service.sendCurrentWeddingPeerBody(actorIdentity, body, receivers); err != nil {
			t.Fatalf("sendCurrentWeddingPeerBody failed: %v", err)
		}
		if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
			t.Fatalf("sendCurrentWeddingPeerBody blocked on stalled peer: elapsed=%v", elapsed)
		}

		drainTownPeerTest(t, f.service, f.healthyPeer)
		frames := splitUpperFrames(t, f.healthyConn.write.Bytes())
		saw1013 := false
		for _, fr := range frames {
			if fr.msgID == 1013 && bytes.Equal(fr.body, body) {
				saw1013 = true
				break
			}
		}
		if !saw1013 {
			t.Fatalf("healthy peer did not receive wedding peer NOTI 1013; got msgIDs=%v", frameIDs(frames))
		}
	})
}

func TestGuildPresencePersistMinIntervalDefaultThrottlesSecondWrite(t *testing.T) {
	t.Setenv(guildPresencePersistMinIntervalEnv, "")
	opts := optionsFromConfig(config.ServiceConfig{})
	if opts.guildPresencePersistMinInterval != defaultGuildPresencePersistMinInterval {
		t.Fatalf("default guildPresencePersistMinInterval=%v want %v", opts.guildPresencePersistMinInterval, defaultGuildPresencePersistMinInterval)
	}

	s, peers, repos, _ := guildPresenceFixture(t)
	s.options.guildPresencePersistMinInterval = opts.guildPresencePersistMinInterval
	s.options.guildPresenceRosterPush = true
	loc := time.FixedZone("UTC+8", 8*3600)
	t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, loc).UTC()
	s.gameplayTimers = &processGameplayTimeQueue{now: func() time.Time { return t0 }}

	reg, err := dnfguild.Load(context.Background(), repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	m2 := reg.Guilds[1].Members["2"]
	m2.JoinedAt = t0.Add(-24 * time.Hour)
	m2.LastOnlineAt = t0.Add(-2 * time.Hour)
	m2.RankingPresence = nil
	reg.Guilds[1].Members["2"] = m2
	if err := dnfguild.Save(context.Background(), repos.Settings, reg, t0); err != nil {
		t.Fatal(err)
	}

	counter := &countingGuildPresenceUOW{
		GuildUnitOfWork:     repos.Guild,
		GuildReadUnitOfWork: repos.Guild.(dnfrepo.GuildReadUnitOfWork),
	}
	repos.Guild = counter
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	s.markCurrentGuildMemberListRequested(peers[0], 140)
	peers[1].channel.ID = 11
	owner2 := dnfrepo.GuildOwner{CharacterID: strconv.Itoa(2), AccountID: "a2"}

	// First observation persists.
	s.persistCurrentGuildPresence(currentGuildPresenceObservation{owner: owner2, at: t0})
	if counter.withinPresenceCalls.Load() != 1 {
		t.Fatalf("first observation expected 1 write tx, got %d", counter.withinPresenceCalls.Load())
	}

	// Second observation 30s later (< 180s default) skips DB write tx while still broadcasting live presence.
	peers[0].conn.(*bufferConn).write.Reset()
	s.persistCurrentGuildPresence(currentGuildPresenceObservation{owner: owner2, at: t0.Add(30 * time.Second)})
	if counter.withinPresenceCalls.Load() != 1 {
		t.Fatalf("default 180s throttle did not skip second write tx: got %d", counter.withinPresenceCalls.Load())
	}
	if channel, elapsed := guildPresenceWireRow(t, guildReply(t, peers[0], 140), 2); channel != 11 || elapsed != 0 {
		t.Fatalf("throttled broadcast opcode=140 channel=%d elapsed=%d, want 11/0", channel, elapsed)
	}
}
