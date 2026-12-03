package dnfbridge

import (
	"context"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/raid"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// One refresh owns one batch. It is synchronous and is never retained in a
// session or shared across refreshes. Expensive typed actor records are built
// once per actor/connection namespace, not once per recipient.
type currentCrossSceneProfileBatch struct {
	service *Service
	ctx     context.Context
	route   byte
	peers   map[uint16]*currentCrossSceneProfilePeer
	bodies  map[currentCrossSceneProfileKey]currentCrossSceneProfileBody
	sent    map[currentCrossSceneProfileDelivery]bool
	// One raid broadcast owns one immutable roster snapshot. Cache only rows
	// actually requested by receivers so a join delta reads the new member, not
	// the complete raid table; a new broadcast starts with an empty memo.
	raidProfileRows map[uint32]map[uint16]raid.CurrentProfileRecord
	// Raid rosters share a preparation budget across recipients. Once a frame
	// is admitted, give its write a full bounded window instead of truncating
	// the stream when the remaining preparation time runs out.
	completeAdmittedWrite bool
	verifiedRaidViewer    *verifiedRaidProfileViewer
}

type verifiedRaidProfileViewer struct {
	bound   boundGameSessionCharacter
	account string
	channel int
	current func() bool
}

func (v *verifiedRaidProfileViewer) currentFor(s *Service, session *gameSession) bool {
	if v == nil || session == nil || v.bound.session != session {
		return false
	}
	if v.current != nil && !v.current() {
		return false
	}
	return s.boundGameSessionCharacterCurrent(v.bound) &&
		strings.TrimSpace(v.account) != "" &&
		session.accountID == v.account &&
		v.channel != 0 &&
		currentTownPresenceChannelID(session) == v.channel
}

func (b *currentCrossSceneProfileBatch) useVerifiedRaidViewer(bound boundGameSessionCharacter, account string, current func() bool) {
	if b == nil {
		return
	}
	channel := 0
	if bound.session != nil {
		channel = currentTownPresenceChannelID(bound.session)
	}
	b.verifiedRaidViewer = &verifiedRaidProfileViewer{
		bound:   bound,
		account: account,
		channel: channel,
		current: current,
	}
}

func (b *currentCrossSceneProfileBatch) viewerAccess(viewer *gameSession) (channel int, account string, currentFn func() bool, ok bool, err error) {
	s := b.service
	if v := b.verifiedRaidViewer; v != nil && v.bound.session == viewer {
		b.ctx = s.withPartyLoadingSnapshot(b.ctx, viewer)
		if !v.currentFor(s, viewer) {
			return 0, "", nil, false, nil
		}
		return v.channel, v.account, func() bool { return v.currentFor(s, viewer) }, true, nil
	}
	peer, err := b.peer(viewer)
	if err != nil || peer == nil {
		return 0, "", nil, false, err
	}
	return peer.channel, peer.account, func() bool { return peer.current(s) }, true, nil
}

type currentCrossSceneProfilePeer struct {
	bound     boundGameSessionCharacter
	account   string
	channel   int
	character dnfrepo.CharacterRecord
}

type currentCrossSceneProfileKey struct {
	actor uint16
	owner byte
}

type currentCrossSceneProfileBody struct {
	data     []byte
	revision uint64
}

func currentCrossSceneAppearanceRevision(session *gameSession) uint64 {
	session.crossSceneAppearanceMu.Lock()
	defer session.crossSceneAppearanceMu.Unlock()
	return session.crossSceneAppearanceRevision
}

func invalidateCurrentCrossSceneAppearance(session *gameSession) {
	session.crossSceneAppearanceMu.Lock()
	session.crossSceneAppearanceRevision++
	session.crossSceneAppearanceMu.Unlock()
}

type currentCrossSceneProfileDelivery struct {
	viewer uint16
	currentCrossSceneProfileKey
}

func newCurrentCrossSceneProfileBatch(s *Service, ctx context.Context) *currentCrossSceneProfileBatch {
	// The existing read memo is limited to this refresh and invalidates on
	// writes. Authentication captures the exact returned character/account;
	// every delivery still checks live bindings and central membership.
	ctx, _ = withEquipMode0RepositoryMemo(ctx)
	return &currentCrossSceneProfileBatch{
		service: s, ctx: ctx, route: s.currentSceneActorRoute(),
		peers:           make(map[uint16]*currentCrossSceneProfilePeer),
		bodies:          make(map[currentCrossSceneProfileKey]currentCrossSceneProfileBody),
		sent:            make(map[currentCrossSceneProfileDelivery]bool),
		raidProfileRows: make(map[uint32]map[uint16]raid.CurrentProfileRecord),
	}
}

func (p *currentCrossSceneProfilePeer) current(s *Service) bool {
	return p != nil && s.boundGameSessionCharacterCurrent(p.bound) &&
		p.bound.session.accountID == p.account &&
		currentTownPresenceChannelID(p.bound.session) == p.channel
}

func (b *currentCrossSceneProfileBatch) peer(session *gameSession) (*currentCrossSceneProfilePeer, error) {
	s := b.service
	b.ctx = s.withPartyLoadingSnapshot(b.ctx, session)
	bound, ok := s.boundGameSessionCharacterSnapshot(session)
	if !ok {
		return nil, nil
	}
	if cached, ok := b.peers[bound.character]; ok {
		if cached.bound == bound && cached.current(s) {
			return cached, nil
		}
		// A refresh never migrates its cached ownership to a replacement socket.
		return nil, nil
	}
	account, channel := session.accountID, currentTownPresenceChannelID(session)
	if strings.TrimSpace(account) == "" || channel == 0 {
		return nil, nil
	}
	loadCtx, cancelLoad := context.WithTimeout(b.ctx, createWriteTimeout)
	defer cancelLoad()
	repos, ok := s.repositoryGroupFor(loadCtx)
	if !ok || repos.Character == nil {
		return nil, nil
	}
	key := strconv.Itoa(int(bound.character))
	character, found, err := repos.Character.Load(loadCtx, key)
	if err != nil {
		return nil, err
	}
	if !found || character.CharacterID != key || character.AccountID != account {
		return nil, nil
	}
	peer := &currentCrossSceneProfilePeer{bound: bound, account: account, channel: channel, character: character}
	if !peer.current(s) {
		return nil, nil
	}
	b.peers[bound.character] = peer
	return peer, nil
}

func (b *currentCrossSceneProfileBatch) send(viewer, actor *gameSession, owner byte) error {
	_, err := b.sendTracked(viewer, actor, owner)
	return err
}

func (b *currentCrossSceneProfileBatch) sendTracked(viewer, actor *gameSession, owner byte) (bool, error) {
	s := b.service
	viewerID, actorID := selectedCharacterID(viewer), selectedCharacterID(actor)
	if owner == 0 || owner != currentConnectionTownActorOwnerContext(viewer) ||
		b.route != s.currentSceneActorRoute() ||
		!s.currentCrossSceneProfileMembership(viewer, actor, viewerID, actorID) {
		return false, nil
	}
	if err := b.ctx.Err(); err != nil {
		return false, err
	}
	viewerChannel, _, viewerCurrent, viewerOK, err := b.viewerAccess(viewer)
	if err != nil {
		return false, err
	}
	if !viewerOK {
		return false, nil
	}
	a, err := b.peer(actor)
	if err != nil {
		return false, err
	}
	if a == nil || viewerChannel != a.channel {
		return false, nil
	}
	key := currentCrossSceneProfileKey{actor: actorID, owner: owner}
	delivery := currentCrossSceneProfileDelivery{viewer: viewerID, currentCrossSceneProfileKey: key}
	if b.sent[delivery] {
		return true, nil
	}
	body, ready := b.bodies[key]
	if !ready {
		body.revision = currentCrossSceneAppearanceRevision(actor)
		if a.character.Name == "" {
			return false, nil
		}
		buildCtx, cancelBuild := context.WithTimeout(b.ctx, createWriteTimeout)
		mode0, err := s.buildCurrentSceneObjectListBodyForSessionInContextStrict(buildCtx, actor, actorID, a.character.Name, a.character, true, owner)
		if err != nil {
			cancelBuild()
			return false, err
		}
		var legacyRepo dnfrepo.LegacyUserInfoRepository
		if repos, ok := s.repositoryGroupFor(buildCtx); ok {
			legacyRepo = repos.LegacyUserInfo
		}
		detailCtx := context.WithValue(buildCtx, nativePeerProfileSkillsKey{}, strconv.Itoa(int(actorID)))
		if s.buffSwapReapplyEnabled() {
			detailCtx = context.WithValue(detailCtx, nativePeerBuffInspectKey{}, strconv.Itoa(int(actorID)))
		}
		mode3 := s.buildCurrentSelectedUserInfoMode3BodyInContext(detailCtx, actor, legacyRepo, a.character, true, actorID, owner)
		cancelBuild()
		body.data, err = buildCurrentCrossSceneUserInfoBody(mode0, mode3)
		if err != nil {
			return false, err
		}
		b.bodies[key] = body
	}
	delivered, err := s.sendCurrentCrossSceneProfileRefreshFrame(b.ctx, viewer, actor, body.data, func() bool {
		return body.revision == actor.crossSceneAppearanceRevision &&
			viewerCurrent() && a.current(s) && b.route == s.currentSceneActorRoute() &&
			owner == currentConnectionTownActorOwnerContext(viewer) &&
			s.currentCrossSceneProfileMembership(viewer, actor, viewerID, actorID)
	}, b.completeAdmittedWrite)
	if err != nil || !delivered {
		return false, err
	}
	b.sent[delivery] = true
	s.logGameEvent(viewer, "game-peer-userinfo-profile-refresh-sent",
		"source_char_id", viewerID, "target_char_id", actorID,
		"owner_context", owner, "body_len", len(body.data))
	return true, nil
}
