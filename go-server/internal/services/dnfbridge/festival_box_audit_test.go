//go:build pvfaudit

package dnfbridge

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/festival"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

// The native writer always emits all selected IDs. Only avatar choices have
// an additional attribute record. Ordinary item selections end in two zeros.
func festivalChoiceBody(category uint16, rows []currentBoosterSelectionCandidate) []byte {
	b := binary.LittleEndian.AppendUint16(nil, 75)
	b = binary.LittleEndian.AppendUint16(b, category)
	var attributes []byte
	for _, r := range rows {
		b = binary.LittleEndian.AppendUint32(b, r.ItemID)
		if r.CategoryKind != 0 {
			attributes = binary.LittleEndian.AppendUint32(attributes, r.ItemID)
			attributes = append(attributes, r.Option)
		}
	}
	b = append(b, byte(len(attributes)/5))
	b = append(b, attributes...)
	return append(b, 0)
}

type festivalBoxAuditRow struct {
	ID                                   uint32
	Name, Path, Type                     string
	Tier, FestivalShop, PackageSelection bool
	Cases                                int
	Errors                               map[string]int `json:",omitempty"`
}

func (r *festivalBoxAuditRow) check(err error) {
	r.Cases++
	if err != nil {
		if r.Errors == nil {
			r.Errors = map[string]int{}
		}
		r.Errors[err.Error()]++
	}
}

