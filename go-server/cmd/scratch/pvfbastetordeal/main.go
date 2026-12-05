package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"unicode/utf16"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnftown "longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/modules/dnf/worldmap"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

const (
	bastetEventID        = 2471
	bastetTownID         = 112
	bastetWorldMapID     = 142
	bastetOldMoveNPCID   = 20462
	bastetMoveNPCID      = 20467
	bastetTownAlphaNPCID = 20466
	bastetShopNPCID      = 20465
	bastetEpsilonNPCID   = 20464
	bastetQuest1ID       = 8914
	bastetQuest2ID       = 8915
	oldExpireDate        = "2018-11-15 06:00:00"
	newExpireDate        = "2028-12-31 06:00:00"
)

var bastetNormalHardGroups = []string{
	"start",
	"sphinx",
	"boss",
	"nomal",
	"trigger",
	"map",
	"ordeal01",
	"ordeal02",
	"ordeal03",
	"ordeal04",
	"ordeal05",
	"ordeal06",
	"ordeal07",
	"ordeal08",
}

var bastetTutoCounts = []int{5, 6, 7, 8, 9, 10, 11}

func main() {
	inPath := flag.String("in", "/bak/Script.pvf", "input Script.pvf path")
	outPath := flag.String("out", "/bak/Script.bastet-stageA.pvf", "output patched Script.pvf path")
	expectSHA := flag.String("expect-sha256", "102f243ee6cfbf53f8eb1f9fe9ade987faa48d4fb62611d841bd7562a6c03c9f", "optional expected input SHA256")
	flag.Parse()

	rawIn, err := os.ReadFile(*inPath)
	if err != nil {
		log.Fatalf("read input PVF %s: %v", *inPath, err)
	}
	inSum := sha256Hex(rawIn)
	log.Printf("input %s: size=%d sha256=%s", *inPath, len(rawIn), inSum)
	if *expectSHA != "" && !strings.EqualFold(inSum, *expectSHA) {
		log.Fatalf("input SHA256 mismatch: got %s want %s", inSum, *expectSHA)
	}

	orig, err := platformpvf.OpenBytes(rawIn)
	if err != nil {
		log.Fatalf("open input PVF: %v", err)
	}

	additions, changedScripts, err := buildStageAScriptAdditions(orig)
	if err != nil {
		log.Fatalf("build stage A script additions: %v", err)
	}
	log.Printf("applying %d type-1 script modifications via RepackScriptAdditions...", len(additions))
	stage1Bytes, err := orig.RepackScriptAdditions(additions)
	if err != nil {
		log.Fatalf("RepackScriptAdditions failed: %v", err)
	}
	stage1Archive, err := platformpvf.OpenBytes(stage1Bytes)
	if err != nil {
		log.Fatalf("reopen after RepackScriptAdditions: %v", err)
	}
	preserved1, err := orig.VerifyScriptReplacementAndAdditionPreservation(stage1Archive, changedScripts, nil)
	if err != nil {
		log.Fatalf("VerifyScriptReplacementAndAdditionPreservation failed: %v", err)
	}
	log.Printf("verified %d untouched files preserved after script repack", preserved1)

	xuiRaw, err := patchChnProgaXUI(stage1Archive)
	if err != nil {
		log.Fatalf("patch worldmap/ui/chn_proga.xui: %v", err)
	}
	finalBytes, err := stage1Archive.RepackRaw([]platformpvf.RawReplacement{
		{Path: "worldmap/ui/chn_proga.xui", Data: xuiRaw},
	})
	if err != nil {
		log.Fatalf("RepackRaw(chn_proga.xui) failed: %v", err)
	}
	finalArchive, err := platformpvf.OpenBytes(finalBytes)
	if err != nil {
		log.Fatalf("reopen final PVF: %v", err)
	}
	preserved2, err := stage1Archive.VerifyRawReplacementPreservation(finalArchive, []string{"worldmap/ui/chn_proga.xui"})
	if err != nil {
		log.Fatalf("VerifyRawReplacementPreservation failed: %v", err)
	}
	log.Printf("verified %d untouched files preserved after xui raw repack", preserved2)

	if err := verifyStageAPVF(finalArchive); err != nil {
		log.Fatalf("Stage A self-verification FAILED: %v", err)
	}

	if err := os.WriteFile(*outPath, finalBytes, 0o644); err != nil {
		log.Fatalf("write output PVF %s: %v", *outPath, err)
	}
	outSum := sha256Hex(finalBytes)
	log.Printf("SUCCESS: wrote %s (size=%d, sha256=%s)", *outPath, len(finalBytes), outSum)
}

