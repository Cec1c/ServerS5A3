//go:build pvfaudit

package dnfbridge

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

// Follow the actual shop and multi-purchase reward graph, including inner
// boxes whose names have no festival keyword. The visited set permits shared
// dependencies and cycles without imposing a depth cutoff.
func TestFestivalBoxRewardGraph(t *testing.T) {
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
	type node struct {
		ID         uint32
		Name, Type string
		Rewards    []uint32 `json:",omitempty"`
		Errors     []string `json:",omitempty"`
	}
	var queue []uint32
	for commodity := range shop.festivals.Commodities {
		p, ok := shop.Product(commodity)
		if !ok {
			t.Fatalf("missing commodity %d", commodity)
		}
		queue = append(queue, p.ItemID)
	}
	for _, p := range shop.festivals.Periods {
		if p.Repeat.Item != 0 {
			queue = append(queue, p.Repeat.Item)
		}
		for _, r := range p.Tiers {
			queue = append(queue, r.Item)
		}
	}
	roots := map[uint32]bool{}
	for _, id := range queue {
		roots[id] = true
	}
	visited := map[uint32]bool{}
	var nodes []node
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		n := node{ID: id}
		d, e := shop.items.ResolveItem(id)
		if e != nil {
			n.Errors = []string{e.Error()}
			nodes = append(nodes, n)
			continue
		}
		n.Name, n.Type = d.Name, d.StackableType
		refs := map[uint32]bool{}
		switch d.StackableType {
		case "[usable cera package]":
			box, e := resolveCurrentCeraPackageDefinition(shop.items, id)
			if e != nil {
				n.Errors = append(n.Errors, e.Error())
				break
			}
			var choices []currentCeraPackageChoice
			for _, avatar := range box.AvatarItemIDs {
				choices = append(choices, currentCeraPackageChoice{ItemID: avatar})
			}
			if _, e = validateCurrentCeraPackageChoices(box, choices); e != nil {
				n.Errors = append(n.Errors, e.Error())
			}
			for _, r := range box.Rewards {
				refs[r.Definition.ItemID] = true
			}
		case "[booster selection]":
			box, e := resolveCurrentBoosterDefinition(shop.items, id, currentBoosterRequestSelection)
			if e != nil {
				n.Errors = append(n.Errors, e.Error())
				break
			}
			for _, r := range box.Selection {
				refs[r.ItemID] = true
			}
			row := festivalBoxAuditRow{ID: id}
			auditFestivalSelection(shop.items, &row)
			for reason := range row.Errors {
				n.Errors = append(n.Errors, reason)
			}
		case "[booster]", "[booster random]", "[cera booster]", "[upgradable legacy]", "[random upgradable legacy]":
			box, e := resolveCurrentBoosterDefinition(shop.items, id, currentBoosterRequestRandom)
			if e != nil {
				n.Errors = append(n.Errors, e.Error())
				break
			}
			for _, group := range box.Random.Groups {
				for _, r := range group.Entries {
					if r.Weight <= 0 || r.ItemID <= 0 {
						continue
					}
					child := uint32(r.ItemID)
					refs[child] = true
					_, e := resolveCurrentBoosterRewards(shop.items, map[uint32]uint32{child: uint32(r.Count)}, nil, dnfrepo.ItemStack{ItemID: int64(id)}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
					if e != nil {
						n.Errors = append(n.Errors, e.Error())
					}
				}
			}
		case "[cera package]":
			box, e := resolveCurrentInventoryMagicBox(shop.items, a, int64(id))
			if e != nil || box.Kind == "" {
				n.Errors = append(n.Errors, fmt.Sprintf("legacy package has no inventory grant: %v", e))
			}
		default:
			continue // An ordinary reward is a terminal node.
		}
		for child := range refs {
			n.Rewards = append(n.Rewards, child)
			queue = append(queue, child)
		}
		sort.Slice(n.Rewards, func(i, j int) bool { return n.Rewards[i] < n.Rewards[j] })
		sort.Strings(n.Errors)
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	result := struct {
		Roots, Visited int
		Nodes          []node
	}{len(roots), len(visited), nodes}
	b, e := json.MarshalIndent(result, "", " ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(os.Getenv("DNFBRIDGE_BOX_GRAPH"), b, 0600); e != nil {
		t.Fatal(e)
	}
	if len(roots) == 0 || !visited[490702367] || !visited[490702327] {
		t.Fatal("festival reward graph incomplete")
	}
	for _, n := range nodes {
		if len(n.Errors) > 0 {
			t.Errorf("reachable item %d %s: %v", n.ID, n.Name, n.Errors)
		}
	}
	t.Logf("roots=%d visited=%d boxes=%d", len(roots), len(visited), len(nodes))
}
