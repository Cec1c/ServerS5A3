package dnfbridge

import (
	"context"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestUpgradePotionCharacterLifecycle(t *testing.T) {
	now := experiencePotionProjectionTestNow()
	const item = 490001534
	const base = "upgrade_rate_buff_amplify_"
	f := newExperiencePotionProjectionTestFixture(t, 19, 1, map[string]int64{
		base + "item_id": item, base + "bonus": 10000, base + "until_unix": now.Unix() + 60, "gold": 87,
	})
	if err := f.repositories.Character.Save(context.Background(), repo.CharacterRecord{CharacterID: "20", AccountID: experiencePotionProjectionTestAccount, Level: 90}); err != nil {
		t.Fatal(err)
	}
	assert := func(left uint32) {
		t.Helper()
		f.send(t)
		packets := experiencePotionProjectionTestPackets(t, f.conn)
		if len(packets) != 1 {
			t.Fatalf("character %d: got %d effect packets, want one", f.session.selectedCharacterID, len(packets))
		}
		assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[0]), experiencePotionProjectionTestRow{itemID: item, remaining: left})
	}
	assert(60)
	f.queue.now = now.Add(3 * time.Second)
	f.service.resetGameSessionForCharacterSelect(f.session)
	f.service.bindGameSessionCharacter(f.session, 19)
	assert(57)
	f.service.resetGameSessionForCharacterSelect(f.session)
	f.service.bindGameSessionCharacter(f.session, 20)
	assert(0)
	f.service.resetGameSessionForCharacterSelect(f.session)
	f.service.bindGameSessionCharacter(f.session, 19)
	assert(57)
	f.reconnect(t, 19, 5)
	f.queue.now = now.Add(59*time.Second + 950*time.Millisecond)
	assert(1)
	f.reconnect(t, 19, 6)
	f.queue.now = now.Add(time.Minute)
	f.send(t)
	if f.conn.write.Len() != 0 {
		t.Fatal("restored expired potion on fresh login")
	}
	c, found, err := f.repositories.Character.Load(context.Background(), "19")
	if err != nil || !found || len(c.Stats) != 1 || c.Stats["gold"] != 87 {
		t.Fatalf("expired ledger was not pruned: %+v %v", c.Stats, err)
	}
}

func TestUpgradePotionSelectTownTailRestoresBothModes(t *testing.T) {
	s, session := newDeferredTailResumeFixture(t)
	g, _ := s.repositoryGroup()
	ctx := context.Background()
	c, found, err := g.Character.Load(ctx, "29")
	if err != nil || !found {
		t.Fatalf("character missing: %v", err)
	}
	q := newFakeCurrentDungeonDeathTimerQueue()
	q.now = experiencePotionProjectionTestNow()
	s.gameplayTimers = q
	session.accountID = c.AccountID
	session.characterGeneration = 1
	s.gameSessions = map[uint16]*gameSession{29: session}
	c.Stats["upgrade_rate_buff_reinforce_source_2600025_until_unix"] = q.now.Unix() + 17
	c.Stats["upgrade_rate_buff_reinforce_source_2600025_bonus"] = 10000
	c.Stats["upgrade_rate_buff_amplify_source_490001534_until_unix"] = q.now.Unix() + 98
	c.Stats["upgrade_rate_buff_amplify_source_490001534_bonus"] = 10000
	if err := g.Character.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.sendDeferredSelectSceneTail(session, "test_upgrade_potion_restore"); err != nil {
		t.Fatal(err)
	}
	wire := session.conn.(*bufferConn).write.Bytes()
	var effects int
	for len(wire) > 0 {
		p, rest := splitCurrentGameServerUpperPacketAuto(t, wire)
		wire = rest
		if p.Header.Classification == 0 && p.Header.MsgID == 174 {
			effects++
			assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, p),
				experiencePotionProjectionTestRow{2600025, 17}, experiencePotionProjectionTestRow{490001534, 98})
		}
	}
	if effects != 1 {
		t.Fatalf("town tail sent %d effect packets", effects)
	}
}

func TestUpgradePotionWeakerUseClearsAckIconBeforeRestoringWinner(t *testing.T) {
	now := experiencePotionProjectionTestNow()
	f := newExperiencePotionProjectionTestFixture(t, 19, 1, map[string]int64{
		"upgrade_rate_buff_reinforce_source_10007343_until_unix": now.Unix() + 30,
		"upgrade_rate_buff_reinforce_source_10007343_bonus":      10000,
		"upgrade_rate_buff_reinforce_source_2600025_until_unix":  now.Unix() + 600,
		"upgrade_rate_buff_reinforce_source_2600025_bonus":       5000,
	})
	if err := f.service.sendCurrentPotionEffects(f.session, 2600025); err != nil {
		t.Fatal(err)
	}
	packets := experiencePotionProjectionTestPackets(t, f.conn)
	if len(packets) != 2 {
		t.Fatalf("got %d packets", len(packets))
	}
	assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[0]), experiencePotionProjectionTestRow{2600025, 0})
	assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[1]), experiencePotionProjectionTestRow{10007343, 30})
	f.queue.now = now.Add(30 * time.Second)
	f.send(t)
	packets = experiencePotionProjectionTestPackets(t, f.conn)
	if len(packets) != 2 {
		t.Fatalf("fallback got %d packets", len(packets))
	}
	assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[0]), experiencePotionProjectionTestRow{10007343, 0})
	assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[1]), experiencePotionProjectionTestRow{2600025, 570})
}

func TestUpgradePotionReturnSelectClearsBeforeOp7Ack(t *testing.T) {
	now := experiencePotionProjectionTestNow()
	f := newExperiencePotionProjectionTestFixture(t, 19, 1, map[string]int64{
		"upgrade_rate_buff_amplify_source_490001534_until_unix": now.Unix() + 50,
		"upgrade_rate_buff_amplify_source_490001534_bonus":      10000,
	})
	f.send(t)
	f.conn.write.Reset()
	if err := f.service.handleUpperReturnSelectCharacter(f.session, nil); err != nil {
		t.Fatal(err)
	}
	packets := experiencePotionProjectionTestPackets(t, f.conn)
	if len(packets) != 2 || packets[1].Header.Classification != 1 || packets[1].Header.MsgID != 7 {
		t.Fatalf("op7 packets: %+v", packets)
	}
	assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[0]), experiencePotionProjectionTestRow{490001534, 0})
	f.reconnect(t, 19, 7)
	f.queue.now = now.Add(7 * time.Second)
	f.send(t)
	packets = experiencePotionProjectionTestPackets(t, f.conn)
	if len(packets) != 1 {
		t.Fatalf("restore packet count %d", len(packets))
	}
	assertExperiencePotionProjectionRows(t, decodeExperiencePotionProjection174(t, packets[0]), experiencePotionProjectionTestRow{490001534, 43})
}