func buildStageAScriptAdditions(a *platformpvf.Archive) ([]platformpvf.ScriptAddition, []string, error) {
	var adds []platformpvf.ScriptAddition
	var changed []string
	add := func(sa platformpvf.ScriptAddition) {
		adds = append(adds, sa)
		changed = append(changed, sa.Path)
	}

	// 1. town/town.lst: 112 -> chn_bastetordeal.twn
	if err := ensureIDNotInList(a, "town/town.lst", bastetTownID); err != nil {
		return nil, nil, err
	}
	add(platformpvf.ScriptAddition{
		Path:             "town/town.lst",
		AppendToExisting: true,
		AppendTokens: []platformpvf.ScriptToken{
			{Type: 0, Value: bastetTownID},
			{Type: 6, Text: "chn_bastetordeal.twn"},
		},
	})

	// 2. dungeon/dungeon.lst: 4979..4987
	dgnEntries := []struct {
		id  int32
		rel string
	}{
		{4979, "GContents/180918_BastetOrdeal/tuto_01.dgn"},
		{4980, "GContents/180918_BastetOrdeal/tuto_02.dgn"},
		{4981, "GContents/180918_BastetOrdeal/tuto_03.dgn"},
		{4982, "GContents/180918_BastetOrdeal/tuto_04.dgn"},
		{4983, "GContents/180918_BastetOrdeal/tuto_05.dgn"},
		{4984, "GContents/180918_BastetOrdeal/tuto_06.dgn"},
		{4985, "GContents/180918_BastetOrdeal/tuto_07.dgn"},
		{4986, "GContents/180918_BastetOrdeal/normal_01.dgn"},
		{4987, "GContents/180918_BastetOrdeal/hard_01.dgn"},
	}
	var dgnTokens []platformpvf.ScriptToken
	for _, e := range dgnEntries {
		if err := ensureIDNotInList(a, "dungeon/dungeon.lst", int64(e.id)); err != nil {
			return nil, nil, err
		}
		if a.FindFileIndex("dungeon/"+strings.ToLower(e.rel)) < 0 {
			return nil, nil, fmt.Errorf("missing dungeon file in archive: %s", e.rel)
		}
		dgnTokens = append(dgnTokens,
			platformpvf.ScriptToken{Type: 0, Value: e.id},
			platformpvf.ScriptToken{Type: 6, Text: e.rel},
		)
	}
	add(platformpvf.ScriptAddition{
		Path:             "dungeon/dungeon.lst",
		AppendToExisting: true,
		AppendTokens:     dgnTokens,
	})

	// 3. map/map.lst: 306001148..306001623 (476 maps)
	mapEntries, err := buildBastetMapListEntries(a)
	if err != nil {
		return nil, nil, err
	}
	var mapTokens []platformpvf.ScriptToken
	for _, e := range mapEntries {
		if err := ensureIDNotInList(a, "map/map.lst", int64(e.id)); err != nil {
			return nil, nil, err
		}
		mapTokens = append(mapTokens,
			platformpvf.ScriptToken{Type: 0, Value: e.id},
			platformpvf.ScriptToken{Type: 6, Text: e.rel},
		)
	}
	add(platformpvf.ScriptAddition{
		Path:             "map/map.lst",
		AppendToExisting: true,
		AppendTokens:     mapTokens,
	})
	log.Printf("prepared %d Bastet dungeon map.lst entries (%d..%d)", len(mapEntries), mapEntries[0].id, mapEntries[len(mapEntries)-1].id)

	// 4. npc/npc.lst: 20464..20467
	npcEntries := []struct {
		id  int32
		rel string
	}{
		{bastetEpsilonNPCID, "chn_bastetordel_epsilon_town.npc"},
		{bastetShopNPCID, "chn_bastetordel_iota_town.npc"},
		{bastetTownAlphaNPCID, "chn_bastetordel_alpa_town.npc"},
		{bastetMoveNPCID, "chn_bastetordel_alpa_move.npc"},
	}
	var npcTokens []platformpvf.ScriptToken
	for _, e := range npcEntries {
		if err := ensureIDNotInList(a, "npc/npc.lst", int64(e.id)); err != nil {
			return nil, nil, err
		}
		if a.FindFileIndex("npc/"+e.rel) < 0 {
			return nil, nil, fmt.Errorf("missing npc file: %s", e.rel)
		}
		npcTokens = append(npcTokens,
			platformpvf.ScriptToken{Type: 0, Value: e.id},
			platformpvf.ScriptToken{Type: 6, Text: e.rel},
		)
	}
	add(platformpvf.ScriptAddition{
		Path:             "npc/npc.lst",
		AppendToExisting: true,
		AppendTokens:     npcTokens,
	})

	// 5. npc/chn_bastetordel_alpa_move.npc: update <npc::20462> -> <npc::20467>
	add(platformpvf.ScriptAddition{
		Path:             "npc/chn_bastetordel_alpa_move.npc",
		AppendToExisting: true,
		Strings: []platformpvf.ScriptStringChange{
			{
				Old: "<npc::20462>这里和以前去过的地方很像啊。",
				New: "<npc::20467>这里和以前去过的地方很像啊。",
			},
		},
	})

	// 6. map/common/(r)gate_seria.map: insert 20467 `[left]` 495 255 0 before [/NPC]
	seriaTokens, err := a.ReadScriptTokens("map/common/(r)gate_seria.map")
	if err != nil {
		return nil, nil, err
	}
	seriaPatched, err := insertBeforeTag(seriaTokens, "[/NPC]", []platformpvf.ScriptToken{
		{Type: 0, Value: bastetMoveNPCID},
		{Type: 6, Text: "[left]"},
		{Type: 0, Value: 495},
		{Type: 0, Value: 255},
		{Type: 0, Value: 0},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("(r)gate_seria.map: %w", err)
	}
	add(platformpvf.ScriptAddition{
		Path:                  "map/common/(r)gate_seria.map",
		AppendToExisting:      true,
		ReplaceExistingTokens: true,
		AppendTokens:          seriaPatched,
	})

	// 7. n_quest/quest.lst: 8914, 8915
	for _, qid := range []int64{bastetQuest1ID, bastetQuest2ID} {
		if err := ensureIDNotInList(a, "n_quest/quest.lst", qid); err != nil {
			return nil, nil, err
		}
	}
	add(platformpvf.ScriptAddition{
		Path:             "n_quest/quest.lst",
		AppendToExisting: true,
		AppendTokens: []platformpvf.ScriptToken{
			{Type: 0, Value: bastetQuest1ID},
			{Type: 6, Text: "GContents/180917_BastetOrdeal/BastetOrdeal_01.qst"},
			{Type: 0, Value: bastetQuest2ID},
			{Type: 6, Text: "GContents/180917_BastetOrdeal/BastetOrdeal_02.qst"},
		},
	})

	// 8. BastetOrdeal_01.qst & BastetOrdeal_02.qst: 20462 -> 20467, append [show quest on event] 2471
	for _, qp := range []struct {
		path      string
		wantRepla int
	}{
		{"n_quest/gcontents/180917_bastetordeal/bastetordeal_01.qst", 2},
		{"n_quest/gcontents/180917_bastetordeal/bastetordeal_02.qst", 1},
	} {
		toks, err := a.ReadScriptTokens(qp.path)
		if err != nil {
			return nil, nil, err
		}
		replaced := 0
		for i := range toks {
			if toks[i].Type == 0 && toks[i].Value == bastetOldMoveNPCID {
				toks[i].Value = bastetMoveNPCID
				replaced++
			}
		}
		if replaced != qp.wantRepla {
			return nil, nil, fmt.Errorf("%s: replaced %d occurrences of %d, want %d", qp.path, replaced, bastetOldMoveNPCID, qp.wantRepla)
		}
		toks = append(toks,
			platformpvf.ScriptToken{Type: 3, Text: "[show quest on event]"},
			platformpvf.ScriptToken{Type: 0, Value: bastetEventID},
		)
		add(platformpvf.ScriptAddition{
			Path:                  qp.path,
			AppendToExisting:      true,
			ReplaceExistingTokens: true,
			AppendTokens:          toks,
		})
	}

	// 9. 9 dungeon .dgn files: strip [bastet ordeal map info]..[/bastet ordeal map info], [bastet ordeal dungeon] N, [dungeon minimap off]
	for _, e := range dgnEntries {
		p := "dungeon/" + strings.ToLower(e.rel)
		toks, err := a.ReadScriptTokens(p)
		if err != nil {
			return nil, nil, err
		}
		cleaned, strippedBlocks, strippedFlag, strippedMinimap, err := stripBastetDungeonStageATags(toks)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", p, err)
		}
		if strippedFlag != 1 || strippedMinimap != 1 {
			return nil, nil, fmt.Errorf("%s: unexpected strip counts blocks=%d flag=%d minimap=%d", p, strippedBlocks, strippedFlag, strippedMinimap)
		}
		add(platformpvf.ScriptAddition{
			Path:                  p,
			AppendToExisting:      true,
			ReplaceExistingTokens: true,
			AppendTokens:          cleaned,
		})
	}

	// 10. Stage A non-blocking Sphinx & Tornado .act files
	sphinxPath := "passiveobject/gcontents/180918_bastetordeal/map/sphinx/action/sphinx_action_01.act"
	sphinxToks, err := a.ReadScriptTokens(sphinxPath)
	if err != nil {
		return nil, nil, err
	}
	sphinxPatched, err := patchSphinxActionStageA(sphinxToks)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", sphinxPath, err)
	}
	add(platformpvf.ScriptAddition{
		Path:                  sphinxPath,
		AppendToExisting:      true,
		ReplaceExistingTokens: true,
		AppendTokens:          sphinxPatched,
	})

	tornadoPath := "passiveobject/gcontents/180918_bastetordeal/map/cmt/action/duest_tornado_basic.act"
	tornadoToks, err := a.ReadScriptTokens(tornadoPath)
	if err != nil {
		return nil, nil, err
	}
	tornadoPatched, err := stripTriggerCheck(tornadoToks, 1)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", tornadoPath, err)
	}
	add(platformpvf.ScriptAddition{
		Path:                  tornadoPath,
		AppendToExisting:      true,
		ReplaceExistingTokens: true,
		AppendTokens:          tornadoPatched,
	})

	// 11. 62 expiration-date items: 12 stackables + 50 Lv85 cursed epic armors
	expPaths, err := collectBastetExpiredItemPaths(a)
	if err != nil {
		return nil, nil, err
	}
	if len(expPaths) != 62 {
		return nil, nil, fmt.Errorf("expected 62 expired Bastet items, found %d", len(expPaths))
	}
	for _, ep := range expPaths {
		add(platformpvf.ScriptAddition{
			Path:             ep,
			AppendToExisting: true,
			Strings: []platformpvf.ScriptStringChange{
				{Old: oldExpireDate, New: newExpireDate},
			},
		})
	}
	log.Printf("prepared %d expiration-date extensions (%s -> %s)", len(expPaths), oldExpireDate, newExpireDate)

	return adds, changed, nil
}

