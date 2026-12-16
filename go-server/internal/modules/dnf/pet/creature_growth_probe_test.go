package pet

import (
	"os"
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

// 对真实 Script.pvf 验证型号链与矿石 action 解析。设置环境变量才运行。
func TestRealPVFCreatureGrowthChain(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_CREATURE_GROWTH_PVF")
	if path == "" {
		t.Skip("requires real PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := NewPVFCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := BuildCreatureGrowthChain(catalog)
	if err != nil {
		t.Fatal("build chain:", err)
	}
	if chain.byStage[4] != 100330625 || chain.itemMeta[100330626].Branch != "physical" {
		t.Fatalf("unexpected chain: stages=%v meta=%v", chain.byStage, chain.itemMeta[100330626])
	}
	text, err := archive.ReadText("stackable/cash/chn_20140225_growth_mechanic/chn_material_suspecious_ore_2683441.stk")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := dnfpvf.Parse("ore", text)
	if err != nil {
		t.Fatal(err)
	}
	if mode, ok := IsCreatureGrowthMaterialDocument(doc); !ok || mode != 0 {
		t.Fatalf("ore mode=%d ok=%v", mode, ok)
	}
	next, ok := ResolveCreatureGrowthNext(chain, 100330625, 1, nil)
	if !ok || next.NextItemID != 100330626 {
		t.Fatalf("stage4->C=%+v ok=%v", next, ok)
	}
}
