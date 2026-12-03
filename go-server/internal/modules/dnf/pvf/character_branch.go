package pvf

import "strconv"

const CharacterList = "character/character.lst"

// HasCharacterBranch reads only the character catalog included in this index.
// CHR section numbers are one-based: packed grow branch 5 is [growtype 6].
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
	_, ok = doc.Section("growtype " + strconv.Itoa(int(branch)+1))
	return ok
}
