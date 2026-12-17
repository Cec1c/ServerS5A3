package dnfbridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/onlineevent"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func setupSelectOverlapTestService(t *testing.T) (*Service, *gameSession, *gameSession, repo.Group) {
	t.Helper()
	ctx := context.Background()
	s, oldSession, repos := newChannelReconnectTest(t)

	coherent := memory.NewMemoryGroup()
	ch, _, err := repos.Character.Load(ctx, "29")
	if err != nil {
		t.Fatal(err)
	}
	account, _, err := repos.Account.Load(ctx, ch.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if err := coherent.Account.Save(ctx, account); err != nil {
		t.Fatal(err)
	}
	for _, copyFn := range []func() error{
		func() error {
			rec, ok, e := repos.Skill.Load(ctx, "29")
			if e != nil || !ok {
				return e
			}
			return coherent.Skill.Save(ctx, rec)
		},
		func() error {
			rec, ok, e := repos.Equipment.Load(ctx, "29")
			if e != nil || !ok {
				return e
			}
			return coherent.Equipment.Save(ctx, rec)
		},
	} {
		if err := copyFn(); err != nil {
			t.Fatal(err)
		}
	}
	ch.Slot = 0
	ch.Stats["grow_type"] = 0
	if err := coherent.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	s.repositoryProvider = func() (repo.Group, bool) { return coherent, true }
	enablePortedActivityTest(t, s, oldSession)
	if _, err := s.activityControls.Save(ctx, s.activityControls.Snapshot().Revision, []onlineevent.ControlChange{
		{ID: 288, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.initializeActivityControls(ctx); err != nil {
		t.Fatal(err)
	}
	s.portedActivityNativeReady[288] = true
	s.options.gameUpperBodyCodec = gameUpperBodyCodecPlain
	s.luckyCharacterCatalog = &currentLuckyCatalog{Jobs: [][2]uint32{{0, 0}}, FatigueBurn: 100}
	now := s.gameplayNow()
	s.levelChallengeCatalog = &onlineevent.LevelChallengeCatalog{
		Window: onlineevent.ActivityWindow{Starts: now.Add(-time.Hour), Ends: now.Add(time.Hour)},
		Main:   []onlineevent.LegacyLevelReward{{Item: onlineevent.AttendancePVFItemReward{Count: 100}}},
	}

	oldSession.connID = "game-old-resident"
	oldSession.accountID = ch.AccountID
	oldSession.accountFromToken = true
	oldSession.loginPacketSeen = true
	oldSession.channel = channelcatalog.Channel{ID: 11, ServerID: 1, Type: 11, Port: 10011}
	s.registerLiveGameSession(oldSession)
	s.bindGameSessionCharacter(oldSession, 29)
	if s.onlinePlayers == nil {
		s.onlinePlayers = newOnlinePlayerManager()
	}
	s.onlinePlayers.EnterArea(&onlinePlayerInfo{
		CharacterID: 29,
		AccountID:   ch.AccountID,
		ChannelID:   11,
		TownID:      38,
		AreaID:      1,
		Session:     oldSession,
	})

	nextConn := &bufferConn{}
	nextSession := &gameSession{
		conn:             nextConn,
		connID:           "game-new-channel",
		accountID:        ch.AccountID,
		accountFromToken: true,
		loginPacketSeen:  true,
		channel:          channelcatalog.Channel{ID: 121, ServerID: 1, Type: 22, Port: 10121},
		channelReconnect: false,
	}
	s.registerLiveGameSession(nextSession)
	return s, oldSession, nextSession, coherent
}

func collectServerUpperMsgIDs(t *testing.T, raw []byte) map[uint16]int {
	t.Helper()
	counts := make(map[uint16]int)
	rest := raw
	for len(rest) > 0 {
		pkt, next := splitGameServerUpperPacket(t, rest)
		counts[pkt.Header.MsgID]++
		rest = next
	}
	return counts
}

func TestSelectLuckyAndLevelChallengeSucceedWhileOldResidentHoldsDirectory(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "upper"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			s, oldSession, nextSession, _ := setupSelectOverlapTestService(t)
			nextConn := nextSession.conn.(*bufferConn)

			var err error
			if legacy {
				err = s.sendSelectCharacterState(nextSession, make([]byte, 16))
			} else {
				err = s.sendUpperCSharpSelectInit(nextSession, make([]byte, 16))
			}
			if err != nil {
				t.Fatalf("overlapping channel select failed: %v", err)
			}

			// Confirm the overlap early-return path in bindGameSessionCharacter was exercised.
			s.mu.Lock()
			dirOwner := s.gameSessions[29]
			oldGen := oldSession.characterGeneration
			nextGen := nextSession.characterGeneration
			s.mu.Unlock()
			if dirOwner != oldSession {
				t.Fatalf("expected resident directory owner to remain oldSession during select overlap")
			}
			if nextGen <= oldGen {
				t.Fatalf("expected nextSession generation (%d) > oldSession generation (%d)", nextGen, oldGen)
			}
			if nextSession.selectedCharacterID != 29 {
				t.Fatalf("nextSession.selectedCharacterID = %d, want 29", nextSession.selectedCharacterID)
			}

			// Verify lucky state packets were emitted without killing the socket.
			if !legacy {
				ids := collectServerUpperMsgIDs(t, nextConn.write.Bytes())
				if ids[currentLuckyCharacterStateID] == 0 {
					t.Fatalf("missing lucky character state op%d in upper select output; got %v", currentLuckyCharacterStateID, ids)
				}
				if ids[currentLuckyFatigueStateID] == 0 {
					t.Fatalf("missing lucky fatigue state op%d in upper select output; got %v", currentLuckyFatigueStateID, ids)
				}
				if ids[816] == 0 {
					t.Fatalf("missing level challenge state op816 in upper select output; got %v", ids)
				}
			} else {
				if nextSession.luckyPreparedCharacter != 29 || nextSession.luckyFatigueProjection.Character != 29 {
					t.Fatalf("legacy select did not emit lucky state: prepared=%d fatigue=%d", nextSession.luckyPreparedCharacter, nextSession.luckyFatigueProjection.Character)
				}
			}

			// Mutating command must still require canonical directory ownership before promotion.
			nextConn.write.Reset()
			if err := s.handleCurrentLuckyFatigueToggle(nextSession, []byte{1}); err != nil {
				t.Fatalf("handleCurrentLuckyFatigueToggle unexpected err: %v", err)
			}
			ack, _ := splitGameServerUpperPacket(t, nextConn.write.Bytes())
			if len(ack.Body) != 2 || ack.Body[0] != 0 {
				t.Fatalf("unpromoted session should not commit lucky fatigue toggle: ack=%x", ack.Body)
			}

			// If oldSession closes and clears s.gameSessions[29] before promotion, nextSession's
			// read-only select projection still succeeds cleanly.
			s.mu.Lock()
			delete(s.gameSessions, 29)
			s.mu.Unlock()
			nextSession.luckyPreparedCharacter = 0
			nextConn.write.Reset()
			if err := s.sendCurrentLuckyCharacterStateForSelect(nextSession); err != nil {
				t.Fatalf("select lucky projection failed when directory entry transiently nil: %v", err)
			}
			if err := s.sendCurrentLevelChallengeSelectedState(nextSession); err != nil {
				t.Fatalf("select level challenge projection failed when directory entry transiently nil: %v", err)
			}
		})
	}
}

