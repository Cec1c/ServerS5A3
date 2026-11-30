package dnfbridge

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

func newRaidMovieSkipPromptFixture(t *testing.T) (*raidStartGuardFixture, *gameSession) {
	t.Helper()
	f := newRaidStartGuardFixture(t, nil, nil)
	t.Cleanup(func() { _ = f.logger.Close() })
	f.service.options.currentClientVersion = "official-24.9"
	session := f.session()
	session.loginPacketSeen = true
	session.accountFromToken = true
	session.characterGeneration = 1
	f.service.gameSessions = map[uint16]*gameSession{session.selectedCharacterID: session}
	f.service.gameplayTimers = newFakeCurrentDungeonDeathTimerQueue()
	f.state.Started = true
	f.state.Battle = &runtimeRaidBattle{
		InstanceID:     "00112233445566778899aabbccddeeff",
		Mode:           1,
		Phase:          0,
		ChannelID:      session.channel.ID,
		ChannelType:    session.channel.Type,
		MemberAccounts: map[uint16]string{session.selectedCharacterID: session.accountID},
	}
	identity := currentRaidProjectionIdentity{
		InstanceID: f.state.Battle.InstanceID,
		Phase:      f.state.Battle.Phase,
		CharID:     session.selectedCharacterID,
		Generation: session.characterGeneration,
	}
	session.raidProjection.resultIdentity = identity
	session.raidProjection.resultSent = true
	return f, session
}

func TestRaidMovieSkipPromptBurstKeepsWireStableAndLogsOnce(t *testing.T) {
	f, session := newRaidMovieSkipPromptFixture(t)
	var logs bytes.Buffer
	f.service.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	target := currentRaidMoviePromptTarget{
		raidKey:    f.state.RaidKey,
		instanceID: f.state.Battle.InstanceID,
		phase:      f.state.Battle.Phase,
	}

	for request := 0; request < 20; request++ {
		f.conn.write.Reset()
		if err := f.service.sendCurrentRaidMovieSkipPrompt(session, target, 659); err != nil {
			t.Fatal(err)
		}
		r195MovieWantPromptWire(t, f.conn.write.Bytes(), request == 0)
	}

	if got := strings.Count(logs.String(), `"msg":"dnfbridge raid movie stage"`); got != 1 {
		t.Fatalf("movie prompt burst wrote %d stage INFO records, want 1: %s", got, logs.String())
	}
	if got := strings.Count(logs.String(), `"prompt_written":true`); got != 1 {
		t.Fatalf("movie prompt burst marked %d writes as prompts, want 1: %s", got, logs.String())
	}
}

func TestRaidMovieSkipPromptEntryRequiresDeliveredResult(t *testing.T) {
	f, session := newRaidMovieSkipPromptFixture(t)
	session.raidProjection.resultSent = false
	f.conn.write.Reset()
	dispatchAntonCardRequest(t, f, session, 659, []byte{0})
	packet, rest := splitGameServerUpperPacket(t, f.conn.write.Bytes())
	if packet.Header.MsgID != 659 || packet.Header.Classification != dnfproto.DefaultChannelClassification || len(packet.Body) != 2 || packet.Body[0] != 0 || packet.Body[1] != runtimeRaidFailureCode {
		t.Fatal("skip input without a delivered result did not return the existing command failure")
	}
	if len(rest) != 0 {
		t.Fatal("rejected skip input emitted prompt or reward packets")
	}
}

func assertRaidMovieSkipPromptBurstAtEntry(t *testing.T, f *raidStartGuardFixture, session *gameSession) {
	t.Helper()
	var logs bytes.Buffer
	f.service.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	clock := newFakeCurrentDungeonDeathTimerQueue()
	clock.now = f.service.currentRaidFailurePresentationNow()
	f.service.gameplayTimers = clock
	f.conn.write.Reset()
	for request := 0; request < 20; request++ {
		f.conn.write.Reset()
		dispatchAntonCardRequest(t, f, session, 659, []byte{0})
		r195MovieWantPromptWire(t, f.conn.write.Bytes(), request == 0)
	}
	if got := strings.Count(logs.String(), `"level":"INFO","msg":"dnfbridge raid movie stage"`); got != 1 {
		t.Fatalf("entry movie prompt burst wrote %d stage INFO records, want 1: %s", got, logs.String())
	}
}

