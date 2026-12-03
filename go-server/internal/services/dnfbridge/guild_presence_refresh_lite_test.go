package dnfbridge

import (
	"context"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/platform/config"
)

func TestGuildPresenceLiteInitialTownLoadingProtectsSeriaEntry(t *testing.T) {
	s, peers, repos := guildRosterLargeFixture(t, 1)
	p := peers[0]
	conn := p.conn.(*bufferConn)

	identities := &guildRosterCountCharacter{CharacterRepository: repos.Character}
	narrow := &guildRosterDisplayCharacters{}
	repos.Character = identities
	repos.Guild = &guildRosterReadUOW{
		GuildUnitOfWork:     repos.Guild,
		GuildReadUnitOfWork: repos.Guild.(dnfrepo.GuildReadUnitOfWork),
		characters:          narrow,
	}
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.ctx = ctx
	if err := s.startGameSessionEvents(ctx, p); err != nil {
		t.Fatal(err)
	}
	defer stopTestGameSessionEvents(t, s, p)

	// Simulate post-SelectCharacter (op4) before Seria's Room op24 transition commits.
	if err := s.callGameSession(ctx, p, "arm-initial-town", func() error {
		s.armCurrentInitialTownRoute(p, p.selectedCharacterID)
		p.townMu.Lock()
		p.townSceneReadyCharacterID = 0
		p.townMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !sessionInitialTownLoading(p, p.selectedCharacterID) {
		t.Fatal("expected sessionInitialTownLoading=true while armed before op24")
	}

	// 1. Login-auto pre-Seria op140 MUST still reply cleanly so the client never stalls,
	//    but MUST NOT arm memberListRequested.
	if err := s.callGameSession(ctx, p, "pre-seria-auto-op140", func() error {
		conn.write.Reset()
		return s.handleCurrentGuildMemberListForOpcode(p, uint16(dnfenum.CmdPacketGuildAllMemberList))
	}); err != nil {
		t.Fatal(err)
	}
	if body := guildReply(t, p, uint16(dnfenum.CmdPacketGuildAllMemberList)); len(body) == 0 || body[0] != 1 {
		t.Fatalf("pre-Seria login-auto op140 did not return roster cleanly: %x", body)
	}
	if s.isCurrentGuildMemberListActive(p) {
		t.Fatal("pre-Seria login-auto op140 unexpectedly armed memberListRequested")
	}

	// 2. Background guild-presence-refresh events during initial town loading MUST defer
	//    immediately with zero DB reads and zero socket writes.
	if err := s.callGameSession(ctx, p, "reset-before-deferred-presence", func() error {
		conn.write.Reset()
		narrow.queries = 0
		narrow.ids = nil
		identities.loads.Store(0)
		identities.identities.Store(0)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	deferredBefore := s.performance.guildRoster[guildRefreshDeferred].Load()
	bound, ok := s.boundGameSessionCharacterSnapshot(p)
	if !ok {
		t.Fatal("missing bound snapshot")
	}
	for i := 0; i < 10; i++ {
		s.requestCurrentGuildPresenceRefresh(bound, 1, &guildPresenceReadCache{})
	}
	if err := s.callGameSession(ctx, p, "drain-deferred-presence", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := conn.write.Len(); got != 0 {
		t.Fatalf("background guild-presence-refresh wrote %d bytes during initial town loading", got)
	}
	if identities.loads.Load() != 0 || identities.identities.Load() != 0 || narrow.queries != 0 {
		t.Fatalf("deferred initial-town presence still queried storage: loads=%d identities=%d roster=%d",
			identities.loads.Load(), identities.identities.Load(), narrow.queries)
	}
	if got := s.performance.guildRoster[guildRefreshDeferred].Load(); got <= deferredBefore {
		t.Fatalf("expected guildRefreshDeferred to increment during initial town loading: before=%d after=%d",
			deferredBefore, got)
	}
	p.guild.mu.Lock()
	remaining := p.guild.presenceRefresh
	p.guild.mu.Unlock()
	if remaining != nil || !p.events.active.Load() {
		t.Fatal("deferred initial-town presence retained token or stopped session events")
	}

	// 3. Once op24 commits (transition sent + town scene ready), explicit guild open
	//    arms memberListRequested and background presence refresh resumes with lightweight op70.
	if err := s.callGameSession(ctx, p, "commit-initial-town-op24", func() error {
		p.townMu.Lock()
		p.initialTownRouteStage = currentInitialTownRoutePlayerStateSent
		p.townSceneReadyCharacterID = p.selectedCharacterID
		p.townMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if sessionInitialTownLoading(p, p.selectedCharacterID) {
		t.Fatal("expected sessionInitialTownLoading=false after op24 transition sent")
	}

	if err := s.callGameSession(ctx, p, "post-seria-explicit-op140", func() error {
		conn.write.Reset()
		return s.handleCurrentGuildMemberListForOpcode(p, uint16(dnfenum.CmdPacketGuildAllMemberList))
	}); err != nil {
		t.Fatal(err)
	}
	if !s.isCurrentGuildMemberListActive(p) {
		t.Fatal("post-Seria explicit op140 did not arm memberListRequested")
	}

	// Presence refresh now runs and sends lightweight op70 (not full op140).
	if err := s.callGameSession(ctx, p, "reset-post-seria-presence", func() error {
		conn.write.Reset()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.requestCurrentGuildPresenceRefresh(bound, 1, &guildPresenceReadCache{})
	if err := s.callGameSession(ctx, p, "drain-post-seria-presence", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	postIDs := collectUpperMsgIDs(t, conn.write.Bytes())
	if countGuildOpcodePackets(t, conn.write.Bytes(), 70) != 1 {
		t.Fatalf("post-Seria presence refresh expected 1 lightweight op70, got msgIDs=%v", postIDs)
	}
	if countGuildOpcodePackets(t, conn.write.Bytes(), uint16(dnfenum.CmdPacketGuildAllMemberList)) != 0 {
		t.Fatalf("post-Seria default presence refresh unexpectedly pushed op140: %v", postIDs)
	}

	// 4. Concurrent route-stage transition + presence/client-list race check under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			p.townMu.Lock()
			if i%2 == 0 {
				p.initialTownRouteCharacterID = p.selectedCharacterID
				p.initialTownRouteStage = currentInitialTownRouteArmed
			} else {
				p.initialTownRouteStage = currentInitialTownRoutePlayerStateSent
			}
			p.townMu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_ = sessionInitialTownLoading(p, p.selectedCharacterID)
			s.requestCurrentGuildPresenceRefresh(bound, 1, &guildPresenceReadCache{})
		}
	}()
	wg.Wait()
	if err := s.callGameSession(ctx, p, "drain-race-check", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestGuildPresenceLiteDefaultsToOp70OnlyAndPreservesMembershipAndOptIn(t *testing.T) {
	// 1. Default env parsing and 2s coalesce window default.
	if defaultGuildPresenceCoalesceWindow != 2*time.Second {
		t.Fatalf("defaultGuildPresenceCoalesceWindow=%v want 2s", defaultGuildPresenceCoalesceWindow)
	}
	t.Setenv(guildPresenceCoalesceWindowEnv, "")
	t.Setenv(guildPresenceRosterPushEnv, "")
	defaultOpts := optionsFromConfig(config.ServiceConfig{})
	if defaultOpts.guildPresenceCoalesceWindow != 2*time.Second {
		t.Fatalf("default guildPresenceCoalesceWindow=%v want 2s", defaultOpts.guildPresenceCoalesceWindow)
	}
	if defaultOpts.guildPresenceRosterPush {
		t.Fatal("default guildPresenceRosterPush must be false")
	}
	for _, offVal := range []string{"0", "off", "false", "no", "invalid"} {
		t.Setenv(guildPresenceRosterPushEnv, offVal)
		if optionsFromConfig(config.ServiceConfig{}).guildPresenceRosterPush {
			t.Fatalf("value %q must keep guildPresenceRosterPush=false", offVal)
		}
	}
	for _, onVal := range []string{"1", "on", "true", "yes", "TRUE", " On "} {
		t.Setenv(guildPresenceRosterPushEnv, onVal)
		if !optionsFromConfig(config.ServiceConfig{}).guildPresenceRosterPush {
			t.Fatalf("value %q must enable guildPresenceRosterPush=true", onVal)
		}
	}
	t.Setenv(guildPresenceRosterPushEnv, "")

	// 2. Build a 190-member guild with an active guild benefit (type=5 -> buff 169)
	//    so full management projection WOULD emit op487, whereas lightweight op70-only
	//    MUST NOT emit op487/op488 or hydrate all 190 members.
	s, peers, repos := guildRosterLargeFixture(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reg, err := dnfguild.Load(ctx, repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Guilds[1].Benefits == nil {
		reg.Guilds[1].Benefits = map[byte]dnfguild.Benefit{}
	}
	reg.Guilds[1].Benefits[5] = dnfguild.Benefit{
		Type:  5,
		Value: 169,
	}
	if err := dnfguild.Save(ctx, repos.Settings, reg, s.gameplayNow()); err != nil {
		t.Fatal(err)
	}

	characters := &guildRosterDisplayCharacters{}
	repos.Guild = &guildRosterReadUOW{
		GuildUnitOfWork:     repos.Guild,
		GuildReadUnitOfWork: repos.Guild.(dnfrepo.GuildReadUnitOfWork),
		characters:          characters,
	}
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	viewer := peers[0]
	conn := viewer.conn.(*bufferConn)
	viewer.ctx = ctx
	if err := s.startGameSessionEvents(ctx, viewer); err != nil {
		t.Fatal(err)
	}
	defer stopTestGameSessionEvents(t, s, viewer)

	// Explicitly open the guild window in town so memberListRequested is active
	// (and prove the active benefit indeed emits op487 on full town projection).
	if err := s.callGameSession(ctx, viewer, "open-guild-window", func() error {
		conn.write.Reset()
		return s.handleCurrentGuildMemberListForOpcode(viewer, uint16(dnfenum.CmdPacketGuildAllMemberList))
	}); err != nil {
		t.Fatal(err)
	}
	if !s.isCurrentGuildMemberListActive(viewer) {
		t.Fatal("town op140 did not arm memberListRequested")
	}
	if got := countGuildOpcodePackets(t, conn.write.Bytes(), 487); got != 1 {
		t.Fatalf("explicit town op140 should project active guild benefit op487 once, got %d", got)
	}

	// Default mode (guildPresenceRosterPush=false): pure presence refresh sends ONLY op70
	// (0 op140, 0 op487/op488, 0 full 190-member hydration).
	if err := s.callGameSession(ctx, viewer, "reset-default-presence", func() error {
		conn.write.Reset()
		characters.queries = 0
		characters.ids = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	bound, ok := s.boundGameSessionCharacterSnapshot(viewer)
	if !ok {
		t.Fatal("missing bound snapshot")
	}
	s.requestCurrentGuildPresenceRefresh(bound, 1, &guildPresenceReadCache{})
	if err := s.callGameSession(ctx, viewer, "drain-default-presence", func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	raw := conn.write.Bytes()
	ids := collectUpperMsgIDs(t, raw)
	if got := countGuildOpcodePackets(t, raw, 70); got != 1 {
		t.Fatalf("default presence refresh expected 1 op70 frame, got %d in %v", got, ids)
	}
	for _, forbidden := range []uint16{
		uint16(dnfenum.CmdPacketGuildAllMemberList),
		uint16(dnfenum.CmdPacketGuildAllMemberListNext),
		487,
		488,
		127,
		currentGuildMembershipNotificationMsgID,
	} {
		if got := countGuildOpcodePackets(t, raw, forbidden); got != 0 {
			t.Fatalf("default presence refresh unexpectedly emitted opcode %d (%d times) in %v", forbidden, got, ids)
		}
	}
	if characters.queries != 1 || len(characters.ids) != 1 || len(characters.ids[0]) != 1 || characters.ids[0][0] != "1" {
		t.Fatalf("default presence refresh should load only requester identity (no full 190-row hydration), got batches=%v", characters.ids)
	}

	// Real membership mutations (broadcastCurrentGuildMembers) STILL push full op140 to active viewers.
	if err := s.callGameSession(ctx, viewer, "reset-membership-broadcast", func() error {
		conn.write.Reset()
		characters.queries = 0
		characters.ids = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.broadcastCurrentGuildMembers(reg.Guilds[1], 2)
	if err := s.callGameSession(ctx, viewer, "drain-membership-broadcast", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := countGuildOpcodePackets(t, conn.write.Bytes(), uint16(dnfenum.CmdPacketGuildAllMemberList)); got == 0 {
		t.Fatalf("real membership broadcast did not deliver op140 to active viewer: msgIDs=%v", collectUpperMsgIDs(t, conn.write.Bytes()))
	}

	// Opt-in guildPresenceRosterPush=true preserves legacy full-roster presence push.
	s.options.guildPresenceRosterPush = true
	if err := s.callGameSession(ctx, viewer, "reset-optin-presence", func() error {
		conn.write.Reset()
		characters.queries = 0
		characters.ids = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.requestCurrentGuildPresenceRefresh(bound, 1, &guildPresenceReadCache{})
	if err := s.callGameSession(ctx, viewer, "drain-optin-presence", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	optInRaw := conn.write.Bytes()
	if got := countGuildOpcodePackets(t, optInRaw, uint16(dnfenum.CmdPacketGuildAllMemberList)); got == 0 {
		t.Fatalf("opt-in guildPresenceRosterPush=true did not emit op140: msgIDs=%v", collectUpperMsgIDs(t, optInRaw))
	}
	if len(characters.ids) == 0 || len(characters.ids[0]) != 190 {
		t.Fatalf("opt-in guildPresenceRosterPush=true expected full 190-member hydration, got batches=%d firstLen=%d",
			len(characters.ids), func() int {
				if len(characters.ids) == 0 {
					return 0
				}
				return len(characters.ids[0])
			}())
	}
}
