package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/adventuregroup"
	"longheng.io/server/internal/modules/dnf/progression"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestRealPVFAdventureCapsuleClaimsPreviewAwardAndAtomicFailure(t *testing.T) {
	split16 := func(t *testing.T, data []byte) []dnfproto.ChannelPacket {
		t.Helper()
		var packets []dnfproto.ChannelPacket
		for len(data) > 0 {
			var packet dnfproto.ChannelPacket
			packet, data = splitGameServerUpperPacketWithHeader(t, data, 16)
			packets = append(packets, packet)
		}
		return packets
	}
	archive := real90DropArchive(t)
	ctx := context.Background()
	tables, err := progression.Load(ctx, archive)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := tables.ThresholdToNext(67)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                                 string
		stock                                uint64
		claims                               int
		award                                uint32
		remaining                            uint64
		level                                int
		invalidBody, skillMismatch, failSave bool
	}{
		{name: "ten_continuous_claims", stock: 1_169_149_500, claims: 10, award: 10_000_000, level: 68},
		{name: "partial_three_steps", stock: 35_074_492, claims: 1, award: 3_000_000, remaining: 7, level: 68},
		{name: "recover_reported_balance", stock: 1_157_458_005, claims: 1, award: 10_000_000, remaining: 1_040_543_055, level: 68},
		{name: "below_step", stock: 11_691_494, claims: 1, remaining: 11_691_494, level: 68},
		{name: "below_level", stock: 116_914_950, claims: 1, remaining: 116_914_950, level: 49},
		{name: "above_level", stock: 116_914_950, claims: 1, remaining: 116_914_950, level: 87},
		{name: "invalid_request", stock: 116_914_950, claims: 1, remaining: 116_914_950, level: 68, invalidBody: true},
		{name: "unsynchronized_skill", stock: 116_914_950, claims: 1, remaining: 116_914_950, level: 68, skillMismatch: true},
		{name: "account_write_rollback", stock: 116_914_950, claims: 1, remaining: 116_914_950, level: 68, failSave: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, repos, _ := prepareDungeonDeathBurstTest(t, false)
			s.initialEquipmentArchive = archive
			s.adventureGroupTable, err = adventuregroup.LoadComplete(ctx, archive)
			if err != nil {
				t.Fatal(err)
			}
			config := s.adventureGroupTable.Runtime()
			if config.Capsule.MinimumExperience != 11_691_495 || config.Capsule.MaximumExperience != 116_914_950 || config.Capsule.GrantedExperience != 1_000_000 {
				t.Fatalf("PVF capsule contract changed: %+v", config.Capsule)
			}
			s.options.gameUpperHeader = gameUpperHeaderServer16
			c, _, _ := repos.Character.Load(ctx, "99")
			c.Level = tc.level
			c.Stats = map[string]int64{"exp": int64(entry)}
			if err := repos.Character.Save(ctx, c); err != nil {
				t.Fatal(err)
			}
			skill, _, _ := repos.Skill.Load(ctx, "99")
			skill.Points.SyncedLevel = tc.level
			if tc.skillMismatch {
				skill.Points.SyncedLevel--
			}
			if err := repos.Skill.Save(ctx, skill); err != nil {
				t.Fatal(err)
			}
			p.dungeon.runtime.Character = dnfrepo.CloneCharacter(c)
			state := adventuregroup.RuntimeState{GrowthExperience: tc.stock}
			state.Normalize(config, s.gameplayNow())
			encoded, err := state.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			if err := repos.Account.Save(ctx, dnfrepo.AccountRecord{AccountID: "account-1", Metadata: map[string]string{adventuregroup.RuntimeStateMetadataKey: encoded}}); err != nil {
				t.Fatal(err)
			}
			if tc.failSave {
				repos.CharacterSettlement = failingCapsuleSettlement{repos.CharacterSettlement}
				s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
			}
			wire := p.conn.(*bufferConn)
			remaining := tc.stock
			for i := 0; i < tc.claims; i++ {
				wire.write.Reset()
				if err := s.handleCurrentRequestAdventureInfo(p, []byte{99, 0}); err != nil {
					t.Fatal(err)
				}
				frames := split16(t, wire.write.Bytes())
				if len(frames) != 1 || frames[0].Header.MsgID != 1401 || frames[0].Body[0] != 1 {
					t.Fatalf("unexpected info response; packet count=%d", len(frames))
				}
				preview := binary.LittleEndian.Uint32(frames[0].Body[1+18+7416:])
				if tc.award > 0 && preview != tc.award {
					t.Fatalf("preclaim preview=%d award=%d", preview, tc.award)
				}
				wire.write.Reset()
				var body []byte
				if tc.invalidBody {
					body = []byte{1}
				}
				if err := s.handleCurrentAdventureGrowthCapsule(p, body); err != nil {
					t.Fatal(err)
				}
				frames = split16(t, wire.write.Bytes())
				if len(frames) == 0 || frames[0].Header.MsgID != 1496 || frames[0].Header.Classification != 1 {
					t.Fatalf("missing ACK; packet count=%d", len(frames))
				}
				if tc.award == 0 {
					if len(frames) != 1 || !bytes.Equal(frames[0].Body, []byte{0, 1}) {
						t.Fatalf("unexpected failure response; packet count=%d", len(frames))
					}
				} else {
					remaining -= uint64(tc.award/1_000_000) * 11_691_495
					if len(frames) != 3 || !bytes.Equal(frames[0].Body, []byte{1}) || frames[1].Header.MsgID != 37 || frames[1].Header.Classification != 0 || frames[2].Header.MsgID != 1339 || frames[2].Header.Classification != 0 {
						t.Fatalf("unexpected success order; packet count=%d", len(frames))
					}
					if len(frames[1].Body) != 87 || binary.LittleEndian.Uint32(frames[1].Body[1:]) != entry+uint32(i+1)*tc.award {
						t.Fatal("op37 experience differs from awarded amount")
					}
					raw := frames[2].Body[18:]
					wantNext := uint32(0)
					if remaining >= 116_914_950 {
						wantNext = 10_000_000
					} else {
						wantNext = uint32(remaining/11_691_495) * 1_000_000
					}
					if binary.LittleEndian.Uint64(raw[7408:]) != remaining || binary.LittleEndian.Uint32(raw[7416:]) != wantNext {
						t.Fatal("op1339 balance/next preview differs")
					}
				}
				loaded, _, _ := repos.Character.Load(ctx, "99")
				if loaded.Stats["exp"] != int64(entry)+int64(i+1)*int64(tc.award) {
					t.Fatalf("actual reward differs: %+v", loaded)
				}
			}
			a, _, _ := repos.Account.Load(ctx, "account-1")
			loaded, err := adventuregroup.ParseRuntimeState(a, config, s.gameplayNow())
			if err != nil || loaded.GrowthExperience != tc.remaining {
				t.Fatalf("balance=%+v err=%v", loaded, err)
			}
			finalSkill, _, _ := repos.Skill.Load(ctx, "99")
			if tc.award == 0 && !reflect.DeepEqual(skill.Points, finalSkill.Points) {
				t.Fatal("failed claim changed skill points")
			}
			if p.dungeon.runtime.Character.Stats["exp"] != int64(entry)+int64(tc.claims)*int64(tc.award) {
				t.Fatal("dungeon snapshot differs from committed experience")
			}
		})
	}
}
