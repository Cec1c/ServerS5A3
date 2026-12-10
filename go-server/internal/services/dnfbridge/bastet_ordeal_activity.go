package dnfbridge

import (
	"context"
	"fmt"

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
			foundDungeons[entry.ID] = true
		}
	}
	if len(foundDungeons) != 9 {
		return fmt.Errorf("bastet ordeal dungeon.lst expected 9 dungeons (4979..4987), found %d", len(foundDungeons))
	}
	return nil
}

func (s *Service) currentBastetOrdealActivityAvailable() bool {
	if s == nil || s.options.currentClientVersion != "official-24.9" ||
		s.activityControls != nil && !s.activityControls.Enabled(currentBastetOrdealEventID) {
		return false
	}
	s.initialEquipmentMu.Lock()
	a, err := s.initialEquipmentArchiveLocked()
	s.initialEquipmentMu.Unlock()
	if err != nil || a == nil {
		return false
	}
	s.bastetOrdealValidationOnce.Do(func() {
		s.bastetOrdealValidationOK = validateCurrentBastetOrdealActivity(a) == nil
	})
	return s.bastetOrdealValidationOK
}
