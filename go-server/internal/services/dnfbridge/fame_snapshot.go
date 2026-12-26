package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	dnfcollectbox "longheng.io/server/internal/modules/dnf/collectbox"
	dnffame "longheng.io/server/internal/modules/dnf/fame"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	fameRulesPathEnv     = "DNFBRIDGE_FAME_RULES_PATH"
	defaultFameRulesPath = "configs/fame_rules.json"

	cfr1FameMagicOffset = 0x1E0
	cfr1FameTotalOffset = 0x1E4
	cfr1FameRankOffset  = 0x1E8
	cfr1FameFlagsOffset = 0x1EA
	cfr1FameCatsOffset  = 0x1EC
	cfr1FameCoreOffset  = 0x1FC
)

func (s *Service) currentFameRules() dnffame.Rules {
	if s == nil {
		return dnffame.DefaultRules()
	}
	s.fameRulesMu.Lock()
	defer s.fameRulesMu.Unlock()
	if s.fameRulesLoaded {
		return s.fameRules
	}
	s.fameRulesLoaded = true
	path := strings.TrimSpace(os.Getenv(fameRulesPathEnv))
	if path == "" {
		if _, err := os.Stat(defaultFameRulesPath); err == nil {
			path = defaultFameRulesPath
		}
	}
	if path != "" {
		rules, err := dnffame.LoadRules(path)
		if err == nil {
			s.fameRules = rules
			s.logPacketEvent("dnf-fame-rules-loaded", "path", path, "version", rules.Version)
			return s.fameRules
		}
		s.logPacketEvent("dnf-fame-rules-load-failed", "path", path, "error", err)
	}
	s.fameRules = dnffame.DefaultRules()
	return s.fameRules
}

func (s *Service) famePartSetID(catalog *pvfDungeonDropCatalog, def dungeonDropItemDefinition) int64 {
	if s == nil || catalog == nil || def.ItemID == 0 || strings.TrimSpace(def.PVFPath) == "" {
		return 0
	}
	s.famePartSetMu.Lock()
	if s.famePartSetCache == nil {
		s.famePartSetCache = make(map[uint32]int64)
	}
	if setID, ok := s.famePartSetCache[def.ItemID]; ok {
		s.famePartSetMu.Unlock()
		return setID
	}
	s.famePartSetMu.Unlock()

	var setID int64
	if text, err := catalog.source.ReadText(def.PVFPath); err == nil {
		if doc, err := dnfpvf.Parse(def.PVFPath, text); err == nil {
			if id, ok := doc.Int("part set index"); ok && id > 0 {
				setID = id
			}
		}
	}

	s.famePartSetMu.Lock()
	if s.famePartSetCache == nil {
		s.famePartSetCache = make(map[uint32]int64)
	}
	s.famePartSetCache[def.ItemID] = setID
	s.famePartSetMu.Unlock()
	return setID
}

func (s *Service) fameResolveMeta(catalog *pvfDungeonDropCatalog, itemID uint32, fallbackRarity int) (rarity, minLevel, grade int, pvfPath string, def dungeonDropItemDefinition, resolved bool) {
	if catalog != nil && itemID != 0 {
		if d, err := catalog.ResolveItem(itemID); err == nil {
			return int(d.Rarity), int(d.MinimumLevel), int(d.Grade), d.PVFPath, d, true
		}
	}
	return fallbackRarity, 0, 0, "", dungeonDropItemDefinition{}, false
}

func (s *Service) fameBuildEmblem(catalog *pvfDungeonDropCatalog, emblemID uint32) (dnffame.EmblemInput, bool) {
	if emblemID == 0 || emblemID == math.MaxUint32 {
		return dnffame.EmblemInput{}, false
	}
	rarity, _, _, pvfPath, _, _ := s.fameResolveMeta(catalog, emblemID, 2)
	isPlat := strings.Contains(strings.ToLower(pvfPath), "platinum")
	if !isPlat && catalog != nil {
		if currentSocketEmblemType(catalog, int64(emblemID)) == 0x10 {
			isPlat = true
		}
	}
	return dnffame.EmblemInput{
		ItemID:     emblemID,
		Rarity:     rarity,
		IsPlatinum: isPlat,
	}, true
}

