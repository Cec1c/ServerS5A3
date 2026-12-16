package pet

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

func TestCreatureGrowthChainFromStubCatalog(t *testing.T) {
	// 用最小 equipment.lst + 文件名推导型号链，不依赖真 PVF。
	lst := "[equipment]\n" +
		"100330534\t`creature/chn_mechanic/chn_mechanic_1_0_0_100330534.equ`\n" +
		"100330623\t`creature/chn_mechanic/chn_mechanic_2_0_0_100330623.equ`\n" +
		"100330624\t`creature/chn_mechanic/chn_mechanic_3_0_0_100330624.equ`\n" +
		"100330625\t`creature/chn_mechanic/chn_mechanic_4_0_0_100330625.equ`\n" +
		"100330626\t`creature/chn_mechanic/chn_mechanic_5_physical_1_100330626.equ`\n" +
		"100330627\t`creature/chn_mechanic/chn_mechanic_5_physical_2_100330627.equ`\n" +
		"100330632\t`creature/chn_mechanic/chn_mechanic_5_magical_1_100330632.equ`\n" +
		"100330656\t`creature/chn_mechanic/chn_mechanic_5_physical_6_dragon_100330656.equ`\n"
	var expLines strings.Builder
	for i := 1; i <= MaxCreatureLevel; i++ {
		fmt.Fprintf(&expLines, "%d\n", i*100)
	}
	catalog, err := NewPVFCatalog(stubGrowthSource{"equipment/equipment.lst": lst, "creature/exptable.tbl": expLines.String()})
	if err != nil {
		t.Fatal(err)
	}
	chain, err := BuildCreatureGrowthChain(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if chain.byStage[4] != 100330625 {
		t.Fatalf("stage4=%d", chain.byStage[4])
	}
	// dragon 变体必须被排除。
	if _, ok := chain.itemMeta[100330656]; ok {
		t.Fatal("dragon variant must not be in model chain")
	}
	// 型号4 按分支1 -> physical C 型；再洗型号只在 physical 分支内。
	next, ok := ResolveCreatureGrowthNext(chain, 100330625, 1, rand.New(rand.NewSource(1)))
	if !ok || next.NextItemID != 100330626 || next.Tier != 3 || next.BranchName != "physical" {
		t.Fatalf("stage4 next=%+v ok=%v", next, ok)
	}
	// physical 分支只有 model 1/2：C 只能升或平，不会出现 magical。
	next2, ok := ResolveCreatureGrowthNext(chain, 100330626, 0, rand.New(rand.NewSource(1)))
	if !ok || next2.BranchName != "physical" {
		t.Fatalf("C next=%+v ok=%v", next2, ok)
	}
	if next2.NextItemID != 100330626 && next2.NextItemID != 100330627 {
		t.Fatalf("C next item out of physical branch: %d", next2.NextItemID)
	}
	if CreatureGrowthRequiredCount(next.Tier) != 50 || CreatureGrowthRequiredCount(next2.Tier) != 10 {
		t.Fatal("required counts mismatch")
	}
}

func TestCreatureGrowthMaterialMode(t *testing.T) {
	doc, err := dnfpvf.Parse("x", "[action type]\n\t`[creature growth]`\t0\t1\t1\t2\t3\n")
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := IsCreatureGrowthMaterialDocument(doc)
	if !ok || mode != 0 {
		t.Fatalf("growth material mode=%d ok=%v", mode, ok)
	}
	other, _ := dnfpvf.Parse("x", "[action type]\n\t`[add fatigue]`\t58\n")
	if _, ok := IsCreatureGrowthMaterialDocument(other); ok {
		t.Fatal("non creature growth accepted")
	}
}

type stubGrowthSource map[string]string

func (s stubGrowthSource) ReadText(p string) (string, error) {
	if v, ok := s[p]; ok {
		return v, nil
	}
	return "", errStubGrowthPath(p)
}

type errStubGrowthPath string

func (e errStubGrowthPath) Error() string { return "stub growth path missing: " + string(e) }
