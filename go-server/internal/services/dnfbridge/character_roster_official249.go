package dnfbridge

import (
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// The 24.9.12.0 EXE mode-2 reader at 0x022c78a0 reads two reserved
// bytes, job, packed grow/awakening, level and two state bytes before its two u32
// timestamps. Its post-equipment readers consume 42 bytes, including the
// four final flags in 0x022bea20. The older reader consumes only 38.
// Omitting those four flags makes the next character start four bytes late.
func writeOfficial249RosterEntry(writer *packetWriter, index int, character dnfrepo.CharacterRecord) {
	writeOfficial249RosterEntryWithPermission(writer, index, character, dnfquest.SpecialChannelPermission{})
}

func writeOfficial249RosterEntryWithPermission(writer *packetWriter, index int, character dnfrepo.CharacterRecord, permission dnfquest.SpecialChannelPermission) {
	writer.writeUint16(uint16(rosterSlotValue(character.Slot, index)))
	writer.writeRawDstr(rosterRawNameBytes(character))
	if currentCharacterRenamePending(character) {
		writer.writeByte(1)
	} else {
		writer.writeByte(0)
	}
	writer.writeByte(0)
	writer.writeByte(byte(numericCharacterStat(character.Job)))
	writer.writeByte(characterGrowTypeByte(character))
	writer.writeByte(rosterLevel(character))
	writer.writeZero(2)
	writer.writeUint32(0)
	writer.writeUint32(0)
	writeNoPackRosterEquipSummary(writer, characterEquipSummary(character))
	writer.writeZero(24)
	role := effectiveCharacterUserStateBits(character.Stats)
	if character.Stats["level_aiming_222_role"] == 5 && !dnfpvp.IsPrivateCharacter(character) {
		if _, hasBits := character.Stats["user_state_bits"]; !hasBits {
			role = 5
		} else {
			role |= 0x04
		}
	}
	writer.writeByte(role)
	writer.writeByte(0)
	writer.writeByte(0)
	writer.writeByte(4)
	writer.writeZero(6)
	writer.writeByte(boolByte(dnfpvp.IsPrivateCharacter(character)))
	writer.writeZero(2)
	// 022BFC10 consumes this pre-raid byte; bit 0 is the native PVP
	// entrance flag. listCharacters derives it from persisted quest 2670,
	// independently of the later Windbell training/arcade requirements.
	if character.Roster.PVPEntryQuestCompleted {
		writer.writeByte(1)
	} else {
		writer.writeByte(0)
	}
	// Current 022BEA20 reads four final u8 flags into selector +449/+44A/
	// +44B/+44D. 036D37CD tests +449 for Anton type 23 and +44A for Luke
	// type 32. 036D38C2 tests +44D for Fiend War type 45; this is the
	// fourth stream byte, not the intervening Beast permission at +44B.
	for _, allowed := range []bool{permission.Anton, permission.Luke, false, permission.FiendWar} {
		flag := byte(0)
		if allowed {
			flag = 1
		}
		writer.writeByte(flag)
	}
}