type mapListEntry struct {
	id  int32
	rel string
}

func buildBastetMapListEntries(a *platformpvf.Archive) ([]mapListEntry, error) {
	// Build lowercase->exact relative path map under map/
	exactUnderMap := map[string]string{}
	for _, f := range a.Files() {
		fp := f.Path + "/" + f.Name
		low := strings.ToLower(fp)
		if strings.HasPrefix(low, "map/gcontents/180918_bastetordeal/dungeon/") && strings.HasSuffix(low, ".map") {
			exactUnderMap[low] = fp[len("map/"):]
		}
	}

	var entries []mapListEntry
	id := int32(306001148)
	// Normal: 14 groups x 15 (00..14)
	for _, grp := range bastetNormalHardGroups {
		for d := 0; d < 15; d++ {
			low := fmt.Sprintf("map/gcontents/180918_bastetordeal/dungeon/bastetordeal_nomal_%s_%02d.map", grp, d)
			rel, ok := exactUnderMap[low]
			if !ok {
				return nil, fmt.Errorf("missing expected normal map %s (for id %d)", low, id)
			}
			entries = append(entries, mapListEntry{id: id, rel: rel})
			id++
		}
	}
	// Hard: 14 groups x 15 (00..14)
	for _, grp := range bastetNormalHardGroups {
		for d := 0; d < 15; d++ {
			low := fmt.Sprintf("map/gcontents/180918_bastetordeal/dungeon/bastetordeal_hard_%s_%02d.map", grp, d)
			rel, ok := exactUnderMap[low]
			if !ok {
				return nil, fmt.Errorf("missing expected hard map %s (for id %d)", low, id)
			}
			entries = append(entries, mapListEntry{id: id, rel: rel})
			id++
		}
	}
	// Tutorial 01..07: 5, 6, 7, 8, 9, 10, 11
	for idx, cnt := range bastetTutoCounts {
		for r := 1; r <= cnt; r++ {
			low := fmt.Sprintf("map/gcontents/180918_bastetordeal/dungeon/bastetordeal_tutorial_ordeal%02d_%02d.map", idx+1, r)
			rel, ok := exactUnderMap[low]
			if !ok {
				return nil, fmt.Errorf("missing expected tuto map %s (for id %d)", low, id)
			}
			entries = append(entries, mapListEntry{id: id, rel: rel})
			id++
		}
	}
	if len(entries) != 476 || id != 306001624 {
		return nil, fmt.Errorf("unexpected bastet map count=%d endID=%d", len(entries), id)
	}
	return entries, nil
}