func auditFestivalSelection(c *pvfDungeonDropCatalog, r *festivalBoxAuditRow) {
	d, err := resolveCurrentBoosterDefinition(c, r.ID, currentBoosterRequestSelection)
	if err != nil {
		r.check(err)
		return
	}
	for category, rows := range d.SelectionCategory {
		if len(rows) == 0 {
			continue
		}
		var fixed, optional []currentBoosterSelectionCandidate
		for _, row := range rows {
			if row.DefaultSelected {
				fixed = append(fixed, row)
			} else {
				optional = append(optional, row)
			}
		}
		required := d.SelectionRequired
		if required == 0 {
			required = len(rows)
		}
		slots := required - len(fixed)
		if slots < 0 || slots > len(optional) {
			r.check(fmt.Errorf("category %d: %d available for %d choices", category, len(rows), required))
			continue
		}
		// Rotate through the optional rows. Every selectable reward appears in at
		// least one legal request, without combinatorial enumeration on large boxes.
		n := len(optional)
		if slots == 0 || slots == len(optional) {
			n = 1
		}
		for i := 0; i < n; i++ {
			selected := append([]currentBoosterSelectionCandidate(nil), fixed...)
			for k := 0; k < slots; k++ {
				selected = append(selected, optional[(i+k)%len(optional)])
			}
			req, e := parseCurrentBoosterOpenRequest(festivalChoiceBody(category, selected))
			if e == nil {
				amounts, options, err := resolveCurrentBoosterRewardAmounts(d, req, nil)
				e = err
				if e == nil {
					for _, v := range selected {
						if amounts[v.ItemID] != v.Count {
							e = fmt.Errorf("wrong quantity for %d", v.ItemID)
						}
					}
				}
				if e == nil {
					rewards, err := resolveCurrentBoosterRewards(c, amounts, options, dnfrepo.ItemStack{ItemID: int64(r.ID)}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
					e = err
					if e == nil {
						e = applyCurrentBoosterSelectionUpgrades(d, req, rewards)
					}
				}
			}
			r.check(e)
		}
	}
}

func TestFestivalBoxArchiveAudit(t *testing.T) {
	a, err := platformpvf.Open(os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE"))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.EnableBoundedReadCaches(64<<20, 64<<20); err != nil {
		t.Fatal(err)
	}
	shop, err := newPVFCeraShopCatalog(a)
	if err != nil {
		t.Fatal(err)
	}
	c := shop.items
	doc, err := parseDungeonCardPVFDocument(a, festival.PVFPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := festival.Parse(doc)
	if err != nil || f == nil {
		t.Fatalf("festival catalog: %v", err)
	}
	tiers := map[uint32]bool{}
	for _, p := range f.Periods {
		for _, v := range p.Tiers {
			tiers[v.Item] = true
		}
		if p.Repeat.Item != 0 {
			tiers[p.Repeat.Item] = true
		}
	}
	if v := f.Periods[201807].Tiers[4]; v.Item != 490702367 || v.Count != 1 {
		t.Fatalf("unexpected fourth tier %+v", v)
	}
	shopItems := map[uint32]bool{}
	for commodity := range f.Commodities {
		if product, ok := shop.Product(commodity); ok {
			shopItems[product.ItemID] = true
		}
	}
	ids := map[int][]uint32{}
	var missing []uint32
	for _, id := range c.stackableIDs {
		found := false
		for _, path := range dungeonDropTextCandidates("stackable", c.itemRefs[id].path) {
			if idx := a.FindFileIndex(path); idx >= 0 {
				ids[idx] = append(ids[idx], id)
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, id)
		}
	}
	var rows []festivalBoxAuditRow
	var paths []string
	for _, file := range a.Files() {
		if strings.HasSuffix(strings.ToLower(file.ArchivePath), ".stk") || len(ids[file.Index]) > 0 {
			paths = append(paths, file.ArchivePath)
		}
	}
	a.VisitTextsGrouped(paths, func(i int, text string, readErr error) {
		if readErr != nil {
			t.Fatal(readErr)
		}
		path := paths[i]
		doc, e := dnfpvf.Parse(path, text)
		if e != nil {
			for _, id := range ids[a.FindFileIndex(path)] {
				r := festivalBoxAuditRow{ID: id, Path: path, Type: "unreadable script"}
				r.check(e)
				rows = append(rows, r)
			}
			return
		}
		typ, _ := doc.Text("stackable type")
		name, _ := doc.Text("name")
		_, hasSel := doc.Section("booster select category")
		_, hasPackageSel := doc.Section("package data selection")
		holiday := false
		for _, term := range []string{"夏日", "春节", "国庆", "五一", "劳动节", "新春", "金秋", "耕耘", "盛晴", "热舞一夏", "节日"} {
			if strings.Contains(name, term) {
				holiday = true
				break
			}
		}
		items := ids[a.FindFileIndex(path)]
		if len(items) == 0 {
			items = []uint32{0}
		}
		for _, id := range items {
			if !(typ == "[booster selection]" || typ == "[usable cera package]" || hasSel || hasPackageSel || tiers[id] || shopItems[id] || (holiday && (strings.Contains(typ, "booster") || strings.Contains(typ, "package")))) {
				continue
			}
			rows = append(rows, festivalBoxAuditRow{ID: id, Path: path, Name: name, Type: typ, Tier: tiers[id], FestivalShop: shopItems[id], PackageSelection: hasPackageSel})
		}
	})
	for _, id := range missing {
		r := festivalBoxAuditRow{ID: id, Path: c.itemRefs[id].path, Type: "missing indexed script", Tier: tiers[id], FestivalShop: shopItems[id]}
		r.check(fmt.Errorf("indexed script missing"))
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ID == rows[j].ID {
			return rows[i].Path < rows[j].Path
		}
		return rows[i].ID < rows[j].ID
	})
	failed, cases := 0, 0
	for i := range rows {
		r := &rows[i]
		switch {
		case len(r.Errors) > 0: // Already recorded a read failure.
		case r.ID == 0:
			r.check(fmt.Errorf("no stackable.lst ID"))
		case r.Type == "[booster selection]":
			auditFestivalSelection(c, r)
		case r.Type == "[usable cera package]":
			d, e := resolveCurrentCeraPackageDefinition(c, r.ID)
			if e == nil {
				var choices []currentCeraPackageChoice
				for _, id := range d.AvatarItemIDs {
					choices = append(choices, currentCeraPackageChoice{ItemID: id})
				}
				_, e = validateCurrentCeraPackageChoices(d, choices)
			}
			r.check(e)
			if r.PackageSelection {
				r.check(fmt.Errorf("package data selection is absent from op518 reward projection"))
			}
		case strings.Contains(r.Type, "booster"):
			d, e := resolveCurrentBoosterDefinition(c, r.ID, currentBoosterRequestRandom)
			if e == nil {
				for _, g := range d.Random.Groups {
					for _, v := range g.Entries {
						if v.ItemID > 0 && v.Weight > 0 {
							_, e := c.ResolveItem(uint32(v.ItemID))
							r.check(e)
						}
					}
				}
			} else {
				r.check(e)
			}
		default:
			resolution, e := resolveCurrentInventoryMagicBox(c, a, int64(r.ID))
			if e == nil && (resolution.Kind == "" || resolution.Kind == "unsupported") {
				e = fmt.Errorf("inventory magic box has no grant route for %s", r.Type)
			}
			r.check(e)
		}
		if len(r.Errors) > 0 {
			failed++
		}
		cases += r.Cases
	}
	result := struct {
		Scripts, Indexed, Tiers, Cases, Failed int
		Rows                                   []festivalBoxAuditRow
	}{len(paths), len(c.stackableIDs), len(tiers), cases, failed, rows}
	out, err := json.MarshalIndent(result, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("DNFBRIDGE_BOX_AUDIT"), out, 0600); err != nil {
		t.Fatal(err)
	}
	if cases == 0 || len(paths) == 0 {
		t.Fatal("empty scan")
	}
	// Pin the boxes whose baseline rejection was repaired. Report all other
	// catalog findings as well, including unindexed historical resources.
	expectedJSON, err := os.ReadFile("testdata/festival_box_repaired.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected map[uint32]int
	if err = json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatal(err)
	}
	if len(expected) == 0 {
		t.Fatal("empty regression inventory")
	}
	for _, r := range rows {
		count, tracked := expected[r.ID]
		if tracked || r.Tier || r.FestivalShop {
			if len(r.Errors) > 0 || r.Cases == 0 || r.Cases < count {
				t.Errorf("box %d (%s) cases=%d expected at least %d errors=%v", r.ID, r.Name, r.Cases, count, r.Errors)
			}
			delete(expected, r.ID)
		}
	}
	if len(expected) > 0 {
		t.Errorf("repaired boxes absent from scan: %v", expected)
	}
	t.Logf("scripts=%d indexed=%d tiers=%d boxes=%d cases=%d with findings=%d", len(paths), len(c.stackableIDs), len(tiers), len(rows), cases, failed)
}