func (s *Service) buildCharacterFameInput(
	ctx context.Context,
	characterID string,
	eq repo.EquipmentRecord,
	now time.Time,
) dnffame.CharacterInput {
	b, _ := s.loadFameExtras(ctx, characterID)
	catalog, _ := s.currentPVFItemCatalog()
	return s.buildCharacterFameInputFromBundle(catalog, eq, b.EquippedPet, b.PetArtifacts, b.CollectBoxSlots, now)
}

// The live packet path can use partial extras; a full scan must abort on
// any read error rather than publish artificially reduced scores.
func (s *Service) loadFameExtras(ctx context.Context, id string) (repo.FameCharacterInputs, error) {
	var b repo.FameCharacterInputs
	g, ok := s.repositoryGroup()
	if !ok {
		return b, nil
	}
	var readErr error
	if g.Pet != nil {
		pet, found, err := g.Pet.Load(ctx, id)
		readErr = err
		if err == nil && found {
			if e, ok := pet.Entries[pet.EquippedKey]; ok && pet.EquippedKey != "" {
				b.EquippedPet = &e
			}
			b.PetArtifacts = pet.Artifacts
		}
	}
	if g.Inventory != nil {
		prefix := strconv.Itoa(int(dnfcollectbox.ListType)) + ":"
		if reader, ok := g.Inventory.(repo.InventorySlotPrefixReader); ok {
			slots, err := reader.LoadInventorySlotPrefix(ctx, id, prefix)
			readErr = errors.Join(readErr, err)
			if err == nil {
				b.CollectBoxSlots = slots
			}
		} else {
			inv, found, err := repo.LoadInventorySlots(ctx, g.Inventory, id)
			readErr = errors.Join(readErr, err)
			if err == nil && found {
				b.CollectBoxSlots = inv.Slots
			}
		}
	}
	return b, readErr
}