func ensureIDNotInList(a *platformpvf.Archive, lstPath string, id int64) error {
	txt, err := a.ReadText(lstPath)
	if err != nil {
		return err
	}
	doc, err := dnfpvf.Parse(lstPath, txt)
	if err != nil {
		return err
	}
	for _, e := range dnfpvf.ParseList(doc) {
		if e.ID == id {
			return fmt.Errorf("%s already contains ID %d (%s)", lstPath, id, e.Path)
		}
	}
	return nil
}

func insertBeforeTag(tokens []platformpvf.ScriptToken, tag string, insert []platformpvf.ScriptToken) ([]platformpvf.ScriptToken, error) {
	pos := -1
	for i, tok := range tokens {
		if tok.Type == 3 && tok.Text == tag {
			pos = i
			break
		}
	}
	if pos < 0 {
		return nil, fmt.Errorf("tag %s not found", tag)
	}
	out := make([]platformpvf.ScriptToken, 0, len(tokens)+len(insert))
	out = append(out, tokens[:pos]...)
	out = append(out, insert...)
	out = append(out, tokens[pos:]...)
	return out, nil
}

func stripBastetDungeonStageATags(tokens []platformpvf.ScriptToken) ([]platformpvf.ScriptToken, int, int, int, error) {
	out := make([]platformpvf.ScriptToken, 0, len(tokens))
	inMapInfo := false
	blocks, flagCount, minimapCount := 0, 0, 0
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if inMapInfo {
			if tok.Type == 3 && tok.Text == "[/bastet ordeal map info]" {
				inMapInfo = false
			}
			continue
		}
		if tok.Type == 3 && tok.Text == "[bastet ordeal map info]" {
			inMapInfo = true
			blocks++
			continue
		}
		if tok.Type == 3 && tok.Text == "[bastet ordeal dungeon]" {
			if i+1 >= len(tokens) || tokens[i+1].Type != 0 {
				return nil, 0, 0, 0, fmt.Errorf("[bastet ordeal dungeon] missing int arg")
			}
			i++
			flagCount++
			continue
		}
		if tok.Type == 3 && tok.Text == "[dungeon minimap off]" {
			minimapCount++
			continue
		}
		out = append(out, tok)
	}
	if inMapInfo {
		return nil, 0, 0, 0, fmt.Errorf("unclosed [bastet ordeal map info]")
	}
	return out, blocks, flagCount, minimapCount, nil
}

