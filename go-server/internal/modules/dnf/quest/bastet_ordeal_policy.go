package quest

import (
	"fmt"
	"strings"
)

// WithBastetOrdealEvent2471Eligibility is an explicit server operating policy
// for the two real prerequisites (8914/8915) of the enabled 2471 Bastet Ordeal
// activity. It mirrors WithEpicRoadEvent350Eligibility and never alters other
// event quests or catalog definitions.
func (c *Catalog) WithBastetOrdealEvent2471Eligibility(character CharacterEligibility, enabled bool) (CharacterEligibility, error) {
	character.bastetOrdealEvent2471Enabled = false
	character.bastetOrdealEvent2471Recognized = false
	invalid := func(id int64) (CharacterEligibility, error) {
		if !enabled {
			return character, nil
		}
		return character, fmt.Errorf("bastet2471 prerequisite resource mismatch: %d", id)
	}
	specs := []struct {
		id      int64
		path    string
		intData int64
	}{
		{8914, "n_quest/gcontents/180917_bastetordeal/bastetordeal_01.qst", 20467},
		{8915, "n_quest/gcontents/180917_bastetordeal/bastetordeal_02.qst", 20466},
	}
	for i, spec := range specs {
		d, ok := c.Find(spec.id)
		if !ok || d.Path != spec.path || !d.IsEvent || d.ShowQuestOnEvent != 2471 || d.Grade != "[special]" || d.Type != "[meet npc]" || d.LevelMin != 50 || d.LevelMax != 99 || d.ExposedByNPC != 1 || len(d.IntData) != 1 || d.IntData[0] != spec.intData || d.HasDependGiveItem || d.HasCreatureRequirement || d.HasExpertRequirement {
			return invalid(spec.id)
		}
		if i == 0 && len(d.PreRequiredGroups) != 0 || i == 1 && (len(d.PreRequiredGroups) != 1 || len(d.PreRequiredGroups[0]) != 1 || d.PreRequiredGroups[0][0] != 8914) {
			return invalid(spec.id)
		}
	}
	character.bastetOrdealEvent2471Recognized = true
	character.bastetOrdealEvent2471Enabled = enabled
	return character, nil
}

// bastetOrdealTutorialQuest recognizes the server-local per-floor 2471 event
// quests 8918..8924 added by cmd/scratch/pvfbastetordeal.
func bastetOrdealTutorialQuest(d Definition) bool {
	return d.ID >= 8918 && d.ID <= 8924 && d.IsEvent && d.ShowQuestOnEvent == 2471 &&
		strings.HasPrefix(d.Path, "n_quest/gcontents/180917_bastetordeal/bastetordeal_tuto_")
}

func (c *Catalog) IsBastetOrdealQuest(id int64) bool {
	if id != 8914 && id != 8915 && (id < 8918 || id > 8924) {
		return false
	}
	d, ok := c.Find(id)
	if !ok || !d.IsEvent || d.ShowQuestOnEvent != 2471 {
		return false
	}
	switch id {
	case 8914:
		return d.Path == "n_quest/gcontents/180917_bastetordeal/bastetordeal_01.qst"
	case 8915:
		return d.Path == "n_quest/gcontents/180917_bastetordeal/bastetordeal_02.qst"
	default:
		return bastetOrdealTutorialQuest(d)
	}
}
