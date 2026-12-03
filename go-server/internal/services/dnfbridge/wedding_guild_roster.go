package dnfbridge

import (
	"context"
	"errors"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/guild"
	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/wedding"
)

func (s *Service) setSessionKnownWeddingPhase(bound boundGameSessionCharacter, phase byte) {
	if bound.session == nil || bound.character == 0 {
		return
	}
	session := bound.session
	session.guild.mu.Lock()
	if !session.guild.presenceRefreshClosed {
		session.guild.weddingPhaseKnown = true
		session.guild.weddingPhaseChar = bound.character
		session.guild.weddingPhaseGen = bound.generation
		session.guild.weddingPhase = phase
	}
	session.guild.mu.Unlock()
}

func (s *Service) setLiveSessionsWeddingPhase(characterID uint16, accountID string, phase byte) {
	if s == nil || characterID == 0 || accountID == "" {
		return
	}
	s.mu.Lock()
	var matched []boundGameSessionCharacter
	seen := make(map[*gameSession]struct{}, 2)
	if current := s.gameSessions[characterID]; current != nil && current.selectedCharacterID == characterID {
		seen[current] = struct{}{}
		matched = append(matched, boundGameSessionCharacter{
			session:    current,
			character:  current.selectedCharacterID,
			generation: current.characterGeneration,
		})
	}
	for _, sess := range s.liveGameSessions {
		if sess == nil || sess.selectedCharacterID != characterID {
			continue
		}
		if _, dup := seen[sess]; dup {
			continue
		}
		seen[sess] = struct{}{}
		matched = append(matched, boundGameSessionCharacter{
			session:    sess,
			character:  sess.selectedCharacterID,
			generation: sess.characterGeneration,
		})
	}
	s.mu.Unlock()
	for _, bound := range matched {
		if s.accountIDForSession(bound.session) == accountID {
			s.setSessionKnownWeddingPhase(bound, phase)
		}
	}
}

func (s *Service) sessionKnownNotWeddingReserved(bound boundGameSessionCharacter) bool {
	if bound.session == nil || bound.character == 0 {
		return false
	}
	session := bound.session
	session.guild.mu.Lock()
	knownNotReserved := !session.guild.presenceRefreshClosed &&
		session.guild.weddingPhaseKnown &&
		session.guild.weddingPhaseChar == bound.character &&
		session.guild.weddingPhaseGen == bound.generation &&
		session.guild.weddingPhase != wedding.Reserved
	session.guild.mu.Unlock()
	return knownNotReserved
}

// The current native invitation list skips a guild record whose +3c general
// character-info link is missing. Roster140 stores metadata but does not create
// that object. Prime real online guild members with the established silent
// mode8 path before the roster is decoded and linked. Offline membership is
// retained in the roster; it is never fabricated into an online game session.
func (s *Service) primeCurrentWeddingGuildRosterForBound(ctx context.Context, bound boundGameSessionCharacter, g *guild.Guild) error {
	return s.primeCurrentWeddingGuildRosterForBoundWithBudget(ctx, ctx, bound, g)
}

