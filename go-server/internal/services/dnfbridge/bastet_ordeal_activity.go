package dnfbridge

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnftown "longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

const (
	currentBastetOrdealEventID    uint16 = 2471
	currentBastetOrdealTownID     int64  = 112
	currentBastetOrdealWorldMapID int64  = 142
	currentBastetOrdealMoveNPCID  int64  = 20467
	currentBastetOrdealAlphaNPCID int64  = 20466
	currentBastetOrdealShopNPCID  int64  = 20465
	currentBastetOrdealQuest1ID   int64  = 8914
)

func validateCurrentBastetOrdealActivity(source dnfpvf.Source) error {
	if source == nil {
		return fmt.Errorf("bastet ordeal source unavailable")
	}
	read := func(path string) (*dnfpvf.Document, error) {
		text, err := source.ReadText(path)
		if err != nil {
			return nil, err
		}
		return dnfpvf.Parse(path, text)
	}
	require := func(path, tag string, want ...int64) error {
		d, err := read(path)
		if err != nil {
			return err
		}
		v := d.Ints(tag)
		if len(v) != len(want) {
			return fmt.Errorf("bastet ordeal %s/%s count mismatch", path, tag)
		}
		for i := range v {
			if v[i] != want[i] {
				return fmt.Errorf("bastet ordeal %s/%s mismatch", path, tag)
			}
		}
		return nil
	}
	if err := require("npc/chn_bastetordel_alpa_move.npc", "open visible event", int64(currentBastetOrdealEventID)); err != nil {
		return err
	}
	for _, qp := range []string{
		"n_quest/gcontents/180917_bastetordeal/bastetordeal_01.qst",
		"n_quest/gcontents/180917_bastetordeal/bastetordeal_02.qst",
	} {
		if err := require(qp, "show quest on event", int64(currentBastetOrdealEventID)); err != nil {
			return err
		}
		if err := require(qp, "npc index", currentBastetOrdealMoveNPCID); err != nil {
			return err
		}
	}
	if err := require("itemshop/chn_bastet_ordeal.shp", "NPC", currentBastetOrdealShopNPCID); err != nil {
		return err
	}
	if err := validateBastetQuestRoutes(read); err != nil {
		return err
	}
	table, err := dnftown.Load(context.Background(), source, dnftown.Options{})
	if err != nil {
		return err
	}
	area, ok := table.FindArea(currentBastetOrdealTownID, 0)
	if !ok || area.MinLevel != 50 || len(area.NeedQuests) != 1 || area.NeedQuests[0] != currentBastetOrdealQuest1ID ||
		area.DungeonGate == nil || *area.DungeonGate != currentBastetOrdealWorldMapID {
		return fmt.Errorf("bastet ordeal town 112 prerequisite mismatch")
	}
	landing, ok, err := worldmap.ResolveNPCEnterTownLanding(
		source,
		1,
		"map/common/(r)gate_seria.map",
		area.MapPath,
		currentBastetOrdealAlphaNPCID,
	)
	if err != nil {
		return err
	}
	if !ok || landing.X != 1028 || landing.Y != 312 {
		return fmt.Errorf("bastet ordeal town 112 NPC landing mismatch")
	}
	dgnListDoc, err := read("dungeon/dungeon.lst")
	if err != nil {
		return err
	}
	foundDungeons := map[int64]bool{}
	for _, entry := range dnfpvf.ParseList(dgnListDoc) {
		if entry.ID >= 4979 && entry.ID <= 4987 {
			path := strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(entry.Path, "\\", "/")), "dungeon/")
			want := fmt.Sprintf("tuto_%02d.dgn", entry.ID-4978)
			switch entry.ID {
			case 4986:
				want = "normal_01.dgn"
			case 4987:
				want = "hard_01.dgn"
			}
			if foundDungeons[entry.ID] || path != "gcontents/180918_bastetordeal/"+want {
				return fmt.Errorf("bastet ordeal dungeon.lst route mismatch: %d", entry.ID)
			}
			if _, err := read("dungeon/" + path); err != nil {
				return err
			}
			foundDungeons[entry.ID] = true
		}
	}
	if len(foundDungeons) != 9 {
		return fmt.Errorf("bastet ordeal dungeon.lst expected 9 dungeons (4979..4987), found %d", len(foundDungeons))
	}
	return nil
}

