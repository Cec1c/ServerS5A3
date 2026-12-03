package pvf

import (
	"strconv"
	"strings"
)

const CharacterList = "character/character.lst"

// HasCharacterBranch reads only the character catalog included in this index.
// CHR section numbers are one-based: packed grow branch 5 is [growtype 6].
// Job 0 branch 5 also requires Sword Ghost grants: older CHRs reuse that slot.
// Missing catalogs/sections keep optional compatibility behavior disabled.
func (i *Index) HasCharacterBranch(job byte, branch byte) bool {
	if branch > 15 {
		return false
	}
	name, ok := i.Resolve(CharacterList, int64(job))
	if !ok {
		return false
	}
	doc, ok := i.Document(name)
	if !ok {
		return false
	}
	if job == 0 && branch == 5 {
		return doc.HasSwordGhostBranch()
	}
	_, ok = doc.Section("growtype " + strconv.Itoa(int(branch)+1))
	return ok
}

// HasSwordGhostBranch checks the parsed base grants of the sixth CHR section.
// Pack A retains an old Asura section in this slot. The Sword Ghost signature
// is leather mastery (305), Blade Spirit (281), Speed Slash (282), Spirit Move
// (283), each with a positive grant level. Names and display/preset/awakening
// fields cannot enable the capability, and other catalogs need not load skills.
func (d *Document) HasSwordGhostBranch() bool {
	if d == nil {
		return false
	}
	inside := false
	for _, section := range d.Sections {
		name := sectionKey(section.Name)
		if name == "growtype 6" {
			inside = true
			continue
		}
		if !inside {
			continue
		}
		if strings.HasPrefix(name, "growtype ") || strings.HasPrefix(name, "awakening ") || name == "/growtype 6" {
			return false
		}
		if name != "skill" {
			continue
		}
		grants := d.Tokens[section.Start:section.End]
		var signature uint8
		for i := 0; i+1 < len(grants); i += 2 {
			if grants[i].Kind != TokenInt || grants[i+1].Kind != TokenInt || grants[i+1].Int <= 0 {
				continue
			}
			switch grants[i].Int {
			case 305:
				signature |= 1
			case 281:
				signature |= 2
			case 282:
				signature |= 4
			case 283:
				signature |= 8
			}
		}
		return signature == 15
	}
	return false
}
