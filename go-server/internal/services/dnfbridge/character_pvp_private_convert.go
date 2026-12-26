package dnfbridge

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	dnfenum "longheng.io/server/internal/modules/dnf/dnfenum"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

const pvpPrivateConvertPackageItemID int64 = 10157222

func (s *Service) handleChangePVPPrivateToNormal(session *gameSession, body []byte) error {
	const opcode = uint16(dnfenum.CmdPacketChangePVPPrivateToNomal)
	fail := []byte{0, 2}
	if session == nil || len(body) != 0 {
		if session != nil {
			return s.sendGameUpperRawClass(session, opcode, fail, 1)
		}
		return nil
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.CharacterSettlement == nil || session.selectedCharacterID == 0 || !isPVPChannel(session.channel) {
		return s.sendGameUpperRawClass(session, opcode, fail, 1)
	}
	characterID := strconv.Itoa(int(session.selectedCharacterID))
	target := s.options.privateConvertTarget
	if target == 0 {
		target = dnfpvp.DefaultPrivateConvertTarget
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	now := time.Now().UTC()
	err := repos.CharacterSettlement.WithinCharacterSettlement(ctx, characterID, func(tx repo.Group) error {
		if tx.Character == nil || tx.Inventory == nil || tx.Equipment == nil || tx.Quest == nil || tx.Mailbox == nil {
			return repo.ErrCharacterSettlementTransactionUnavailable
		}
		character, found, err := tx.Character.Load(ctx, characterID)
		if err != nil || !found || character.AccountID != s.accountIDForSession(session) {
			return fmt.Errorf("private character conversion owner mismatch")
		}
		stats := character.Stats
		if stats == nil {
			stats = map[string]int64{}
			character.Stats = stats
		}
		if stats[dnfpvp.PrivateConvertedKey] == 1 && stats[dnfpvp.PrivateCharacterKey] == 0 && stats[dnfpvp.PrivateConvertMailIDKey] > 0 {
			return nil
		}
		if !dnfpvp.IsPrivateCharacter(character) || stats[dnfpvp.PrivateConvertProgressKey] < int64(target) {
			return fmt.Errorf("private character conversion not eligible")
		}
		needsLegacyEquip := false
		needsLegacyInv := false
		var equipmentRecord repo.EquipmentRecord
		var inventoryRecord repo.InventoryRecord
		var equipmentFound, inventoryFound bool
		if eq, ok, err := tx.Equipment.Load(ctx, characterID); err != nil {
			return err
		} else if ok {
			equipmentRecord, equipmentFound = eq, true
			for _, entry := range eq.Entries {
				if repo.IsPVFInitialEquipmentSourceLegacy(entry.Extra["source"]) {
					needsLegacyEquip = true
				}
			}
		}
		if inv, ok, err := tx.Inventory.Load(ctx, characterID); err != nil {
			return err
		} else if ok {
			inventoryRecord, inventoryFound = inv, true
			for _, stack := range inv.Slots {
				if repo.IsPVFInitialEquipmentSourceLegacy(stack.Extra["source"]) {
					needsLegacyInv = true
				}
			}
		}
		var plan *dnfpvp.PrivateCreation
		if needsLegacyEquip || needsLegacyInv {
			var planErr error
			plan, planErr = s.loadPVPPrivateCreation(byteValue(character.Job), byte(stats["grow_type"]))
			if planErr != nil {
				return planErr
			}
		}
		removeIDs := make(map[int64]map[int16]bool)
		removeInventory := make(map[string]int64)
		if plan != nil {
			bagSlot := 9
			for _, item := range plan.Equipment {
				if item.Equipped {
					slot, ok := initialEquipmentSlotMap[item.Slot]
					if !ok {
						continue
					}
					if removeIDs[item.ItemID] == nil {
						removeIDs[item.ItemID] = make(map[int16]bool)
					}
					removeIDs[item.ItemID][slot] = true
				} else {
					removeInventory[fmt.Sprintf("0:%d", bagSlot)] = item.ItemID
					bagSlot++
				}
			}
		}
		if equipmentFound {
			eq := equipmentRecord
			changed := false
			for key, entry := range eq.Entries {
				if repo.IsPVPPrivateInitialEquipmentSource(entry.Extra["source"]) ||
					(removeIDs[entry.ItemID][entry.SlotIndex] &&
						(repo.IsPVFInitialEquipmentSourceLegacy(entry.Extra["source"]) || strings.TrimSpace(entry.Extra["source"]) == "")) {
					delete(eq.Entries, key)
					changed = true
				}
			}
			if changed {
				eq.UpdatedAt = now
				if err := repo.SaveEquipmentFields(ctx, tx.Equipment, eq, repo.EquipmentFieldEntries); err != nil {
					return err
				}
			}
		}
		if inventoryFound {
			inv := inventoryRecord
			changed := false
			for key, stack := range inv.Slots {
				expected, legacyMatch := removeInventory[key]
				if repo.IsPVPPrivateInitialEquipmentSource(stack.Extra["source"]) ||
					(legacyMatch && expected == stack.ItemID &&
						(repo.IsPVFInitialEquipmentSourceLegacy(stack.Extra["source"]) || strings.TrimSpace(stack.Extra["source"]) == "")) {
					delete(inv.Slots, key)
					changed = true
				}
			}
			if changed {
				inv.UpdatedAt = now
				if err := repo.SaveInventoryFields(ctx, tx.Inventory, inv, repo.InventoryFieldSlots); err != nil {
					return err
				}
			}
		}
		if quest, ok, err := tx.Quest.Load(ctx, characterID); err != nil {
			return err
		} else if ok {
			changed := false
			for id := int64(2675); id <= 2678; id++ {
				for _, states := range []map[int64]repo.QuestState{quest.States, quest.Progress} {
					if state, exists := states[id]; exists && !questStateDone(state) {
						delete(states, id)
						changed = true
					}
				}
			}
			if changed {
				quest.UpdatedAt = now
				if err := repo.SaveQuestFields(ctx, tx.Quest, quest, repo.QuestFieldStates, repo.QuestFieldProgress); err != nil {
					return err
				}
			}
		}
		mailID, err := repo.AppendSystemMail(ctx, tx.Mailbox, repo.SystemMailDelivery{
			RecipientCharacterID: characterID,
			RecipientName:        character.Name,
			Title:                "决斗场角色转换礼包",
			Body:                 "决斗专用角色已转换为普通角色。",
			Source:               "pvp_private_character_convert",
			CompletionKey:        "pvp-private-convert:" + characterID,
			CreatedAt:            now,
			Attachments:          []repo.MailAttachment{{ItemID: pvpPrivateConvertPackageItemID, Count: 1, Bind: true}},
		})
		if err != nil {
			return err
		}
		mailNumeric, err := strconv.ParseInt(mailID, 10, 64)
		if err != nil || mailNumeric <= 0 {
			return fmt.Errorf("invalid conversion mail id %q", mailID)
		}
		stats[dnfpvp.PrivateCharacterKey] = 0
		stats[dnfpvp.PrivateConvertedKey] = 1
		stats[dnfpvp.PrivateConvertedAtKey] = now.Unix()
		stats[dnfpvp.PrivateConvertMailIDKey] = mailNumeric
		stats["fatigue_limit"] = 156
		stats["fatigue"] = 156
		stats["fatigue_used"] = 0
		stats["fatigue_update"] = 0
		stats["fatigue_display_update"] = 0
		character.UpdatedAt = now
		return repo.SaveCharacterFields(ctx, tx.Character, character, repo.CharacterFieldBase, repo.CharacterFieldStats)
	})
	if err != nil {
		s.logGameEvent(session, "game-pvp-private-convert-failed", "character_id", characterID, "error", err)
		return s.sendGameUpperRawClass(session, opcode, fail, 1)
	}
	return s.sendGameUpperRawClass(session, opcode, []byte{1}, 1)
}

func byteValue(value string) byte {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < 0 || n > 255 {
		return 0
	}
	return byte(n)
}

func questStateDone(state repo.QuestState) bool {
	switch strings.ToLower(strings.TrimSpace(state.Status)) {
	case "done", "cleared", "completed", "complete", "finished":
		return true
	default:
		return false
	}
}
