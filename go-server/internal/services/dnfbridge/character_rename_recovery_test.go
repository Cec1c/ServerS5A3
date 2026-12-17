package dnfbridge

import (
	"context"
	"strings"
	"testing"

	"longheng.io/server/internal/modules/dnf/characterdata"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestRenameRecoveryFromRoster(t *testing.T) {
	for _, old := range []string{"鬼泣未二觉测试", "剑魔增幅31测试", "bad name", "x", "", strings.Repeat("长", 18)} {
		t.Run(old, func(t *testing.T) {
			fixture := newBridge135Fixture(t, "official-24.9")
			row := fixture.record(t)
			row.Name, row.Stats = old, nil
			if err := fixture.repos.Character.Save(context.Background(), row); err != nil {
				t.Fatal(err)
			}
			fixture.service.rememberCurrentRenameRoster(fixture.session, []repo.CharacterRecord{row})
			if !currentCharacterRenamePending(row) || currentCharacterRenameSelectionAllowed(row) == nil {
				t.Error("missing mandatory rename")
			}
			var writer packetWriter
			writer.writeByte(0)
			writer.writeRawDstr(rosterRawNameBytes(row))
			writer.writeRawDstr([]byte("test11"))
			writer.writeByte(4)
			for range 2 {
				fixture.conn.write.Reset()
				fixture.dispatch(t, writer.bytes())
				requireBridge135Ack(t, fixture.conn, []byte{1})
			}
			after := fixture.record(t)
			if after.Name != "test11" || currentCharacterRenamePending(after) {
				t.Fatal(after)
			}
			fixture.conn.write.Reset()
			fixture.dispatch(t, bridge135Body(t, 0, old, "test22", 1))
			requireBridge135Ack(t, fixture.conn, []byte{0, 1})
		})
	}
}

func TestRenameCardThroughSelector(t *testing.T) {
	for _, name := range []string{"摇一摇测试名", "test12345678"} {
		t.Run(name, func(t *testing.T) {
			service, session, stores := renamePhysicalFixture(t)
			if err := service.handleGameCommand(session, 1, 509, []byte{65, 0}); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			row, found, err := stores.Character.Load(ctx, "19")
			if err != nil || !found || session.selectedCharacterID != 0 || !currentCharacterRenamePending(row) {
				t.Fatal(row, err)
			}
			if err := service.sendUpperGetUserInfoRosterBootstrapEnvelope(session, "upper"); err != nil {
				t.Fatal(err)
			}
			conn := &bufferConn{}
			session.conn = conn
			for _, candidate := range []string{"", "1234567890123", "😀", "bad name", name, name} {
				conn.write.Reset()
				if err := service.handleGameCommand(session, 1, 135, bridge135Body(t, 0, row.Name, candidate, 1)); err != nil {
					t.Fatal(err)
				}
				if candidate != name {
					requireBridge135Ack(t, conn, []byte{0, 0x14})
				} else {
					requireBridge135Ack(t, conn, []byte{1})
				}
			}
			saved, _, err := stores.Character.Load(ctx, "19")
			if len(session.currentRenameRoster) != 1 || session.currentRenameRoster[0].Name != name || currentCharacterRenamePending(session.currentRenameRoster[0]) {
				t.Fatal("stale selector after successful rename")
			}
			if err != nil || saved.Name != name || saved.Stats[characterdata.RenameEntitlementStat] != 0 || !service.currentRenameSelectionStillCurrent(ctx, session, saved) {
				t.Fatal(saved, err)
			}
			bag, _, err := stores.Inventory.Load(ctx, "19")
			if err != nil || bag.Slots["0:65"].Count != 1 {
				t.Fatal(bag, err)
			}
			reconnected, fresh, _ := newChannelReconnectTest(t)
			reconnected.options.currentClientVersion = "official-24.9"
			reconnected.options.gameUpperBodyCodec = gameUpperBodyCodecPlain
			reconnected.repositoryProvider = func() (repo.Group, bool) { return stores, true }
			fresh.accountID, fresh.accountFromToken, fresh.loginPacketSeen = session.accountID, true, true
			if err := reconnected.sendUpperGetUserInfoRosterBootstrapEnvelope(fresh, "upper"); err != nil {
				t.Fatal(err)
			}
			if err := reconnected.sendUpperCSharpSelectInit(fresh, []byte{0, 0}); err != nil {
				t.Fatal(err)
			}
			if fresh.selectedCharacterID != 19 || len(fresh.currentRenameRoster) != 1 || fresh.currentRenameRoster[0].Name != name {
				t.Fatal("reconnect", fresh.selectedCharacterID, fresh.currentRenameRoster)
			}
		})
	}
}