func (s *Service) primeCurrentWeddingGuildRosterForBoundWithBudget(primeCtx, writeCtx context.Context, bound boundGameSessionCharacter, g *guild.Guild) error {
	if g == nil || bound.session == nil || s.options.currentClientVersion != "official-24.9" ||
		sessionInDungeon(bound.session) || !s.boundGameSessionCharacterCurrent(bound) {
		return nil
	}
	// 99.9% of online players do not have an active wedding reservation; skip
	// the authoritative LoadCharacterWedding DB read when the session's known
	// phase (established at login and kept current on all wedding mutations)
	// is not wedding.Reserved.
	if s.sessionKnownNotWeddingReserved(bound) {
		return nil
	}
	if primeCtx != nil && primeCtx.Err() != nil {
		return primeCtx.Err()
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil {
		return wedding.ErrUnavailable
	}
	snapshot, found, err := r.LoadCharacterWedding(primeCtx, repos.Character, strconv.Itoa(int(bound.character)))
	viewer := r.CharacterRecord{CharacterID: snapshot.CharacterID, AccountID: snapshot.AccountID, Stats: snapshot.Stats}
	if err != nil {
		return err
	}
	if !found || viewer.AccountID != s.accountIDForSession(bound.session) || !s.boundGameSessionCharacterCurrent(bound) {
		return wedding.ErrOwnership
	}
	return s.primeCurrentWeddingGuildRosterWithBudget(primeCtx, writeCtx, bound.session, viewer, g)
}

func (s *Service) primeCurrentWeddingGuildRoster(ctx context.Context, session *gameSession, viewer r.CharacterRecord, g *guild.Guild) error {
	return s.primeCurrentWeddingGuildRosterWithBudget(ctx, ctx, session, viewer, g)
}

func (s *Service) primeCurrentWeddingGuildRosterWithBudget(primeCtx, writeCtx context.Context, session *gameSession, viewer r.CharacterRecord, g *guild.Guild) error {
	if session == nil || sessionInDungeon(session) {
		return nil
	}
	state, e := wedding.Read(viewer)
	if e != nil || state.Phase != wedding.Reserved || g == nil || s.options.currentClientVersion != "official-24.9" {
		return nil
	}
	if primeCtx != nil && primeCtx.Err() != nil {
		return primeCtx.Err()
	}
	identity, bound := s.boundGameSessionCharacterSnapshot(session)
	if !bound || viewer.CharacterID != strconv.Itoa(int(identity.character)) || viewer.AccountID != s.accountIDForSession(session) {
		return wedding.ErrOwnership
	}
	viewerChannel := currentTownPresenceChannelID(session)
	if viewerChannel <= 0 || viewerChannel >= 255 {
		return nil
	}
	viewerMember, hasViewer := g.Members[viewer.CharacterID]
	if !hasViewer || viewerMember.AccountID != viewer.AccountID {
		return nil
	}
	route := s.currentSceneActorRoute()
	partnerIDStr := strconv.FormatInt(state.PartnerID, 10)
	var published error
	candidates := make([]guildRosterPrimeBatchCandidate, 0, 16)
	now := s.guildMode8Now()
	for _, member := range guild.SortedMembers(g) {
		if member.CharacterID == viewer.CharacterID || member.CharacterID == partnerIDStr {
			continue
		}
		n, e := wedding.NumericID(member.CharacterID)
		if e != nil {
			published = errors.Join(published, e)
			continue
		}
		peerCharID := uint16(n)
		peer, online := s.onlineGameSessionCharacterSnapshot(peerCharID)
		if !online || s.accountIDForSession(peer.session) != member.AccountID {
			continue
		}
		channel := currentTownPresenceChannelID(peer.session)
		if channel <= 0 || channel >= 255 {
			continue
		}
		expectedPrime := weddingPrimedPeer{
			viewerChar:    identity.character,
			viewerGen:     identity.generation,
			actorSession:  peer.session,
			actorGen:      peer.generation,
			actorChannel:  channel,
			directory:     route,
			guildID:       g.ID,
			appearanceRev: currentCrossSceneAppearanceRevision(peer.session),
		}
		session.guild.mu.Lock()
		alreadyPrimed := session.guild.weddingPrimedPeers[peerCharID].matches(expectedPrime, now)
		session.guild.mu.Unlock()
		if alreadyPrimed {
			continue
		}
		candidates = append(candidates, guildRosterPrimeBatchCandidate{
			charID:      peerCharID,
			charIDStr:   member.CharacterID,
			accountID:   member.AccountID,
			joinedAt:    member.JoinedAt,
			peer:        peer,
			peerChannel: channel,
		})
	}
	if len(candidates) == 0 {
		return published
	}
	batch, batchErr := s.validateCurrentGuildRosterPrimeBatch(primeCtx, identity, viewer.AccountID, g.ID, viewerMember.JoinedAt, candidates)
	if batchErr != nil {
		return errors.Join(published, batchErr)
	}
	if !batch.viewerValid {
		return published
	}
	for _, cand := range candidates {
		if sessionInDungeon(session) {
			return published
		}
		if primeCtx != nil && primeCtx.Err() != nil {
			published = errors.Join(published, primeCtx.Err())
			break
		}
		if batch.usedBatch {
			if _, ok := batch.validPeers[cand.charID]; !ok {
				continue
			}
		}
		access := currentGuildMemberProfileAccess{
			viewer:        identity,
			actor:         cand.peer,
			viewerAccount: viewer.AccountID,
			actorAccount:  cand.accountID,
			viewerChannel: viewerChannel,
			request: currentGuildMemberProfileRequest{
				channel:   byte(cand.peerChannel),
				character: cand.charID,
				directory: route,
			},
			guildID:      g.ID,
			viewerJoined: viewerMember.JoinedAt,
			actorJoined:  cand.joinedAt,
		}
		if !s.currentGuildMemberProfileIdentities(access) {
			continue
		}
		peerCtx, peerCancel := guildSameChannelPerPeerContext(primeCtx, guildSameChannelPrimePerPeerMaxDuration)
		delivered, writtenRev, transportErr, sendErr := s.sendCurrentGuildRosterPrimeMode8DeliveredWithBatch(peerCtx, writeCtx, access, g, batch)
		peerCancel()
		if sendErr != nil {
			published = errors.Join(published, sendErr)
			if transportErr || (primeCtx != nil && primeCtx.Err() != nil) {
				break
			}
			continue
		}
		if delivered && s.boundGameSessionCharacterCurrent(identity) {
			recorded := weddingPrimedPeer{
				viewerChar:    identity.character,
				viewerGen:     identity.generation,
				actorSession:  access.actor.session,
				actorGen:      access.actor.generation,
				actorChannel:  int(access.request.channel),
				directory:     access.request.directory,
				guildID:       access.guildID,
				appearanceRev: writtenRev,
				expiresAt:     guildPrimedPeerExpiry(s.guildMode8Now(), time.Time{}),
			}
			session.guild.mu.Lock()
			if !session.guild.presenceRefreshClosed {
				if session.guild.weddingPrimedPeers == nil || len(session.guild.weddingPrimedPeers) >= 1024 {
					session.guild.weddingPrimedPeers = make(map[uint16]weddingPrimedPeer, 32)
				}
				session.guild.weddingPrimedPeers[cand.charID] = recorded
			}
			session.guild.mu.Unlock()
		}
	}
	return published
}