func TestSelectProjectionRejectsRevokedSupersededOrUnboundSession(t *testing.T) {
	t.Run("revoked", func(t *testing.T) {
		s, _, nextSession, _ := setupSelectOverlapTestService(t)
		s.bindGameSessionCharacter(nextSession, 29)
		nextSession.loginRevoked.Store(true)
		nextConn := nextSession.conn.(*bufferConn)
		nextConn.write.Reset()
		if err := s.sendCurrentLuckyCharacterStateForSelect(nextSession); err == nil || nextConn.write.Len() != 0 {
			t.Fatalf("revoked session must be rejected without writing; err=%v bytes=%d", err, nextConn.write.Len())
		}
		if err := s.sendCurrentLevelChallengeSelectedState(nextSession); !errors.Is(err, onlineevent.ErrOwnerUnavailable) {
			t.Fatalf("revoked session level challenge err=%v, want ErrOwnerUnavailable", err)
		}
	})

	t.Run("superseded_by_newer_generation", func(t *testing.T) {
		s, _, nextSession, _ := setupSelectOverlapTestService(t)
		s.bindGameSessionCharacter(nextSession, 29)
		newer := &gameSession{
			conn:                &bufferConn{},
			connID:              "game-newer",
			accountID:           nextSession.accountID,
			accountFromToken:    true,
			loginPacketSeen:     true,
			selectedCharacterID: 29,
			characterGeneration: nextSession.characterGeneration + 10,
		}
		s.mu.Lock()
		s.gameSessions[29] = newer
		s.mu.Unlock()
		if s.currentPortedSelectProjectionSessionCurrent(nextSession, 29) {
			t.Fatal("superseded older generation must be rejected")
		}
	})

	t.Run("foreign_account_owner", func(t *testing.T) {
		s, oldSession, nextSession, _ := setupSelectOverlapTestService(t)
		s.bindGameSessionCharacter(nextSession, 29)
		s.mu.Lock()
		oldSession.accountID = "dnf:other-account"
		s.mu.Unlock()
		if s.currentPortedSelectProjectionSessionCurrent(nextSession, 29) {
			t.Fatal("different account owner in directory must be rejected")
		}
	})

	t.Run("unregistered_live_session", func(t *testing.T) {
		s, _, nextSession, _ := setupSelectOverlapTestService(t)
		s.bindGameSessionCharacter(nextSession, 29)
		s.unregisterLiveGameSession(nextSession)
		if s.currentPortedSelectProjectionSessionCurrent(nextSession, 29) {
			t.Fatal("unregistered/closed session must be rejected")
		}
	})
}