func (s *Service) buildCharacterFameInputFromBundle(catalog *pvfDungeonDropCatalog, eq repo.EquipmentRecord, equippedPet *repo.PetEntry, petArtifacts, collectBoxSlots map[string]repo.ItemStack, now time.Time) dnffame.CharacterInput {
	var input dnffame.CharacterInput

	if catalog != nil {
		_, input.Sky8Complete = privateFeatureSkyIDs(catalog, eq, now)
	}

	var slot26Pet *repo.EquipmentEntry
	for _, entry := range eq.Entries {
		if entry.ItemID <= 0 || (!entry.ExpireAt.IsZero() && !entry.ExpireAt.After(now)) {
			continue
		}
		actorSlot, ok := currentEXEActorEquipmentSlot(entry)
		if !ok || actorSlot > 32 {
			continue
		}
		itemID := uint32(entry.ItemID)

		switch {
		case (actorSlot >= 12 && actorSlot <= 23) || actorSlot == 25:
			// Combat equipment (12..23) + Title (25)
			row, hasRow := currentItemListEntryFromEquipment(entry)
			rarity, minLevel, grade, _, def, resolved := s.fameResolveMeta(catalog, itemID, 2)
			var partSetID int64
			if resolved && actorSlot >= 12 && actorSlot <= 23 {
				partSetID = s.famePartSetID(catalog, def)
			}
			isWeapon := actorSlot == 12
			isTitle := actorSlot == 25
			piece := dnffame.EquipmentPiece{
				Slot:         uint16(actorSlot),
				ItemID:       itemID,
				Rarity:       rarity,
				MinimumLevel: minLevel,
				Grade:        grade,
				PartSetID:    partSetID,
				IsWeapon:     isWeapon,
				IsTitle:      isTitle,
			}
			if hasRow {
				if !isTitle {
					piece.ReinforceLevel = int(row.data[0x0A])
					amp := row.data[0x13]
					piece.IsAmplified = amp >= 1 && amp <= 4
				}
				if isWeapon {
					piece.ForgeLevel = int(row.data[0x57])
				}
				piece.EnchantCardID = binary.LittleEndian.Uint32(row.data[0x0E:0x12])
				piece.EnchantUpgrade = int(row.data[0x12])
			}
			if piece.EnchantCardID == 0 {
				piece.EnchantCardID = sceneInventoryExtraUint32(entry.Extra, "enchant_card_id")
			}
			if piece.EnchantUpgrade == 0 {
				piece.EnchantUpgrade = int(sceneInventoryExtraByte(entry.Extra, "byte_12", "value_12", "enchant_upgrade"))
			}
			if piece.EnchantCardID != 0 {
				piece.EnchantRarity, _, _, _, _, _ = s.fameResolveMeta(catalog, piece.EnchantCardID, 2)
				piece.EnchantStats = s.fameResolveEnchantStats(catalog, piece.EnchantCardID, piece.EnchantUpgrade)
			}
			if isWeapon && piece.ForgeLevel == 0 {
				piece.ForgeLevel = int(sceneInventoryExtraByte(entry.Extra, "byte_57", "value_57"))
			}
			// Equipment socketed emblems
			var rawSlice []byte
			if hasRow {
				rawSlice = row.data[:]
			} else {
				rawSlice = entry.RawEntry
			}
			emblemData := currentEquipmentEmblemData(entry.Extra, rawSlice)
			openCount := int(emblemData[0])
			if openCount > 2 {
				openCount = 2
			}
			for i := 0; i < openCount; i++ {
				emblemID := binary.LittleEndian.Uint32(emblemData[1+i*4 : 5+i*4])
				if emb, valid := s.fameBuildEmblem(catalog, emblemID); valid {
					piece.Emblems = append(piece.Emblems, emb)
				}
			}
			input.Equipment = append(input.Equipment, piece)

		case actorSlot <= 10:
			// Avatars (0..7) + Skin (8) + Aura (9) + Weapon Avatar (10)
			rarity, _, grade, _, _, _ := s.fameResolveMeta(catalog, itemID, 0)
			av := dnffame.AvatarPiece{
				Slot:      uint16(actorSlot),
				ItemID:    itemID,
				Rarity:    rarity,
				Grade:     grade,
				IsRareSky: grade == 3 && rarity == 2,
			}
			sockData := currentAvatarSocketData(entry.Extra)
			for i := 0; i < currentAvatarSocketCount; i++ {
				off := i * currentAvatarSocketStride
				if sockData[off] == 0 {
					continue
				}
				emblemID := binary.LittleEndian.Uint32(sockData[off+2 : off+6])
				if emb, valid := s.fameBuildEmblem(catalog, emblemID); valid {
					av.Emblems = append(av.Emblems, emb)
				}
			}
			input.Avatars = append(input.Avatars, av)

		case actorSlot == 26:
			cp := entry
			slot26Pet = &cp

		case actorSlot == currentGuildMedalActorSlot:
			// Guild Medal (slot 32) + medal reinforcement + 4 guardian gems
			row, hasRow := currentItemListEntryFromEquipment(entry)
			rarity, _, _, _, _, _ := s.fameResolveMeta(catalog, itemID, 2)
			medal := dnffame.MedalInput{
				Equipped: true,
				ItemID:   itemID,
				Rarity:   rarity,
			}
			var raw []byte
			if hasRow {
				medal.ReinforceLevel = int(row.data[0x0A])
				raw = row.data[:]
			} else {
				raw = entry.RawEntry
			}
			if len(raw) >= currentGuardianGemRawSocketOffset+currentGuardianGemSocketCount*currentGuardianGemRawSocketWidth {
				for socket := 0; socket < currentGuardianGemSocketCount; socket++ {
					off := currentGuardianGemRawSocketOffset + socket*currentGuardianGemRawSocketWidth
					val := binary.LittleEndian.Uint16(raw[off : off+currentGuardianGemRawSocketWidth])
					if val == 0 {
						continue
					}
					gemID := currentGuardianGemItemIDBase + uint32(val)
					gemRarity, _, gemGrade, _, _, _ := s.fameResolveMeta(catalog, gemID, 1)
					if gemGrade > gemRarity {
						gemRarity = gemGrade
					}
					medal.Gems = append(medal.Gems, dnffame.GemInput{
						ItemID: gemID,
						Rarity: gemRarity,
					})
				}
			}
			input.Medal = medal
		}
	}

	if pe := equippedPet; pe != nil && pe.ItemID > 0 {
		petID := uint32(pe.ItemID)
		petRarity, _, _, _, _, _ := s.fameResolveMeta(catalog, petID, 3)
		petEnchantID := sceneInventoryExtraUint32(pe.Extra, "pet_enchant_card_item_id", "enchant_card_id", "value_a")
		petEnchantUp := int(sceneInventoryExtraByte(pe.Extra, "pet_enchant_upgrade_count", "byte_12", "value_12"))
		petEnchantRarity := 0
		var petEnchantStats dnffame.EnchantStats
		if petEnchantID != 0 {
			petEnchantRarity, _, _, _, _, _ = s.fameResolveMeta(catalog, petEnchantID, 2)
			petEnchantStats = s.fameResolveEnchantStats(catalog, petEnchantID, petEnchantUp)
		}
		input.Pet = dnffame.PetInput{
			Equipped:       true,
			ItemID:         petID,
			Rarity:         petRarity,
			Level:          int(pe.Level),
			EnchantCardID:  petEnchantID,
			EnchantRarity:  petEnchantRarity,
			EnchantUpgrade: petEnchantUp,
			EnchantStats:   petEnchantStats,
		}
	}
	for kind, art := range petArtifacts {
		if art.ItemID <= 0 || (!art.ExpireAt.IsZero() && !art.ExpireAt.After(now)) {
			continue
		}
		artID := uint32(art.ItemID)
		artRarity, _, _, _, _, _ := s.fameResolveMeta(catalog, artID, 3)
		input.Pet.Artifacts = append(input.Pet.Artifacts, dnffame.PetArtifactInput{
			Kind:   kind,
			ItemID: artID,
			Rarity: artRarity,
		})
	}
	if !input.Pet.Equipped && slot26Pet != nil && slot26Pet.ItemID > 0 {
		petID := uint32(slot26Pet.ItemID)
		petRarity, _, _, _, _, _ := s.fameResolveMeta(catalog, petID, 3)
		petEnchantID := sceneInventoryExtraUint32(slot26Pet.Extra, "pet_enchant_card_item_id", "enchant_card_id", "value_a")
		petEnchantUp := int(sceneInventoryExtraByte(slot26Pet.Extra, "pet_enchant_upgrade_count", "byte_12", "value_12"))
		petEnchantRarity := 0
		var petEnchantStats dnffame.EnchantStats
		if petEnchantID != 0 {
			petEnchantRarity, _, _, _, _, _ = s.fameResolveMeta(catalog, petEnchantID, 2)
			petEnchantStats = s.fameResolveEnchantStats(catalog, petEnchantID, petEnchantUp)
		}
		petLevel := int(sceneInventoryExtraUint32(slot26Pet.Extra, "creature_level", "pet_level", "level"))
		input.Pet.Equipped = true
		input.Pet.ItemID = petID
		input.Pet.Rarity = petRarity
		input.Pet.Level = petLevel
		input.Pet.EnchantCardID = petEnchantID
		input.Pet.EnchantRarity = petEnchantRarity
		input.Pet.EnchantUpgrade = petEnchantUp
		input.Pet.EnchantStats = petEnchantStats
	}

	// CollectBox registered beads
	registered := dnfcollectbox.RegisteredItemIDsByBox(repo.InventoryRecord{Slots: collectBoxSlots})
	if len(registered) > 0 {
		cbCatalog, hasCBCatalog := s.currentCollectboxCatalog()
		for boxIdx, itemIDs := range registered {
			if len(itemIDs) == 0 {
				continue
			}
			if hasCBCatalog {
				if box, ok := cbCatalog.Box(boxIdx); ok && box.HasBaseExpiration && !box.BaseExpiration.After(now) {
					continue
				}
			}
			cb := dnffame.CollectBoxInput{BoxIndex: boxIdx}
			for _, rawID := range itemIDs {
				if rawID <= 0 {
					continue
				}
				bid := uint32(rawID)
				beadRarity, _, _, _, _, _ := s.fameResolveMeta(catalog, bid, 2)
				cb.Beads = append(cb.Beads, dnffame.CollectBeadInput{
					ItemID: bid,
					Rarity: beadRarity,
				})
			}
			if len(cb.Beads) > 0 {
				input.CollectBoxes = append(input.CollectBoxes, cb)
			}
		}
	}
	return input
}