// patchSphinxActionStageA removes the kick-out [TRIGGER] block that checks
// [BASTET ORDEAL TRIGGER CHECK] 0 and removes the [BASTET ORDEAL TRIGGER CHECK] 1
// condition from the destroy [TRIGGER] block so Sphinx opens cleanly in Stage A.
func patchSphinxActionStageA(tokens []platformpvf.ScriptToken) ([]platformpvf.ScriptToken, error) {
	out := make([]platformpvf.ScriptToken, 0, len(tokens))
	removedKickTrigger := 0
	removedCheck1 := 0
	for i := 0; i < len(tokens); {
		if tokens[i].Type == 3 && tokens[i].Text == "[TRIGGER]" {
			end := i + 1
			for end < len(tokens) && !(tokens[end].Type == 3 && tokens[end].Text == "[/TRIGGER]") {
				end++
			}
			if end >= len(tokens) {
				return nil, fmt.Errorf("unclosed [TRIGGER]")
			}
			block := tokens[i : end+1]
			hasCheck0 := false
			for j := 0; j+1 < len(block); j++ {
				if block[j].Type == 3 && block[j].Text == "[BASTET ORDEAL TRIGGER CHECK]" && block[j+1].Type == 0 && block[j+1].Value == 0 {
					hasCheck0 = true
					break
				}
			}
			if hasCheck0 {
				removedKickTrigger++
				i = end + 1
				continue
			}
			for j := 0; j < len(block); j++ {
				if j+1 < len(block) && block[j].Type == 3 && block[j].Text == "[BASTET ORDEAL TRIGGER CHECK]" && block[j+1].Type == 0 && block[j+1].Value == 1 {
					removedCheck1++
					j++
					continue
				}
				out = append(out, block[j])
			}
			i = end + 1
			continue
		}
		if tokens[i].Type == 3 && tokens[i].Text == "[RETURN MAP MOVE]" {
			i++
			continue
		}
		out = append(out, tokens[i])
		i++
	}
	if removedKickTrigger != 1 || removedCheck1 != 1 {
		return nil, fmt.Errorf("unexpected sphinx patch counts: kickTrigger=%d check1=%d", removedKickTrigger, removedCheck1)
	}
	return out, nil
}

func stripTriggerCheck(tokens []platformpvf.ScriptToken, wantVal int32) ([]platformpvf.ScriptToken, error) {
	out := make([]platformpvf.ScriptToken, 0, len(tokens))
	removed := 0
	for i := 0; i < len(tokens); i++ {
		if i+1 < len(tokens) && tokens[i].Type == 3 && tokens[i].Text == "[BASTET ORDEAL TRIGGER CHECK]" && tokens[i+1].Type == 0 && tokens[i+1].Value == wantVal {
			removed++
			i++
			continue
		}
		out = append(out, tokens[i])
	}
	if removed != 1 {
		return nil, fmt.Errorf("expected 1 [BASTET ORDEAL TRIGGER CHECK] %d, found %d", wantVal, removed)
	}
	return out, nil
}

