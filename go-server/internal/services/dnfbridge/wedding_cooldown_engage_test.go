package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/modules/dnf/wedding"
	"longheng.io/server/internal/modules/dnf/worldmap"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestWeddingConsentFailureCodeMapsEngageCooldownToNative72983(t *testing.T) {
	if got := currentWeddingConsentFailureCode(1, wedding.ErrCooldown); got != -6 {
		t.Fatalf("op1 ErrCooldown code=%d want -6 (dstr 72983)", got)
	}
	if got := currentWeddingConsentFailureCode(1, wedding.ErrEligibility); got != -3 {
		t.Fatalf("op1 ErrEligibility code=%d want -3 (dstr 72781)", got)
	}
	if got := currentWeddingConsentFailureCode(1, wedding.ErrState); got != -1 {
		t.Fatalf("op1 ErrState code=%d want -1", got)
	}
}

func TestRealPVFWeddingEngageCooldownReturnsNativeCodeMinus6NotPlayerNotFound(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("real PVF required")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	towns, err := town.Load(context.Background(), archive, town.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var priestTown, priestArea byte
	priestFound := false
findPriest:
	for _, location := range towns.Towns() {
		if location.ID < 0 || location.ID > 255 {
			continue
		}
		for _, area := range location.Areas {
			if area.ID < 0 || area.ID > 255 {
				continue
			}
			placement, err := worldmap.LoadTownPlacementMap(archive, area.MapPath)
			if err != nil {
				continue
			}
			for _, npc := range placement.NPCs {
				if npc.NPCID == 20013 {
					priestTown, priestArea, priestFound = byte(location.ID), byte(area.ID), true
					break findPriest
				}
			}
		}
	}
	if !priestFound {
		t.Fatal("runtime PVF has no town priest placement")
	}
	rules, err := wedding.Load(archive)
	if err != nil {
		t.Fatal(err)
	}
	items, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	newFixture := func(t *testing.T) (*Service, []*gameSession, r.Group) {
		t.Helper()
		s, p, repos := guildFoundationFixture(t)
		s.options.currentClientVersion = "official-24.9"
		s.initialEquipmentArchive = archive
		s.townCatalog = towns
		s.pvfItemCatalog = items
		s.wedding.rules = rules
		s.onlinePlayers = newOnlinePlayerManager()
		for i, peer := range p[:2] {
			peer.channel = channelcatalog.Channel{ID: 10}
			peer.connectionTownActorOwnerChannel, peer.townActorOwnerChannel = 10, 10
			peer.townPositionSnapshot = currentTownPositionSnapshot{CharacterID: peer.selectedCharacterID, TownID: priestTown, AreaID: priestArea, PositionX: 600, PositionY: 250, PositionValid: true}
			s.onlinePlayers.EnterArea(&onlinePlayerInfo{CharacterID: peer.selectedCharacterID, Session: peer, TownID: priestTown, AreaID: priestArea, PositionX: 600, PositionY: 250})
			c, _, _ := repos.Character.Load(context.Background(), string(rune('1'+i)))
			if i == 0 {
				c.Job = "0"
			} else {
				c.Job = "11"
			}
			if err := repos.Character.Save(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			if err := repos.Inventory.Save(context.Background(), r.InventoryRecord{CharacterID: c.CharacterID, Slots: map[string]r.ItemStack{}}); err != nil {
				t.Fatal(err)
			}
			if err := repos.Equipment.Save(context.Background(), r.EquipmentRecord{CharacterID: c.CharacterID, Entries: map[string]r.EquipmentEntry{}}); err != nil {
				t.Fatal(err)
			}
		}
		return s, p, repos
	}

	reqBody := make([]byte, 20)
	binary.LittleEndian.PutUint32(reqBody[13:], 2)
	reqBody[17] = 1

	t.Run("request_rejected_immediately_with_NOTI998_minus6", func(t *testing.T) {
		s, p, repos := newFixture(t)
		target, _, _ := repos.Character.Load(context.Background(), "2")
		if target.Stats == nil {
			target.Stats = map[string]int64{}
		}
		target.Stats["wedding_v1_cooldown_until"] = time.Now().Add(24 * time.Hour).Unix()
		if err := r.SaveCharacterFields(context.Background(), repos.Character, target, r.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		sendCargoWire(t, s, p[0], false, 1032, 1, reqBody)
		ops, bodies := cargoReplies(t, p[0])
		if len(ops) != 2 || ops[0] != 1032 || bodies[0][0] != 0 || ops[1] != 998 || int32(binary.LittleEndian.Uint32(bodies[1][0:4])) != -6 || bodies[1][8] != 1 {
			t.Fatalf("expected silent CMD1032 + NOTI998(op=1,result=-6), got ops=%v bodies=%x", ops, bodies)
		}
		partnerOps, _ := cargoReplies(t, p[1])
		if len(partnerOps) != 0 {
			t.Fatalf("cooldown request must not open partner invitation, got ops=%v", partnerOps)
		}
	})

	t.Run("consent_race_cooldown_returns_minus6_not_minus1", func(t *testing.T) {
		s, p, repos := newFixture(t)
		sendCargoWire(t, s, p[0], false, 1032, 1, reqBody)
		_, _ = cargoReplies(t, p[0])
		_, _ = cargoReplies(t, p[1])

		// Simulate partner entering divorce cooldown before answering consent.
		target, _, _ := repos.Character.Load(context.Background(), "2")
		if target.Stats == nil {
			target.Stats = map[string]int64{}
		}
		target.Stats["wedding_v1_cooldown_until"] = time.Now().Add(24 * time.Hour).Unix()
		if err := r.SaveCharacterFields(context.Background(), repos.Character, target, r.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}

		respBody := make([]byte, 21)
		binary.LittleEndian.PutUint32(respBody[13:], 1)
		respBody[17] = 1
		respBody[20] = 0 // accept
		sendCargoWire(t, s, p[1], false, 1033, 2, respBody)

		opsTo, bodiesTo := cargoReplies(t, p[1])
		if len(opsTo) != 1 || opsTo[0] != 1033 || int32(binary.LittleEndian.Uint32(bodiesTo[0][1:5])) != -6 {
			t.Fatalf("partner CMD1033 want result=-6, got ops=%v bodies=%x", opsTo, bodiesTo)
		}
		opsFrom, bodiesFrom := cargoReplies(t, p[0])
		if len(opsFrom) != 1 || opsFrom[0] != 998 || int32(binary.LittleEndian.Uint32(bodiesFrom[0][0:4])) != -6 {
			t.Fatalf("requester NOTI998 want result=-6, got ops=%v bodies=%x", opsFrom, bodiesFrom)
		}
	})
}