func TestRealPVFRaidMovieSkipPromptBurstAtEntry(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		f, sessions := r195MovieStageFixture(t, "anton_phase0")
		session := sessions[0]
		assertRaidMovieSkipPromptBurstAtEntry(t, f, session)
		b := f.state.Battle
		if b.RewardCardReady[b.Phase][session.selectedCharacterID] || b.RewardCards[b.Phase][session.selectedCharacterID] != nil {
			t.Fatal("skip prompt burst changed successful reward ownership")
		}
	})

	t.Run("failure", func(t *testing.T) {
		f, session, _ := realAntonProjectionFixture(t, 0)
		b := f.state.Battle
		b.TimedOut = true
		b.Deadline = b.EnterAfter.Add(time.Duration(b.Configuration.PhaseLimitSeconds[0]) * time.Second)
		b.AntonFlowConfig.MovieEndSeconds = [4]uint32{20, 20, 20, 20}
		clock := newFakeCurrentDungeonDeathTimerQueue()
		clock.now = b.Deadline
		f.service.gameplayTimers = clock
		if err := f.service.sendCurrentAntonTerminalResult(session, cloneRuntimeRaidState(*f.state)); err != nil {
			t.Fatal(err)
		}
		assertRaidMovieSkipPromptBurstAtEntry(t, f, session)
		if b.PhaseCompleted || len(b.RewardCardReady[0]) != 0 || len(b.RewardCards[0]) != 0 {
			t.Fatal("failure skip prompt burst created reward eligibility")
		}
	})
}

func TestRaidMovieSkipPromptLiveValidationDoesNotAllocate(t *testing.T) {
	state := &runtimeRaidState{
		RaidKey: 23<<16 | 19,
		Started: true,
		Members: []runtimeRaidMemberState{{CharID: 19}},
		Battle: &runtimeRaidBattle{
			InstanceID:     "00112233445566778899aabbccddeeff",
			Mode:           1,
			Phase:          0,
			ChannelID:      23,
			ChannelType:    23,
			MemberAccounts: map[uint16]string{19: "account-1"},
		},
	}
	session := &gameSession{
		selectedCharacterID: 19,
		accountID:           "account-1",
		channel:             channelcatalog.Channel{ID: 23, Type: 23},
	}
	service := &Service{raids: map[uint32]*runtimeRaidState{state.RaidKey: state}}
	target := currentRaidMoviePromptTarget{
		raidKey:    state.RaidKey,
		instanceID: state.Battle.InstanceID,
		phase:      state.Battle.Phase,
	}
	allocs := testing.AllocsPerRun(1000, func() {
		if _, err := service.latestCurrentRaidMovieLiveMode(session, target); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("live movie validation allocated %.2f objects per call", allocs)
	}
}

var (
	raidMovieBenchmarkState runtimeRaidState
	raidMovieBenchmarkMode  byte
)

func BenchmarkRaidMovieSkipPromptLiveValidation(b *testing.B) {
	state := &runtimeRaidState{
		RaidKey: 23<<16 | 19,
		Started: true,
		Members: []runtimeRaidMemberState{{CharID: 19}},
		Battle: &runtimeRaidBattle{
			InstanceID:     "00112233445566778899aabbccddeeff",
			Mode:           1,
			Phase:          0,
			ChannelID:      23,
			ChannelType:    23,
			MemberAccounts: map[uint16]string{19: "account-1"},
		},
	}
	session := &gameSession{
		selectedCharacterID: 19,
		accountID:           "account-1",
		channel:             channelcatalog.Channel{ID: 23, Type: 23},
	}
	service := &Service{raids: map[uint32]*runtimeRaidState{state.RaidKey: state}}
	captured := *state
	target := currentRaidMoviePromptTarget{
		raidKey:    state.RaidKey,
		instanceID: state.Battle.InstanceID,
		phase:      state.Battle.Phase,
	}

	b.Run("deep_clone", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			latest, err := service.latestCurrentRaidProjectionState(session, captured)
			if err != nil {
				b.Fatal(err)
			}
			raidMovieBenchmarkState = latest
		}
	})
	b.Run("read_only_mode", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			mode, err := service.latestCurrentRaidMovieLiveMode(session, target)
			if err != nil {
				b.Fatal(err)
			}
			raidMovieBenchmarkMode = mode
		}
	})
}