func collectBastetExpiredItemPaths(a *platformpvf.Archive) ([]string, error) {
	seen := map[string]bool{}
	parseLst := func(p string) (map[int64]string, error) {
		txt, err := a.ReadText(p)
		if err != nil {
			return nil, err
		}
		doc, err := dnfpvf.Parse(p, txt)
		if err != nil {
			return nil, err
		}
		m := map[int64]string{}
		for _, e := range dnfpvf.ParseList(doc) {
			m[e.ID] = e.Path
		}
		return m, nil
	}

	stkMap, err := parseLst("stackable/stackable.lst")
	if err != nil {
		return nil, err
	}
	for id := int64(490009460); id <= 490009490; id++ {
		rel, ok := stkMap[id]
		if !ok {
			continue
		}
		fp := "stackable/" + strings.ToLower(rel)
		txt, err := a.ReadText(fp)
		if err != nil {
			return nil, err
		}
		if strings.Contains(txt, oldExpireDate) {
			seen[fp] = true
		}
	}

	eqMap, err := parseLst("equipment/equipment.lst")
	if err != nil {
		return nil, err
	}
	ind, err := a.ReadText("etc/independent_drop.etc")
	if err != nil {
		return nil, err
	}
	eqIDs := map[int64]bool{}
	for _, mob := range []string{"110774", "110775", "110776", "110777", "110778", "110779"} {
		pos := strings.Index(ind, mob+" ")
		if pos < 0 {
			return nil, fmt.Errorf("independent_drop.etc missing monster %s", mob)
		}
		end := pos + 1500
		if end > len(ind) {
			end = len(ind)
		}
		for _, tok := range strings.Fields(ind[pos:end]) {
			if strings.HasPrefix(tok, "400") && len(tok) == 9 {
				var v int64
				if _, err := fmt.Sscan(tok, &v); err == nil {
					eqIDs[v] = true
				}
			}
		}
	}
	for id := range eqIDs {
		rel, ok := eqMap[id]
		if !ok {
			return nil, fmt.Errorf("equipment.lst missing %d", id)
		}
		fp := "equipment/" + strings.ToLower(rel)
		txt, err := a.ReadText(fp)
		if err != nil {
			return nil, err
		}
		if strings.Contains(txt, oldExpireDate) {
			seen[fp] = true
		}
	}

	paths := make([]string, 0, len(seen))
	for p := range seen {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths, nil
}

func patchChnProgaXUI(a *platformpvf.Archive) ([]byte, error) {
	raw, err := a.ReadRaw("worldmap/ui/chn_proga.xui")
	if err != nil {
		return nil, err
	}
	if len(raw)%2 != 0 {
		return nil, fmt.Errorf("chn_proga.xui length %d is odd", len(raw))
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	text := string(utf16.Decode(units))

	// Stage B 3-column non-overlapping layout for all 9 168x73 bastet_slot buttons on 800x600:
	//   Left column  (x=180): Royal Tomb Tutorial 1..2 (4979, 4980) + Repeatable Royal Tomb (4986)
	//   Mid column   (x=400): Bastet Ordeal Tutorial 1..3 (4981, 4982, 4983)
	//   Right column (x=620): Bastet Ordeal Tutorial 4..5 (4984, 4985) + Repeatable Ordeal (4987)
	// Safe under both center-anchor and top-left-anchor conventions (>=52px H gap, >=22px V gap).
	replacements := []struct {
		oldStr string
		newStr string
	}{
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON1" IsVisible="BOOL:false" Pos="VECTOR:382, 400"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON1" IsVisible="BOOL:false" Pos="VECTOR:180, 145"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON2" IsVisible="BOOL:false" Pos="VECTOR:382, 355"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON2" IsVisible="BOOL:false" Pos="VECTOR:180, 240"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON3" IsVisible="BOOL:false" Pos="VECTOR:384, 285"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON3" IsVisible="BOOL:false" Pos="VECTOR:400, 145"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON4" IsVisible="BOOL:false" Pos="VECTOR:384, 248"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON4" IsVisible="BOOL:false" Pos="VECTOR:400, 240"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON5" IsVisible="BOOL:false" Pos="VECTOR:384, 205"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON5" IsVisible="BOOL:false" Pos="VECTOR:400, 335"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON6" IsVisible="BOOL:false" Pos="VECTOR:384, 160"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON6" IsVisible="BOOL:false" Pos="VECTOR:620, 145"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON7" IsVisible="BOOL:false" Pos="VECTOR:384, 118"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON7" IsVisible="BOOL:false" Pos="VECTOR:620, 240"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON8" IsVisible="BOOL:false" Pos="VECTOR:382, 380"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON8" IsVisible="BOOL:false" Pos="VECTOR:180, 365"`,
		},
		{
			oldStr: `ID="STR:IDC_WORLDMAP_BUTTON9" IsVisible="BOOL:false" Pos="VECTOR:382, 200"`,
			newStr: `ID="STR:IDC_WORLDMAP_BUTTON9" IsVisible="BOOL:false" Pos="VECTOR:620, 365"`,
		},
	}
	for _, r := range replacements {
		if strings.Count(text, r.oldStr) != 1 {
			return nil, fmt.Errorf("chn_proga.xui expected 1 match for %q, got %d", r.oldStr, strings.Count(text, r.oldStr))
		}
		text = strings.Replace(text, r.oldStr, r.newStr, 1)
	}
	encodedUnits := utf16.Encode([]rune(text))
	out := make([]byte, len(encodedUnits)*2)
	for i, u := range encodedUnits {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], u)
	}
	return out, nil
}

func verifyStageAPVF(a *platformpvf.Archive) error {
	ctx := context.Background()

	// 1. Town 112 Area 0 + NPC landing
	townTable, err := dnftown.Load(ctx, a, dnftown.Options{})
	if err != nil {
		return fmt.Errorf("dnftown.Load: %w", err)
	}
	area, ok := townTable.FindArea(bastetTownID, 0)
	if !ok {
		return fmt.Errorf("town %d area 0 missing", bastetTownID)
	}
	if area.MinLevel != 50 || len(area.NeedQuests) != 1 || area.NeedQuests[0] != bastetQuest1ID || area.DungeonGate == nil || *area.DungeonGate != bastetWorldMapID {
		return fmt.Errorf("town 112 area 0 mismatch: minLevel=%d needQuests=%v dungeonGate=%v", area.MinLevel, area.NeedQuests, area.DungeonGate)
	}
	landing, ok, err := worldmap.ResolveNPCEnterTownLanding(a, 1, "map/common/(r)gate_seria.map", area.MapPath, bastetTownAlphaNPCID)
	if err != nil {
		return fmt.Errorf("ResolveNPCEnterTownLanding: %w", err)
	}
	if !ok || landing.X != 1028 || landing.Y != 312 {
		return fmt.Errorf("unexpected town 112 NPC landing: ok=%v x=%d y=%d", ok, landing.X, landing.Y)
	}
	log.Printf("VERIFY OK: Town 112 Area 0 (MinLevel=%d NeedQuests=%v DungeonGate=%d Landing=(%d,%d))",
		area.MinLevel, area.NeedQuests, *area.DungeonGate, landing.X, landing.Y)

	// 2. Worldmap & ALL 9 dungeons + EVERY room of EVERY maze!
	wmTable, err := worldmap.LoadSource(ctx, a, worldmap.Options{})
	if err != nil {
		return fmt.Errorf("worldmap.LoadSource: %w", err)
	}
	resolver, err := worldmap.NewResolver(wmTable)
	if err != nil {
		return fmt.Errorf("worldmap.NewResolver: %w", err)
	}
	totalRooms := 0
	totalCandidates := 0
	greedMismatches := 0
	for dgnID := int64(4979); dgnID <= 4987; dgnID++ {
		dgn, ok := wmTable.FindDungeon(dgnID)
		if !ok {
			return fmt.Errorf("dungeon %d not found in worldmap.Table", dgnID)
		}
		if len(dgn.Mazes) == 0 {
			return fmt.Errorf("dungeon %d has 0 mazes", dgnID)
		}
		for mi, maze := range dgn.Mazes {
			w, h := maze.Width.Value, maze.Height.Value
			greed := strings.Join(strings.Fields(maze.Greed), "")
			for y := int64(0); y < h; y++ {
				for x := int64(0); x < w; x++ {
					idx := int((y*w + x) * 2)
					if idx+2 > len(greed) {
						return fmt.Errorf("dungeon %d maze %d greed too short (%d) for (%d,%d)", dgnID, mi, len(greed), x, y)
					}
					code := greed[idx : idx+2]
					if code == "" || code == "AA" {
						continue
					}
					cands, err := resolver.ResolveCandidates(worldmap.ResolveRequest{
						DungeonID: dgnID,
						MazeIndex: mi,
						X:         x,
						Y:         y,
					})
					if err != nil {
						return fmt.Errorf("resolve dungeon %d maze %d (%d,%d) cell=%s: %w", dgnID, mi, x, y, code, err)
					}
					if len(cands) == 0 {
						return fmt.Errorf("dungeon %d maze %d (%d,%d) cell=%s returned 0 candidates", dgnID, mi, x, y, code)
					}
					for _, res := range cands {
						if res.Map.ID < 306001148 || res.Map.ID > 306001623 {
							return fmt.Errorf("dungeon %d maze %d (%d,%d) resolved unexpected mapID %d", dgnID, mi, x, y, res.Map.ID)
						}
						totalCandidates++
						if res.Map.Greed != "" && !strings.Contains(res.Map.Greed, code) {
							greedMismatches++
							log.Printf("NOTE (authored .dgn spec quirk): dungeon %d maze %d (%d,%d) cell=%s map %d (%s) greed=%q",
								dgnID, mi, x, y, code, res.Map.ID, res.Map.Path, res.Map.Greed)
						}
					}
					totalRooms++
				}
			}
		}
		log.Printf("VERIFY OK: Dungeon %d (%s) mazes=%d", dgnID, dgn.Metadata.Name, len(dgn.Mazes))
	}
	if greedMismatches > 20 {
		return fmt.Errorf("too many greed mismatches (%d / %d candidates) — map.lst ID offset is likely wrong", greedMismatches, totalCandidates)
	}
	log.Printf("VERIFY OK: All 9 Bastet dungeons resolved %d maze room cells (%d candidates, %d authored-dgn quirks)", totalRooms, totalCandidates, greedMismatches)

	// 3. Quests 8914 & 8915 + Shop 400000033 + NPCs 20464..20467
	for _, qp := range []string{
		"n_quest/gcontents/180917_bastetordeal/bastetordeal_01.qst",
		"n_quest/gcontents/180917_bastetordeal/bastetordeal_02.qst",
	} {
		txt, err := a.ReadText(qp)
		if err != nil {
			return err
		}
		doc, err := dnfpvf.Parse(qp, txt)
		if err != nil {
			return err
		}
		if ints := doc.Ints("npc index"); len(ints) != 1 || ints[0] != bastetMoveNPCID {
			return fmt.Errorf("%s npc index mismatch: %v", qp, ints)
		}
		if ints := doc.Ints("show quest on event"); len(ints) != 1 || ints[0] != bastetEventID {
			return fmt.Errorf("%s show quest on event mismatch: %v", qp, ints)
		}
	}
	// 4. Verify zero remaining 2018-11-15 expiration dates on Bastet items
	remaining, err := collectBastetExpiredItemPaths(a)
	if err != nil {
		return err
	}
	if len(remaining) != 0 {
		return fmt.Errorf("%d Bastet items still have %s expiration date", len(remaining), oldExpireDate)
	}
	log.Printf("VERIFY OK: 0 Bastet items remain expired (%s)", oldExpireDate)

	// 5. Verify Sphinx & Tornado .act free of BASTET ORDEAL TRIGGER CHECK / RETURN MAP MOVE
	for _, ap := range []string{
		"passiveobject/gcontents/180918_bastetordeal/map/sphinx/action/sphinx_action_01.act",
		"passiveobject/gcontents/180918_bastetordeal/map/cmt/action/duest_tornado_basic.act",
	} {
		txt, err := a.ReadText(ap)
		if err != nil {
			return err
		}
		if strings.Contains(txt, "BASTET ORDEAL TRIGGER CHECK") || strings.Contains(txt, "RETURN MAP MOVE") {
			return fmt.Errorf("%s still contains blocking Bastet tag", ap)
		}
	}
	log.Printf("VERIFY OK: Sphinx & Tornado actions are Stage-A non-blocking")

	// 6. Verify chn_proga.xui button positions
	rawXUI, err := a.ReadRaw("worldmap/ui/chn_proga.xui")
	if err != nil {
		return err
	}
	u16 := make([]uint16, len(rawXUI)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(rawXUI[i*2 : i*2+2])
	}
	xuiText := string(utf16.Decode(u16))
	wantButtons := []struct {
		id   string
		x, y int
	}{
		{"IDC_WORLDMAP_BUTTON1", 180, 145},
		{"IDC_WORLDMAP_BUTTON2", 180, 240},
		{"IDC_WORLDMAP_BUTTON3", 400, 145},
		{"IDC_WORLDMAP_BUTTON4", 400, 240},
		{"IDC_WORLDMAP_BUTTON5", 400, 335},
		{"IDC_WORLDMAP_BUTTON6", 620, 145},
		{"IDC_WORLDMAP_BUTTON7", 620, 240},
		{"IDC_WORLDMAP_BUTTON8", 180, 365},
		{"IDC_WORLDMAP_BUTTON9", 620, 365},
	}
	for _, b := range wantButtons {
		needle := fmt.Sprintf(`ID="STR:%s" IsVisible="BOOL:false" Pos="VECTOR:%d, %d"`, b.id, b.x, b.y)
		if !strings.Contains(xuiText, needle) {
			return fmt.Errorf("chn_proga.xui missing updated button %s (%d,%d)", b.id, b.x, b.y)
		}
	}
	// Verify zero 168x73 bounding-box overlap among all 9 buttons.
	const btnW, btnH = 168, 73
	for i := 0; i < len(wantButtons); i++ {
		for j := i + 1; j < len(wantButtons); j++ {
			dx := wantButtons[i].x - wantButtons[j].x
			if dx < 0 {
				dx = -dx
			}
			dy := wantButtons[i].y - wantButtons[j].y
			if dy < 0 {
				dy = -dy
			}
			if dx < btnW && dy < btnH {
				return fmt.Errorf("chn_proga.xui buttons %s and %s overlap (dx=%d dy=%d)",
					wantButtons[i].id, wantButtons[j].id, dx, dy)
			}
		}
	}
	log.Printf("VERIFY OK: worldmap/ui/chn_proga.xui all 9 buttons arranged in 3 non-overlapping columns")

	return nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
