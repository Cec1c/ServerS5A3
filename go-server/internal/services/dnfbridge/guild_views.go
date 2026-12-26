package dnfbridge

import (
	"context"
	"errors"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func (s *Service) currentGuildForSelectedCharacter(session *gameSession) (*dnfguild.Guild, error) {
	membership, owner, err := s.currentGuildMembershipForSelectedCharacter(session)
	if err != nil || membership == nil {
		return nil, err
	}
	return membership.RosterProjection(owner)
}

// Check the selected character even on a grade packet cache hit.
func (s *Service) currentGuildMembershipForSelectedCharacter(session *gameSession) (*dnfguild.GuildReadMembership, dnfrepo.GuildOwner, error) {
	var owner dnfrepo.GuildOwner
	if session == nil || session.selectedCharacterID == 0 {
		return nil, owner, nil
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil {
		return nil, owner, dnfguild.ErrRepositoryUnavailable
	}
	started := s.performanceStart()
	membership, member, err := dnfguild.ReadGuildMembership(ctx, repos.Settings, strconv.Itoa(int(session.selectedCharacterID)))
	if err != nil || !member {
		s.performanceEnd(perfGuildRegistryRead, started, err)
		return nil, owner, err
	}
	character, err := s.currentGuildOwnedSelectedIdentity(session)
	s.performanceEnd(perfGuildRegistryRead, started, err)
	if err != nil {
		return nil, owner, err
	}
	return membership, dnfrepo.GuildOwner{CharacterID: character.CharacterID, AccountID: character.AccountID}, nil
}

func currentGuildMemberChannelByte(channel int) byte {
	if channel > 0 && channel < 255 {
		return byte(channel)
	}
	return currentGuildMemberUnrepresentedChannel
}

func (s *Service) currentGuildOnlineChannels(g *dnfguild.Guild, requester *gameSession) map[string]byte {
	if g == nil || len(g.Members) == 0 {
		return nil
	}
	online := make(map[string]byte, len(g.Members))
	for id, m := range g.Members {
		if channel, ok := s.currentGuildOnlineMemberChannel(id, m); ok {
			online[id] = channel
		}
	}
	return online
}
func (s *Service) currentGuildOnlineCount(g *dnfguild.Guild, requester *gameSession) int {
	if g == nil {
		return 0
	}
	count := 0
	for id, m := range g.Members {
		if _, ok := s.currentGuildOnlineMemberChannel(id, m); ok {
			count++
		}
	}
	return count
}
func (s *Service) currentGuildOnlineMemberChannel(id string, m dnfguild.Member) (byte, bool) {
	numericID, err := strconv.ParseUint(id, 10, 16)
	if err != nil || numericID == 0 {
		return 0, false
	}
	peer, ok := s.onlineGameSessionCharacterSnapshot(uint16(numericID))
	if ok && peer.session.conn != nil && s.accountIDForSession(peer.session) == m.AccountID && s.boundGameSessionCharacterCurrent(peer) {
		return currentGuildMemberChannelByte(peer.session.channel.ID), true
	}
	return 0, false
}

// The caller must already own the selected town-scene lock. Do not call the
// scene readiness helper here: login invokes this after committing its actor.
func (s *Service) writeCurrentGuildManagementState(session *gameSession, g *dnfguild.Guild) error {
	return s.writeCurrentGuildManagementProjection(session, g, true)
}

func (s *Service) writeCurrentGuildManagementProjection(session *gameSession, g *dnfguild.Guild, notifyMembership bool) error {
	return s.writeCurrentGuildManagementProjectionWithOnline(session, g, s.currentGuildOnlineCount(g, session), s.gameplayNow(), notifyMembership)
}

type guildManagementCounts struct {
	guildID         uint32
	members, online int
}

// Record only delivered NOTI70 snapshots. Explicit queries and structural
// updates always send, even when the counts equal a previous presence update.
// Never hold guild.mu across a socket write.
func (s *Service) sendCurrentGuildManagementCounts(session *gameSession, g *dnfguild.Guild, online int, at time.Time, grade byte, presenceOnly bool) error {
	counts := guildManagementCounts{g.ID, len(g.Members), online}
	if presenceOnly && counts.members > largeGuildMemberThreshold {
		session.guild.mu.Lock()
		duplicate := session.guild.lastManagement == counts
		session.guild.mu.Unlock()
		if duplicate {
			return nil
		}
	}
	if err := s.sendGameUpperRawClass(session, 70, buildCurrentGuildManagementBody(g, online, at, grade), 0); err != nil {
		return err
	}
	session.guild.mu.Lock()
	session.guild.lastManagement = counts
	session.guild.mu.Unlock()
	return nil
}

var (
	testBeforeGuildManagementProjectionHook      func(*gameSession)
	testBeforeGuildManagementProjectionAdmitHook func(*gameSession)
)

func (s *Service) writeCurrentGuildManagementProjectionWithOnline(session *gameSession, g *dnfguild.Guild, onlineCount int, sampledAt time.Time, notifyMembership bool) error {
	if session.channelExitAcknowledged {
		return nil
	}
	grade := byte(100)
	if g != nil {
		if m, ok := g.Members[strconv.Itoa(int(session.selectedCharacterID))]; ok && m.AccountID == s.accountIDForSession(session) {
			grade = m.Grade
		} else {
			g = nil
		}
	}
	if g != nil {
		if err := s.sendCurrentGuildManagementCounts(session, g, onlineCount, sampledAt, grade, false); err != nil {
			return err
		}
	}
	if sessionInDungeonNonBlocking(session) {
		return nil
	}
	if notifyMembership {
		if err := s.sendGameUpperRawClass(session, 127, []byte{grade}, 0); err != nil {
			return err
		}
		if err := s.sendGameUpperRawClass(session, currentGuildMembershipNotificationMsgID, buildCurrentGuildMembershipNotificationBody(g), 0); err != nil {
			return err
		}
		if err := s.writeCurrentGuildDungeonSnapshot(session); err != nil {
			return err
		}
		s.projectOptionalGuildEssenceSnapshot(session)
	}
	return s.writeCurrentGuildBuffProjection(session, g, false)
}

// A peer may be transitioning while another member sends a refresh. Skipping
// that optional projection avoids a cross-session town-lock inversion; the
// peer's own scene commit or next member-list request restores current state.
func (s *Service) sendCurrentGuildManagementState(session *gameSession, g *dnfguild.Guild) error {
	return s.sendCurrentGuildManagementProjection(session, g, true)
}

// A roster query also runs when opening the hongbao tab. Keep its model and
// buff refresh, without replaying login/membership-change notifications.
func (s *Service) sendCurrentGuildManagementProjection(session *gameSession, g *dnfguild.Guild, notifyMembership bool) error {
	return s.sendCurrentGuildManagementProjectionWithOnline(session, g, s.currentGuildOnlineCount(g, session), s.gameplayNow(), notifyMembership)
}

func (s *Service) sendCurrentGuildManagementProjectionWithOnline(session *gameSession, g *dnfguild.Guild, onlineCount int, sampledAt time.Time, notifyMembership bool) error {
	if testBeforeGuildManagementProjectionAdmitHook != nil {
		testBeforeGuildManagementProjectionAdmitHook(session)
	}
	if session == nil || !session.townMu.TryLock() {
		return nil
	}
	defer session.townMu.Unlock()
	if session.townSceneReadyCharacterID != session.selectedCharacterID || session.selectedCharacterID == 0 {
		return nil
	}
	if sessionInDungeonNonBlocking(session) {
		if !notifyMembership && g != nil {
			return s.writeCurrentGuildManagementModelOnlyLocked(session, g, onlineCount, sampledAt, false)
		}
		return nil
	}
	return s.writeCurrentGuildManagementProjectionWithOnline(session, g, onlineCount, sampledAt, notifyMembership)
}

// writeCurrentGuildManagementModelOnlyLocked writes only NOTI70 while the
// caller already holds session.townMu. Safe during active dungeon combat.
func (s *Service) writeCurrentGuildManagementModelOnlyLocked(session *gameSession, g *dnfguild.Guild, onlineCount int, sampledAt time.Time, presenceOnly bool) error {
	if session == nil || g == nil || session.channelExitAcknowledged || session.townSceneReadyCharacterID != session.selectedCharacterID || session.selectedCharacterID == 0 {
		return nil
	}
	m, ok := g.Members[strconv.Itoa(int(session.selectedCharacterID))]
	if !ok || m.AccountID != s.accountIDForSession(session) {
		return nil
	}
	return s.sendCurrentGuildManagementCounts(session, g, onlineCount, sampledAt, m.Grade, presenceOnly)
}

// sendCurrentGuildManagementModelOnlyWithOnline sends only NOTI70 (guild UI
// model metadata: notice, online count, mileage, benefits list) without
// triggering actor buff rebuilds (op487/op488), expiry timer mutations, or
// login/membership notifications. Safe during active dungeon combat.
func (s *Service) sendCurrentGuildManagementModelOnlyWithOnline(session *gameSession, g *dnfguild.Guild, onlineCount int, sampledAt time.Time, presenceOnly bool) error {
	if session == nil || g == nil || !session.townMu.TryLock() {
		return nil
	}
	defer session.townMu.Unlock()
	return s.writeCurrentGuildManagementModelOnlyLocked(session, g, onlineCount, sampledAt, presenceOnly)
}

func (s *Service) refreshCurrentGuildMembership(ctx context.Context, session *gameSession, g *dnfguild.Guild) error {
	if err := s.currentSendNameTagActorRefresh(ctx, session); err != nil {
		return err
	}
	if err := s.sendCurrentGuildManagementState(session, g); err != nil {
		return err
	}
	return s.sendCurrentGuildAccountProjection(ctx, session)
}

func (s *Service) sendCurrentInitialTownGuildStateProjectionLocked(session *gameSession, source string) error {
	if repos, ok := s.repositoryGroup(); !ok || repos.Settings == nil || repos.Character == nil {
		return nil
	}
	if session.channelExitAcknowledged || !session.initialTownLegacySceneReadyAccepted || session.initialTownGuildStateProjectionSent || session.selectedCharacterID == 0 || session.townSceneReadyCharacterID != session.selectedCharacterID {
		return nil
	}
	g, err := s.currentGuildForSelectedCharacter(session)
	if err != nil {
		return err
	}
	if err = s.writeCurrentGuildManagementState(session, g); err != nil {
		return err
	}
	// Native 1297 looks up the current guild object. Establish membership
	// before projecting the newly committed login income and its notice.
	s.projectOptionalGuildEssenceLoginLocked(session)
	s.grantOptionalGuildContributionAttendanceLocked(session)
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	if err = s.sendCurrentGuildAccountProjection(ctx, session); err != nil {
		return err
	}
	session.initialTownGuildStateProjectionSent = true
	s.logGameEvent(session, "game-initial-town-guild-state-projected", "source", source, "member", g != nil)
	return nil
}

func (s *Service) guildAccountProjection(ctx context.Context, session *gameSession) ([]currentGuildCharacterProjection, []currentGuildCharacterProjection, []*dnfguild.Guild, error) {
	repos, r, err := s.readCurrentGuildDirectory(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	return s.guildAccountProjectionWithDirectory(ctx, session, repos, r)
}

func (s *Service) guildAccountProjectionWithDirectory(ctx context.Context, session *gameSession, repos dnfrepo.Group, r *dnfguild.DirectoryReadView) ([]currentGuildCharacterProjection, []currentGuildCharacterProjection, []*dnfguild.Guild, error) {
	characters, err := repos.Character.ListByAccount(ctx, s.accountIDForSession(session), dnfrepo.DefaultCharacterSlotLimit)
	if err != nil {
		return nil, nil, nil, err
	}
	var members, applications []currentGuildCharacterProjection
	var guilds []*dnfguild.Guild
	seen := map[uint32]bool{}
	for _, c := range characters {
		if c.AccountID != s.accountIDForSession(session) {
			return nil, nil, nil, dnfguild.ErrCharacterNotFound
		}
		g, err := r.OwnedRoster(dnfrepo.GuildOwner{CharacterID: c.CharacterID, AccountID: c.AccountID})
		if err != nil {
			return nil, nil, nil, err
		}
		if g != nil {
			member := g.Members[c.CharacterID]
			members = append(members, currentGuildCharacterProjection{CharacterName: c.Name, GuildName: g.Name, GuildID: g.ID, ServerGroup: member.ServerGroup})
			if !seen[g.ID] {
				guilds = append(guilds, g)
				seen[g.ID] = true
			}
			continue
		}
		for _, g := range r.ApplicationRosters(dnfrepo.GuildOwner{CharacterID: c.CharacterID, AccountID: c.AccountID}) {
			if c.CharacterID == strconv.Itoa(int(session.selectedCharacterID)) {
				applications = append(applications, currentGuildCharacterProjection{CharacterName: c.Name, GuildName: g.Name, GuildID: g.ID, ApplicationPending: 1})
				if !seen[g.ID] {
					guilds = append(guilds, g)
					seen[g.ID] = true
				}
			}
		}
	}
	return members, applications, guilds, nil
}

func (s *Service) sendCurrentGuildAccountProjection(ctx context.Context, session *gameSession) error {
	members, applications, guilds, err := s.guildAccountProjection(ctx, session)
	if err != nil {
		return err
	}
	if err = s.sendGameUpperSuccess(session, currentGuildAccountIndexOpcode, buildCurrentGuildAccountIndexBody(guilds, members)); err != nil {
		return err
	}
	return s.sendGameUpperSuccess(session, uint16(dnfenum.CmdPacketReqGuildInfoOfMyChars), buildCurrentGuildAccountListBody(applications))
}

func (s *Service) handleCurrentGuildAccountList(session *gameSession, body []byte) error {
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	return s.sendCurrentGuildAccountProjection(ctx, session)
}

func (s *Service) handleCurrentGuildInfo(session *gameSession, _ []byte) error {
	g, err := s.currentGuildForSelectedCharacter(session)
	if err != nil {
		return err
	}
	return s.sendGameUpperSuccess(session, uint16(dnfenum.CmdPacketGuildInfo), buildCurrentGuildInfoBody(uint32(session.selectedCharacterID), g))
}

func (s *Service) handleCurrentGuildMemberListForOpcode(session *gameSession, opcode uint16) error {
	return s.handleCurrentGuildMemberListObserved(session, opcode, "client")
}

// Roster and text projections need existence/ownership, not gameplay fields.
// Keep the same binding fence and use the existing non-saveable identity read.
func (s *Service) currentGuildOwnedSelectedIdentity(session *gameSession) (dnfrepo.CharacterIdentity, error) {
	bound, ok := s.boundGameSessionCharacterSnapshot(session)
	if !ok || !s.boundGameSessionCharacterCurrent(bound) {
		return dnfrepo.CharacterIdentity{}, dnfguild.ErrCharacterNotFound
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil {
		return dnfrepo.CharacterIdentity{}, dnfguild.ErrRepositoryUnavailable
	}
	id := strconv.Itoa(int(bound.character))
	character, found, err := dnfrepo.LoadCharacterIdentity(ctx, repos.Character, id)
	if err != nil {
		return dnfrepo.CharacterIdentity{}, err
	}
	if !found || character.CharacterID != id || character.AccountID != s.accountIDForSession(session) || !s.boundGameSessionCharacterCurrent(bound) {
		return dnfrepo.CharacterIdentity{}, dnfguild.ErrCharacterNotFound
	}
	return character, nil
}

func (s *Service) handleCurrentGuildMemberListObserved(session *gameSession, opcode uint16, source string) error {
	return s.handleCurrentGuildMemberListObservedShared(session, opcode, source, nil)
}

func (s *Service) handleCurrentGuildMemberListObservedShared(session *gameSession, opcode uint16, source string, shared *guildPresenceReadCache) error {
	bound, ok := s.boundGameSessionCharacterSnapshot(session)
	if !ok {
		if source == "client" {
			s.markCurrentGuildMemberListRequested(session, opcode)
		}
		return s.sendGameUpperFailure(session, opcode, currentGuildGenericError)
	}
	return s.handleCurrentGuildMemberListObservedBoundShared(bound, 0, opcode, source, shared)
}

func (s *Service) handleCurrentGuildMemberListObservedBoundShared(bound boundGameSessionCharacter, expectedGuildID uint32, opcode uint16, source string, shared *guildPresenceReadCache) (result error) {
	session := bound.session
	if session == nil {
		return nil
	}
	started := s.performanceStart()
	var readTime, buildTime, writeTime time.Duration
	defer func() {
		if started.IsZero() {
			return
		}
		total := time.Since(started)
		s.performance.record(perfGuildRosterTotal, total, result != nil)
		if s.performance.admitSlowSample(perfGuildRosterTotal, total, time.Now()) {
			s.logInfo("dnfbridge guild roster timing", "conn_id", session.connID, "generation", session.characterGeneration,
				"source", source, "opcode", opcode, "total_ms", total.Milliseconds(), "read_ms", readTime.Milliseconds(), "build_ms", buildTime.Milliseconds(), "write_ms", writeTime.Milliseconds(), "failed", result != nil)
		}
	}()
	s.logInfo("dnfbridge guild roster request", "conn_id", session.connID,
		"char_id", session.selectedCharacterID, "opcode", opcode)
	if source == "client" && !sessionInitialTownLoading(session, bound.character) {
		s.markCurrentGuildMemberListRequested(session, opcode)
	}
	if !s.boundGameSessionCharacterCurrent(bound) {
		return nil
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	full := opcode == uint16(dnfenum.CmdPacketGuildMemerList) || opcode == uint16(dnfenum.CmdPacketGuildAllMemberList)
	cursor := opcode == uint16(dnfenum.CmdPacketGuildAllMemberList) || opcode == uint16(dnfenum.CmdPacketGuildAllMemberListNext)
	readStart := s.performanceStart()
	var (
		g              *dnfguild.Guild
		err            error
		clientCacheVer *dnfguild.GuildReadVersion
	)
	if shared == nil && source == "client" && full {
		var ver dnfguild.GuildReadVersion
		g, ver, err = s.readCurrentGuildDisplayClientCached(ctx, bound)
		if err == nil && g != nil {
			clientCacheVer = &ver
		}
	} else {
		g, err = s.readCurrentGuildDisplayShared(ctx, bound, false, full, shared)
	}
	if !readStart.IsZero() {
		readTime = time.Since(readStart)
	}
	if !s.boundGameSessionCharacterCurrent(bound) {
		return nil
	}
	if err != nil {
		if expectedGuildID != 0 {
			return err
		}
		return s.sendGameUpperFailure(session, opcode, currentGuildGenericError)
	}
	if expectedGuildID != 0 && (g == nil || g.ID != expectedGuildID) {
		return nil
	}
	return s.sendCurrentGuildRosterDisplayWithCache(ctx, bound, g, opcode, full, cursor, source, false, shared, clientCacheVer, &buildTime, &writeTime)
}

// g is an immutable display snapshot. Only recipient session state is updated.
func (s *Service) sendCurrentGuildRosterDisplay(ctx context.Context, bound boundGameSessionCharacter, g *dnfguild.Guild, opcode uint16, full, cursor bool, source string, notifyMembership bool, buildTime, writeTime *time.Duration) error {
	return s.sendCurrentGuildRosterDisplayShared(ctx, bound, g, opcode, full, cursor, source, notifyMembership, nil, buildTime, writeTime)
}

func (s *Service) sendCurrentGuildRosterDisplayShared(ctx context.Context, bound boundGameSessionCharacter, g *dnfguild.Guild, opcode uint16, full, cursor bool, source string, notifyMembership bool, shared *guildPresenceReadCache, buildTime, writeTime *time.Duration) error {
	return s.sendCurrentGuildRosterDisplayWithCache(ctx, bound, g, opcode, full, cursor, source, notifyMembership, shared, nil, buildTime, writeTime)
}

func (s *Service) sendCurrentGuildRosterDisplayWithCache(ctx context.Context, bound boundGameSessionCharacter, g *dnfguild.Guild, opcode uint16, full, cursor bool, source string, notifyMembership bool, shared *guildPresenceReadCache, clientCacheVer *dnfguild.GuildReadVersion, buildTime, writeTime *time.Duration) error {
	session := bound.session
	if session == nil || !s.boundGameSessionCharacterCurrent(bound) {
		return nil
	}
	// Check dungeon state outside session.townMu to preserve strict lock ordering.
	// Inside an active dungeon, never inject mode8 auxiliary CUser actors, never
	// hit LoadCharacterWedding/peer sweeps, and never trigger actor buff rebuilds.
	inDungeon := sessionInDungeon(session)
	initialSceneEpoch := sessionDungeonSceneEpoch(session)
	// channelExitAcknowledged is protected by townMu. Establish that the scene
	// is still eligible before paying for either priming phase, with a blocking
	// check for the client's own request and a non-blocking check for optional
	// cross-session projections.
	if source == "client" {
		session.townMu.Lock()
	} else if !session.townMu.TryLock() {
		return nil
	}
	sceneEligible := !session.channelExitAcknowledged && s.boundGameSessionCharacterCurrent(bound)
	session.townMu.Unlock()
	if !sceneEligible {
		return nil
	}
	online, sampledAt := shared.sharedOnlineChannels(s, g)
	shouldWeddingPrime := !inDungeon && (full || notifyMembership || s.hasIncompleteWeddingGuildRosterPrime(bound, g))
	shouldSameChannelPrime := !inDungeon && s.guildSameChannelRosterPrimeEnabled() && (full || notifyMembership || s.hasIncompleteSameChannelGuildRosterPrime(bound, g))
	primeWriteCtx := ctx
	if session != nil {
		// Keep admitted priming socket writes on the independent transport budget
		// (gameTransportWriteTimeout) rather than the 3s guild query ctx.
		primeWriteCtx = session.gameTransportContext()
	}
	var weddingPrimeSpent time.Duration
	if shouldWeddingPrime {
		primeStarted := time.Now()
		primeCtx, primeCancel, primeAllowed := newGuildRosterPrimeContext(ctx, time.Now(), guildSameChannelPrimeMaxDuration, guildSameChannelPrimeMinCtxHeadway)
		defer primeCancel()
		if primeAllowed {
			if primeErr := s.primeCurrentWeddingGuildRosterForBoundWithBudget(primeCtx, primeWriteCtx, bound, g); primeErr != nil {
				s.logGameEvent(session, "game-wedding-guild-roster-prime-deferred", "error", primeErr)
				if (errors.Is(primeErr, context.DeadlineExceeded) || errors.Is(primeErr, context.Canceled)) && (ctx == nil || ctx.Err() == nil) {
					s.setWeddingGuildRosterPrimeIncomplete(bound, g, true)
				}
			} else {
				s.setWeddingGuildRosterPrimeIncomplete(bound, g, false)
			}
		} else {
			s.setWeddingGuildRosterPrimeIncomplete(bound, g, true)
		}
		weddingPrimeSpent = time.Since(primeStarted)
	}
	if testBeforeGuildManagementProjectionHook != nil {
		testBeforeGuildManagementProjectionHook(session)
	}
	if full || notifyMembership {
		// Re-check dungeon state right before management projection: a player may
		// have entered a dungeon during wedding priming or before townMu admission.
		if !inDungeon {
			inDungeon = sessionInDungeon(session)
		}
		presenceOnly := source == "presence" && g != nil && len(g.Members) > largeGuildMemberThreshold
		if inDungeon || presenceOnly {
			if full && g != nil {
				if err := s.sendCurrentGuildManagementModelOnlyWithOnline(session, g, len(online), sampledAt, presenceOnly); err != nil {
					return err
				}
			}
		} else {
			if err := s.sendCurrentGuildManagementProjectionWithOnline(session, g, len(online), sampledAt, notifyMembership); err != nil {
				return err
			}
		}
	}
	members := 0
	if g != nil {
		members = len(g.Members)
	}
	if s.verboseDiagnosticsEnabled() {
		s.logInfo("dnfbridge guild roster response", "conn_id", session.connID,
			"char_id", session.selectedCharacterID, "opcode", opcode,
			"members", members, "online", len(online), "full", full, "cursor", cursor)
	}
	buildStart := s.performanceStart()
	var chunks []currentGuildPacketChunk
	if shared != nil {
		chunks = shared.sharedRosterChunks(s, g, opcode, full, cursor, online, sampledAt, byte(s.channelAdvertiseID()))
	} else if clientCacheVer != nil && full && g != nil {
		chunks = s.clientGuildRosterCache.sharedRosterChunks(g, *clientCacheVer, opcode, full, cursor, online, sampledAt, byte(s.channelAdvertiseID()))
	} else {
		chunks = buildCurrentGuildMemberListChunks(g, opcode, full, cursor, online, sampledAt, byte(s.channelAdvertiseID()))
	}
	s.performanceEnd(perfGuildProjectionBuild, buildStart, nil)
	if !buildStart.IsZero() && buildTime != nil {
		*buildTime = time.Since(buildStart)
	}
	// Send the roster before any optional same-channel peer cache sweep. On
	// official-24.9 the native guild-row hook materializes a missing auxiliary
	// actor from the op140 row fields before opening its menu, so bulk
	// same-channel priming is opt-in and never runs inside a dungeon. Wedding
	// roster priming remains above because its invitation list consumes the
	// link before the click hook runs.
	writeRoster := func() (bool, error) {
		// EXIT and these roster frames share the scene fence, just like NOTI127.
		if source == "client" {
			session.townMu.Lock()
		} else if !session.townMu.TryLock() {
			return false, nil // preserve optional cross-session projection lock ordering
		}
		defer session.townMu.Unlock()
		if session.channelExitAcknowledged || !s.boundGameSessionCharacterCurrent(bound) {
			return false, nil
		}
		writeStart := s.performanceStart()
		var writeErr error
		written := 0
		for _, chunk := range chunks {
			if writeErr = s.sendGameUpperSuccess(session, chunk.opcode, chunk.body); writeErr != nil {
				break
			}
			written++
		}
		s.performanceEnd(perfGuildRosterWrite, writeStart, writeErr)
		if !writeStart.IsZero() && writeTime != nil {
			*writeTime = time.Since(writeStart)
		}
		return written > 0, writeErr
	}
	rosterWritten, writeErr := writeRoster()
	if writeErr != nil || !rosterWritten {
		return writeErr
	}
	// Re-check sessionInDungeon and sceneEpoch right before post-roster priming
	// in case the player entered a dungeon while the roster read/write was in flight.
	if shouldSameChannelPrime && !sessionInDungeon(session) && sessionDungeonSceneEpoch(session) == initialSceneEpoch {
		// Resume after the roster write while charging only prior priming work,
		// not the roster transport, against the one shared priming allowance.
		if guildSameChannelPrimeMaxDuration > 0 && weddingPrimeSpent >= guildSameChannelPrimeMaxDuration {
			s.markSameChannelGuildPrimeIncomplete(bound, g)
		} else {
			primeStarted := time.Now().Add(-weddingPrimeSpent)
			primeCtx, primeCancel, primeAllowed := newGuildRosterPrimeContext(ctx, primeStarted, guildSameChannelPrimeMaxDuration, guildSameChannelPrimeMinCtxHeadway)
			defer primeCancel()
			if primeAllowed && primeCtx.Err() == nil {
				s.primeCurrentSameChannelGuildPartyPeersWithBudget(primeCtx, primeWriteCtx, bound, g)
			} else {
				s.markSameChannelGuildPrimeIncomplete(bound, g)
			}
		}
	}
	return writeErr
}

func (s *Service) broadcastCurrentGuildMembers(g *dnfguild.Guild, skip uint16) {
	if g == nil {
		return
	}
	shared := &guildPresenceReadCache{memberCount: len(g.Members)}
	for id, m := range g.Members {
		key := uint16(currentGuildNumericID(id))
		if key == skip {
			continue
		}
		peer, ok := s.onlineGameSessionCharacterSnapshot(key)
		if !ok || s.accountIDForSession(peer.session) != m.AccountID {
			continue
		}
		if !s.isCurrentGuildMemberListActive(peer.session) {
			continue
		}
		// 优先投递到接收方事件循环并复用共享读缓存，避免慢连接阻塞发起方，
		// 大公会结构变更不等待在线状态的合并窗口。
		if peer.session.events != nil && peer.session.events.loop != nil {
			s.requestCurrentGuildMembershipRefresh(peer, shared)
			continue
		}
		if sessionInDungeon(peer.session) {
			s.guildRosterCounter(guildRefreshDeferred, 1)
			continue
		}
		if err := s.handleCurrentGuildMemberListObservedShared(peer.session, currentGuildSubscribedOpcode(peer.session), "membership", shared); err != nil {
			s.logGameEvent(peer.session, "game-guild-member-refresh-failed", "error", err)
		}
	}
}

func (s *Service) handleCurrentGuildSearch(session *gameSession, body []byte) error {
	request, ok := parseCurrentGuildSearchRequest(body)
	if !ok {
		return s.sendGameUpperFailure(session, currentGuildSearchOpcode, currentGuildGenericError)
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	_, r, err := s.readCurrentGuildDirectory(ctx)
	if err != nil {
		return err
	}
	total, page, err := r.SearchDirectoryRosters(request.Filter, request.Page, currentGuildPageSize)
	if err != nil {
		return s.sendGameUpperFailure(session, currentGuildSearchOpcode, currentGuildGenericError)
	}
	return s.sendGameUpperSuccess(session, currentGuildSearchOpcode, buildCurrentGuildSearchListBody(total, request.Page, page))
}

func (s *Service) handleCurrentGuildRecommend(session *gameSession, _ []byte) error {
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	repos, r, err := s.readCurrentGuildDirectory(ctx)
	if err != nil {
		return err
	}
	rows := r.SearchRosters("", 0, currentGuildPageSize)
	members, _, own, err := s.guildAccountProjectionWithDirectory(ctx, session, repos, r)
	if err != nil {
		return err
	}
	seen := map[uint32]bool{}
	var all []*dnfguild.Guild
	for _, list := range [][]*dnfguild.Guild{rows, own} {
		for _, g := range list {
			if !seen[g.ID] {
				seen[g.ID] = true
				all = append(all, g)
			}
		}
	}
	if err = s.sendGameUpperSuccess(session, currentGuildAccountIndexOpcode, buildCurrentGuildAccountIndexBody(all, members)); err != nil {
		return err
	}
	return s.sendGameUpperSuccess(session, uint16(dnfenum.CmdPacketReqRecommendGuild), buildCurrentGuildRecommendationBody(rows))
}

func (s *Service) handleCurrentGuildDetail(session *gameSession, body []byte) error {
	name, ok := currentGuildDSTRAtStart(body)
	if !ok {
		return s.sendGameUpperFailure(session, uint16(dnfenum.CmdPacketReqGuildSerchForJoin), currentGuildGenericError)
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	_, r, err := s.readCurrentGuildDirectory(ctx)
	if err != nil {
		return err
	}
	g, found := r.RosterByName(name)
	if !found {
		return s.sendGameUpperFailure(session, uint16(dnfenum.CmdPacketReqGuildSerchForJoin), currentGuildGenericError)
	}
	return s.sendGameUpperSuccess(session, uint16(dnfenum.CmdPacketReqGuildSerchForJoin), buildCurrentGuildSearchResultBody(g))
}

// Membership notifications are class-0. The similarly named op365 command is
// an account-board application acknowledgement and must keep its raw shape.
func (s *Service) handleCurrentGuildApplicationNotice(session *gameSession, _ []byte) error {
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	_, r, err := s.readCurrentGuildDirectory(ctx)
	if err != nil {
		return err
	}
	c, err := s.currentGuildOwnedSelectedCharacter(session)
	if err != nil {
		return err
	}
	member, found := r.OwnedMember(dnfrepo.GuildOwner{CharacterID: c.CharacterID, AccountID: c.AccountID})
	id := uint32(0)
	if found {
		id = member.GuildID
	}
	return s.sendGameUpperRaw(session, uint16(dnfenum.CmdPacketJoinGuildInfo), buildCurrentGuildApplicationNoticeBody(id, byte(c.Slot), c.Name))
}

func (s *Service) handleCurrentGuildGrades(session *gameSession, op uint16) error {
	chunks, err := s.currentGuildGradeChunks(session, op)
	if err != nil {
		return err
	}
	for _, chunk := range chunks {
		if err := s.sendGameUpperSuccess(session, chunk.opcode, chunk.body); err != nil {
			return err
		}
	}
	return nil
}
