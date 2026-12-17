package dnfbridge

import (
	"encoding/binary"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/raid"
)

func TestCurrentRaidBuffSystemCastBroadcastCooldownAndEffects(t *testing.T) {
	svc := &Service{
		options: options{currentClientVersion: "official-24.9"},
		raids:   map[uint32]*runtimeRaidState{},
	}

	now := time.Now().Truncate(time.Second)
	enterAfter := now.Add(-10 * time.Second)
	deadline := enterAfter.Add(2400 * time.Second)
	battle := &runtimeRaidBattle{
		InstanceID:  "inst-buff-1",
		Mode:        1,
		ChannelID:   23,
		ChannelType: dnfenum.RaidChannelType,
		Phase:       0,
		StartedAt:   enterAfter.Add(-3 * time.Second),
		EnterAfter:  enterAfter,
		Deadline:    deadline,
		Configuration: raid.BattleConfiguration{
			StartDelaySeconds: 3,
			PhaseLimitSeconds: []uint32{2400, 1200},
		},
		MemberAccounts: map[uint16]string{3: "acc-leader", 2: "acc-member"},
		Participation: map[uint16]currentRaidParticipation{
			3: {RunID: "run-a", DungeonID: 210, Phase: 0},
			2: {RunID: "run-b", DungeonID: 210, Phase: 0},
		},
		RunCoins: map[string]uint32{"run-a": 3, "run-b": 2},
	}
	state := &runtimeRaidState{
		RaidKey:  101,
		LeaderID: 3,
		Started:  true,
		Members: []runtimeRaidMemberState{
			{CharID: 3, GroupIndex: 1, SlotOrder: 0},
			{CharID: 2, GroupIndex: 1, SlotOrder: 1},
		},
		Battle: battle,
	}
	svc.raids[state.RaidKey] = state

	leaderSess := &gameSession{
		selectedCharacterID: 3,
		accountID:           "acc-leader",
		channel:             channelcatalog.Channel{ID: 23, Type: dnfenum.RaidChannelType},
	}
	memberSess := &gameSession{
		selectedCharacterID: 2,
		accountID:           "acc-member",
		channel:             channelcatalog.Channel{ID: 23, Type: dnfenum.RaidChannelType},
	}

	// 1. Non-leader cannot cast raid buff.
	restoreBody := []byte{raid.RaidBuffRestore, 0x01, 0x00, 0x03, 0x00}
	if err := svc.handleCurrentRaidBuffSystem(memberSess, uint16(dnfenum.CmdPacketRaidBuffSystem), restoreBody); err != nil {
		t.Fatalf("non-leader call returned err: %v", err)
	}
	if len(battle.ActiveBuffs) != 0 {
		t.Fatalf("non-leader must not apply buff, got %+v", battle.ActiveBuffs)
	}

	// 2. Leader casts RESTORE on char 3 (who shares GroupIndex=1 with char 2 in a separate run-b).
	// Expect entryGroup=0 (isolated to char 3 so run-b does not falsely match by groupNumber==1).
	if err := svc.handleCurrentRaidBuffSystem(leaderSess, uint16(dnfenum.CmdPacketRaidBuffSystem), restoreBody); err != nil {
		t.Fatalf("leader restore returned err: %v", err)
	}
	entry, ok := battle.ActiveBuffs[raid.RaidBuffRestore]
	if !ok {
		t.Fatalf("expected restore buff recorded")
	}
	if entry.GroupNumber != 0 || entry.TargetCharID != 3 {
		t.Fatalf("shared-group solo restore entry = %+v, want group=0 char=3", entry)
	}
	if entry.ActiveEndUnix <= uint32(now.Unix()) || entry.CooldownEndUnix <= entry.ActiveEndUnix {
		t.Fatalf("invalid restore timestamps: %+v", entry)
	}
	prevVer := battle.ProgressVersion

	// 3. Re-casting RESTORE during cooldown must be rejected without bumping version.
	if err := svc.handleCurrentRaidBuffSystem(leaderSess, uint16(dnfenum.CmdPacketRaidBuffSystem), restoreBody); err != nil {
		t.Fatalf("cooldown restore returned err: %v", err)
	}
	if battle.ProgressVersion != prevVer {
		t.Fatalf("cooldown cast bumped ProgressVersion %d -> %d", prevVer, battle.ProgressVersion)
	}

	// 4. Leader casts INCREASE COIN on char 3 -> reduces run-a RunCoins from 3 -> 0 (clamped) and leaves run-b untouched.
	coinBody := []byte{raid.RaidBuffIncreaseCoin, 0x01, 0x00, 0x03, 0x00}
	if err := svc.handleCurrentRaidBuffSystem(leaderSess, uint16(dnfenum.CmdPacketRaidBuffSystem), coinBody); err != nil {
		t.Fatalf("leader coin buff returned err: %v", err)
	}
	if battle.RunCoins["run-a"] != 0 || battle.RunCoins["run-b"] != 2 {
		t.Fatalf("RunCoins = %+v, want run-a=0 run-b=2", battle.RunCoins)
	}

	// 5. Leader casts INCREASE TIME -> GroupNumber=0xFFFF, Deadline & PhaseLimitSeconds[0] both increase by +300s.
	timeBody := []byte{raid.RaidBuffIncreaseTime, 0x01, 0x00, 0x03, 0x00}
	if err := svc.handleCurrentRaidBuffSystem(leaderSess, uint16(dnfenum.CmdPacketRaidBuffSystem), timeBody); err != nil {
		t.Fatalf("leader time buff returned err: %v", err)
	}
	timeEntry := battle.ActiveBuffs[raid.RaidBuffIncreaseTime]
	if timeEntry.GroupNumber != raid.RaidBuffAllGroups || timeEntry.TargetCharID != 0 {
		t.Fatalf("raid-wide time entry = %+v, want group=0xffff char=0", timeEntry)
	}
	if got := battle.Deadline.Sub(deadline); got != 300*time.Second {
		t.Fatalf("deadline delta = %v, want 300s", got)
	}
	if battle.Configuration.PhaseLimitSeconds[0] != 2700 {
		t.Fatalf("PhaseLimitSeconds[0] = %d, want 2700", battle.Configuration.PhaseLimitSeconds[0])
	}
	if battle.Deadline.Sub(battle.EnterAfter) != time.Duration(battle.Configuration.PhaseLimitSeconds[0])*time.Second {
		t.Fatalf("deadline/PhaseLimitSeconds invariant violated")
	}

	// 6. Verify NOTI 633 packet encodes all 3 active buffs in ascending buffType order (0, 3, 4).
	pkt, sig, has, err := currentRaidBuffStatusPacket(*state)
	if err != nil || !has || sig == ([32]byte{}) {
		t.Fatalf("currentRaidBuffStatusPacket has=%v err=%v", has, err)
	}
	if pkt.opcode != raid.RaidBuffStatusMsgID {
		t.Fatalf("opcode = %d, want %d", pkt.opcode, raid.RaidBuffStatusMsgID)
	}
	if pkt.body[0] != 3 {
		t.Fatalf("bucketCount = %d, want 3", pkt.body[0])
	}
	if pkt.body[1] != raid.RaidBuffIncreaseTime || binary.LittleEndian.Uint16(pkt.body[3:5]) != raid.RaidBuffAllGroups {
		t.Fatalf("bucket0 = %x", pkt.body[1:15])
	}
}