func TestPlayerAuthenticationRejectionLogsDesensitizedBranch(t *testing.T) {
	t.Run("upper_non_login_first_packet", func(t *testing.T) {
		s, session, logs := review43Logs(t)
		s.options.gmEditProtection = true
		session.connID = "game-auth-1"
		session.channel = channelcatalog.Channel{ID: 23}
		session.accountFromToken = false

		raw, buildErr := dnfproto.BuildChannelPacket(2, nil, 1, dnfproto.DefaultChannelClassification)
		if buildErr != nil {
			t.Fatal(buildErr)
		}

		err := s.handleGameUpper(session, raw)
		if !errors.Is(err, errPlayerAuthentication) {
			t.Fatalf("got err=%v, want errPlayerAuthentication", err)
		}
		text := logs()
		if !strings.Contains(text, "dnfbridge player authentication rejected") || !strings.Contains(text, "stage=upper_non_login_first_packet") || !strings.Contains(text, "msg_id=2") {
			t.Fatalf("expected structured stage log, got: %s", text)
		}
	})

	t.Run("legacy_before_login", func(t *testing.T) {
		s, session, logs := review43Logs(t)
		s.options.gmEditProtection = true
		session.connID = "game-auth-2"
		session.channel = channelcatalog.Channel{ID: 10}
		session.accountFromToken = false

		err := s.handleGameCommandRequest(session, gameplayRequest{Opcode: 19, Classification: 1, Body: []byte{1, 2, 3}})
		if !errors.Is(err, errPlayerAuthentication) {
			t.Fatalf("got err=%v, want errPlayerAuthentication", err)
		}
		text := logs()
		if !strings.Contains(text, "dnfbridge player authentication rejected") || !strings.Contains(text, "stage=legacy_before_login") {
			t.Fatalf("expected legacy_before_login log, got: %s", text)
		}
	})

	t.Run("empty_token_no_credential_leak", func(t *testing.T) {
		s, session, logs := review43Logs(t)
		s.options.gmEditProtection = true
		s.options.playerStrict = true
		session.connID = "game-auth-3"
		session.channel = channelcatalog.Channel{ID: 253}
		session.accountFromToken = false

		err := s.authenticatePlayer(session, "")
		if !errors.Is(err, errPlayerAuthentication) {
			t.Fatalf("got err=%v, want errPlayerAuthentication", err)
		}
		text := logs()
		if !strings.Contains(text, "stage=empty_token") {
			t.Fatalf("expected stage=empty_token, got: %s", text)
		}
		review43NoCredential(t, text)
	})
}