func (s *Service) currentBastetOrdealActivityAvailable() bool {
	return s != nil && s.options.bastetOrdealEnabled &&
		(s.activityControls == nil || s.activityControls.Enabled(currentBastetOrdealEventID)) &&
		s.currentBastetOrdealResourcesAvailable()
}

// Town 112 can remain in a partial V220 pack even if the tutorial routes are missing.
func (s *Service) currentBastetOrdealTownClosed(townID int64) bool {
	return townID == currentBastetOrdealTownID && s.options.currentClientVersion == "official-24.9" &&
		!s.currentBastetOrdealActivityAvailable()
}

func (s *Service) currentBastetOrdealResourcesAvailable() bool {
	if s == nil || s.options.currentClientVersion != "official-24.9" {
		return false
	}
	s.bastetOrdealValidationOnce.Do(func() {
		s.initialEquipmentMu.Lock()
		a, err := s.initialEquipmentArchiveLocked()
		s.initialEquipmentMu.Unlock()
		if err == nil && a != nil {
			s.bastetOrdealValidationOK = validateCurrentBastetOrdealActivity(a) == nil
		}
	})
	return s.bastetOrdealValidationOK
}

// The NPC and DGN files also exist in incomplete packs. Check the list
// bindings, tutorial prerequisites and actual map buttons before advertising 2471.
func validateBastetQuestRoutes(read func(string) (*dnfpvf.Document, error)) error {
	list, err := read("n_quest/quest.lst")
	if err != nil {
		return err
	}
	paths := map[int64]string{
		8914: "n_quest/gcontents/180917_bastetordeal/bastetordeal_01.qst",
		8915: "n_quest/gcontents/180917_bastetordeal/bastetordeal_02.qst",
	}
	for id := int64(8918); id <= 8924; id++ {
		paths[id] = fmt.Sprintf("n_quest/gcontents/180917_bastetordeal/bastetordeal_tuto_%02d.qst", id-8917)
	}
	found := map[int64]bool{}
	for _, entry := range dnfpvf.ParseList(list) {
		want, ok := paths[entry.ID]
		if !ok {
			continue
		}
		path := strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(entry.Path, "\\", "/")), "n_quest/")
		if found[entry.ID] || "n_quest/"+path != want {
			return fmt.Errorf("invalid Bastet quest route %d", entry.ID)
		}
		found[entry.ID] = true
	}
	if len(found) != len(paths) {
		return fmt.Errorf("incomplete Bastet quest list: %d of %d", len(found), len(paths))
	}
	for id := int64(8918); id <= 8924; id++ {
		q, err := read(paths[id])
		if err != nil {
			return err
		}
		previous := id - 1
		if id == 8918 {
			previous = 8915
		}
		pre, event, dungeon := q.Ints("pre required quest"), q.Ints("show quest on event"), q.Ints("dungeon info")
		if len(pre) != 1 || pre[0] != previous || len(event) != 1 || event[0] != 2471 || len(dungeon) < 1 || dungeon[0] != 4979+(id-8918) {
			return fmt.Errorf("invalid Bastet tutorial quest %d", id)
		}
	}
	wdm, err := read("worldmap/20180918_bastetordeal.wdm")
	if err != nil {
		return err
	}
	// Each [in progress] is a nested tag and therefore a separate section.
	var route []string
	for _, section := range wdm.Sections {
		if section.Name != "dungeon" {
			continue
		}
		if route != nil {
			return fmt.Errorf("duplicate Bastet dungeon route")
		}
		for _, tok := range wdm.Tokens[section.Start:] {
			if tok.Kind == dnfpvf.TokenSection && tok.Value == "/dungeon" {
				break
			}
			route = append(route, tok.Value)
		}
	}
	want := []string{}
	for n := 0; n < 7; n++ {
		want = append(want, strconv.Itoa(4979+n), "in progress", strconv.Itoa(8918+n))
	}
	want = append(want, "4986", "8924", "4987", "8924")
	if !slices.Equal(route, want) {
		return fmt.Errorf("Bastet dungeon buttons do not match the tutorial quests: %v", route)
	}
	return nil
}
