package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"testing"
	"time"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestGoldenGrowthCapsuleDispatchRealPVF(t *testing.T) {
	if os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE") == "" {
		t.Skip("需要当前真实PVF")
	}
	const capsuleID = 490702738
	for _, tc := range []struct {
		name    string
		item    int64
		level   int
		branch  uint32
		seria   bool
		expired bool
		success bool
	}{
		{name: "native level 85", item: capsuleID, level: 10, branch: 1, seria: true, success: true},
		{name: "above usable level", item: capsuleID, level: 11, branch: 1, seria: true},
		{name: "wrong scene", item: capsuleID, level: 10, branch: 1},
		{name: "full width branch", item: capsuleID, level: 10, branch: 257, seria: true},
		{name: "unknown profession branch", item: capsuleID, level: 10, branch: 15, seria: true},
		{name: "expired instance", item: capsuleID, level: 10, branch: 1, seria: true, expired: true},
		{name: "other item", item: 990029201, level: 10, seria: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, g, tables := levelUpTicketBridgeFixture(t, tc.item, tc.level)
			ctx := context.Background()
			if tc.seria {
				p.townPositionSnapshot.TownID, p.townPositionSnapshot.AreaID = 38, 1
				c, _, err := g.Character.Load(ctx, "29")
				if err != nil {
					t.Fatal(err)
				}
				c.Stats["town_id"], c.Stats["area_id"] = 38, 1
				if err := g.Character.Save(ctx, c); err != nil {
					t.Fatal(err)
				}
			}
			if tc.expired || tc.success {
				bag, _, err := g.Inventory.Load(ctx, "29")
				if err != nil {
					t.Fatal(err)
				}
				stack := bag.Slots["0:4"]
				if tc.expired {
					stack.ExpireAt = s.gameplayNow().Add(-time.Hour)
				} else {
					stack.Count = 2
				}
				bag.Slots["0:4"] = stack
				if err := g.Inventory.Save(ctx, bag); err != nil {
					t.Fatal(err)
				}
			}
			if err := g.Quest.Save(ctx, repo.QuestRecord{CharacterID: "29", States: map[int64]repo.QuestState{
				3156: {Status: "completed", UpdatedAt: s.gameplayNow().Add(-time.Hour)},
			}}); err != nil {
				t.Fatal(err)
			}
			before := levelUpTicketBridgeSnapshot(t, g)
			body := make([]byte, 19)
			binary.LittleEndian.PutUint16(body, 4)
			binary.LittleEndian.PutUint32(body[7:], 190)
			binary.LittleEndian.PutUint32(body[11:], tc.branch)
			handled, err := s.handleAlignedGameCommand(p, 1, 515, body)
			if err != nil || !handled {
				t.Fatalf("handled=%v err=%v", handled, err)
			}
			ack, rest := splitCurrentGameServerUpperPacketAuto(t, p.conn.(*bufferConn).write.Bytes())
			if ack.Header.MsgID != 515 || ack.Header.Classification != 1 || len(ack.Body) == 0 {
				t.Fatalf("unexpected capsule response: %+v %x", ack.Header, ack.Body)
			}
			if !tc.success {
				if ack.Body[0] != 0 || len(rest) != 0 || !reflect.DeepEqual(before, levelUpTicketBridgeSnapshot(t, g)) {
					t.Fatalf("rejected request changed state or returned success: %x", ack.Body)
				}
				return
			}
			if want := []byte{1, 4, 0, 0, 190, 0, 0, 0}; !reflect.DeepEqual(ack.Body, want) {
				t.Fatalf("success body=%x want=%x", ack.Body, want)
			}
			c, _, _ := g.Character.Load(ctx, "29")
			bag, _, _ := g.Inventory.Load(ctx, "29")
			skill, _, _ := g.Skill.Load(ctx, "29")
			exp, err := tables.ThresholdToNext(84)
			if err != nil {
				t.Fatal(err)
			}
			if c.Level != 85 || c.Stats["exp"] != int64(exp) || c.Stats["grow_type"] != 1 || skill.Points.SyncedLevel != 85 {
				t.Fatalf("level=%d exp=%d grow=%d skill points=%+v", c.Level, c.Stats["exp"], c.Stats["grow_type"], skill.Points)
			}
			if bag.Slots["0:4"].Count != 1 || bag.Slots["0:5"].Count != 8 {
				t.Fatalf("unexpected inventory after capsule: %+v", bag.Slots)
			}
			if !reflect.DeepEqual(before[3], levelUpTicketBridgeSnapshot(t, g)[3]) {
				t.Fatal("capsule changed task history")
			}
			var actors [][]byte
			for len(rest) > 0 {
				frame, next := splitCurrentGameServerUpperPacketAuto(t, rest)
				if frame.Header.MsgID == 2 {
					actors = append(actors, frame.Body)
				}
				rest = next
			}
			assertLevelUpTicketActorSnapshots(t, s, p, c, actors)

			committed := levelUpTicketBridgeSnapshot(t, g)
			p.conn.(*bufferConn).write.Reset()
			handled, err = s.handleAlignedGameCommand(p, 1, 515, body)
			if err != nil || !handled {
				t.Fatalf("repeat handled=%v err=%v", handled, err)
			}
			ack, rest = splitCurrentGameServerUpperPacketAuto(t, p.conn.(*bufferConn).write.Bytes())
			if len(ack.Body) == 0 || ack.Body[0] != 0 || len(rest) != 0 ||
				!reflect.DeepEqual(committed, levelUpTicketBridgeSnapshot(t, g)) {
				t.Fatal("repeated request changed the committed settlement")
			}
		})
	}
}

func TestGoldenGrowthCapsuleDefinitionScope(t *testing.T) {
	const path = "stackable/cash/chn_490702738.stk"
	const base = "[stackable type] `[etc]` 0\n[action type] `[jumping lv]`\n[increase status type] `[levelUpByTable]` 1 10 85\n[maximum level] 10\n[attach type] `[account]`\n[usable job] `[all]`\n[action usable place] `[seria room]`\n"
	for _, tc := range []struct {
		name  string
		item  int64
		extra string
		valid bool
	}{
		{name: "native table", item: 490702738, valid: true},
		{name: "unrelated item", item: 990029201},
		{name: "private target", item: 490702738, extra: "[private level target] 90\n"},
		{name: "duplicate limit", item: 490702738, extra: "[maximum level] 89\n"},
		{name: "unhandled restriction", item: 490702738, extra: "[action usable condition] `[guildmember]`\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := dnfpvf.Parse(path, base+tc.extra)
			if err != nil {
				t.Fatal(err)
			}
			d, _, err := currentGoldenGrowthDefinition(tc.item, doc)
			if (err == nil) != tc.valid {
				t.Fatalf("definition=%+v err=%v", d, err)
			}
			if tc.valid && (d.MinimumLevel != 1 || d.MaximumLevel != 10 || d.TargetLevel != 85) {
				t.Fatalf("wrong native table: %+v", d)
			}
		})
	}
}