func writePrivateFameToCFR1(b []byte, breakdown dnffame.Breakdown) {
	if len(b) < 512 {
		return
	}
	put16 := func(off int, v uint16) { binary.LittleEndian.PutUint16(b[off:], v) }
	put32 := func(off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }

	total := clampUint32(int64(breakdown.Total))
	core := clampUint32(int64(breakdown.Core))
	rank := uint16(0)
	if breakdown.RankIndex > 0 {
		rank = uint16(breakdown.RankIndex)
	}
	cats := breakdown.Categories()

	// Dedicated FAM1 block at 0x1E0..0x1FF (unused by presets/hotkeys/profession)
	copy(b[cfr1FameMagicOffset:cfr1FameMagicOffset+4], "FAM1")
	put32(cfr1FameTotalOffset, total)
	put16(cfr1FameRankOffset, rank)
	put16(cfr1FameFlagsOffset, 1)
	for i := 0; i < 8; i++ {
		put16(cfr1FameCatsOffset+i*2, cats[i])
	}
	put32(cfr1FameCoreOffset, core)
}

func (s *Service) fillPrivateFameSnapshot(
	ctx context.Context,
	characterID string,
	eq repo.EquipmentRecord,
	now time.Time,
	version uint16,
	b []byte,
) dnffame.Breakdown {
	rules := s.currentFameRules()
	input := s.buildCharacterFameInput(ctx, characterID, eq, now)
	breakdown := dnffame.Calculate(input, rules)
	if version == 2 && len(b) >= 512 {
		writePrivateFameToCFR1(b, breakdown)
	}
	s.recordFameLeaderboardEntry(ctx, characterID, breakdown, now)
	return breakdown
}

// ParseCharacterFameFromCFR1 extracts the FAM1 block from a 512-byte CFR1 payload (used by tests/diagnostics).
func ParseCharacterFameFromCFR1(b []byte) (total uint32, core uint32, rank uint16, cats [8]uint16, ok bool) {
	if len(b) < 512 || string(b[cfr1FameMagicOffset:cfr1FameMagicOffset+4]) != "FAM1" {
		return 0, 0, 0, [8]uint16{}, false
	}
	if binary.LittleEndian.Uint16(b[cfr1FameFlagsOffset:])&1 == 0 {
		return 0, 0, 0, [8]uint16{}, false
	}
	total = binary.LittleEndian.Uint32(b[cfr1FameTotalOffset:])
	rank = binary.LittleEndian.Uint16(b[cfr1FameRankOffset:])
	core = binary.LittleEndian.Uint32(b[cfr1FameCoreOffset:])
	for i := 0; i < 8; i++ {
		cats[i] = binary.LittleEndian.Uint16(b[cfr1FameCatsOffset+i*2:])
	}
	return total, core, rank, cats, true
}

func fameSlotString(slot uint16) string {
	return strconv.FormatUint(uint64(slot), 10)
}
