package dnfbridge

import (
	"fmt"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

// NOTI599 operates only on the receiving client's movie controller. Fixed
// v157's complete handler and common NOTI tail read no body. The native prompt
// callback can later send 659/1; merely sending this prompt is not completion.
func (s *Service) sendCurrentRaidMovieSkipPrompt(session *gameSession, target currentRaidMoviePromptTarget, op uint16) error {
	o := &session.raidProjection
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failed {
		return fmt.Errorf("raid movie transport previously failed")
	}
	mode, err := s.latestCurrentRaidMovieLiveMode(session, target)
	if err != nil {
		return err
	}
	identity := currentRaidProjectionIdentity{InstanceID: target.instanceID, Phase: target.phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	if !o.resultSent || o.resultIdentity != identity || !s.currentRaidAuthenticated(session) {
		return raid.ErrRewardOwnership
	}
	if o.movieIdentity != identity {
		o.movieIdentity, o.moviePromptSent, o.movieCompleted = identity, false, false
		o.moviePromptAt = time.Time{}
	}
	packets := []currentAntonRewardPacket{{opcode: op, class: 1, body: []byte{1}}}
	now := s.currentRaidFailurePresentationNow()
	// NOTI599's native movie prompt silently does nothing until its movie
	// window exists. Success or failure input can arrive before it is ready;
	// a successful socket write is not a client completion receipt. Allow a
	// bounded retry on later input. Only the actual completion request may
	// release the movie stage; retries do not create reward eligibility.
	retry := o.moviePromptSent && !now.Before(o.moviePromptAt.Add(time.Second))
	prompt := !target.partyAlreadyOpen && !o.movieCompleted && (!o.moviePromptSent || retry)
	if prompt {
		packets = append(packets, currentAntonRewardPacket{opcode: 599})
	}
	for _, packet := range packets {
		if err := s.sendGameUpperRawClassCodec(session, packet.opcode, packet.body, packet.class, true); err != nil {
			// A partially written frame cannot be retried on this stream. A new
			// connection has its own prompt state and may request it afresh.
			o.failed = true
			if session.conn != nil {
				_ = session.conn.Close()
			}
			return err
		}
		if packet.opcode == 599 {
			o.moviePromptSent = true
			o.moviePromptAt = now
		}
	}
	if prompt {
		s.logInfo("dnfbridge raid movie stage", "kind", "game-raid-movie-stage", "char_id", identity.CharID, "instance_id", identity.InstanceID, "mode", mode, "phase", identity.Phase, "stage", 0, "prompt_written", true)
	}
	return nil
}

type currentRaidMoviePromptTarget struct {
	raidKey          uint32
	instanceID       string
	phase            byte
	partyAlreadyOpen bool
}

// latestCurrentRaidMovieLiveMode validates the captured projection against the
// live raid without cloning any members, dungeon state, reward flows or cards.
// The caller serializes the socket projection; the aggregate mutex is held only
// while comparing the small identity fields and reading Battle.Mode.
func (s *Service) latestCurrentRaidMovieLiveMode(session *gameSession, target currentRaidMoviePromptTarget) (byte, error) {
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	live, err := s.currentRaidLiveProjectionLocked(session, currentRaidProjectionExpectation{
		RaidKey:        target.raidKey,
		InstanceID:     target.instanceID,
		Phase:          target.phase,
		MatchIdentity:  true,
		RequireStarted: true,
	})
	if err != nil {
		return 0, err
	}
	return live.Battle.Mode, nil
}
