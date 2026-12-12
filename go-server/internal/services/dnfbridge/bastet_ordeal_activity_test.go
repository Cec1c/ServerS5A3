package dnfbridge

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"

	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestBuildCurrentActivityEventInfoBodyBastetOrdeal2471(t *testing.T) {
	without, err := buildCurrentActivityEventInfoBodyWithRuntimeActivitiesPortedAndBattlePass(
		[]uint32{1001},
		3600,
		false, false, false, false, true,
		0,
		false, false, false, false, false,
		nil,
		false, false, false, false,
		currentPortedCatalog{},
		false,
		false,
		false,
	)
	if err != nil {
		t.Fatalf("build without bastet: %v", err)
	}
	with, err := buildCurrentActivityEventInfoBodyWithRuntimeActivitiesPortedAndBattlePass(
		[]uint32{1001},
		3600,
		false, false, false, false, true,
		0,
		false, false, false, false, false,
		nil,
		false, false, false, false,
		currentPortedCatalog{},
		false,
		false,
		true,
	)
	if err != nil {
		t.Fatalf("build with bastet: %v", err)
	}

	baseWithout := binary.LittleEndian.Uint16(without[:2])
	baseWith := binary.LittleEndian.Uint16(with[:2])
	if baseWith != baseWithout+1 {
		t.Fatalf("expected base_catalog_count +1: without=%d with=%d", baseWithout, baseWith)
	}

	// Verify the trailing active row carries event 2471 + 12 zero params (2 + 48 = 50 bytes).
	if len(with) < 50 {
		t.Fatalf("unexpected short body len=%d", len(with))
	}
	lastActive := with[len(with)-50:]
	if gotID := binary.LittleEndian.Uint16(lastActive[:2]); gotID != currentBastetOrdealEventID {
		t.Fatalf("expected trailing active event id %d, got %d", currentBastetOrdealEventID, gotID)
	}
	for i := 2; i < 50; i++ {
		if lastActive[i] != 0 {
			t.Fatalf("expected zero active param byte at offset %d, got %d", i, lastActive[i])
		}
	}
}

func TestValidateCurrentBastetOrdealActivityRealPVFs(t *testing.T) {
	patchedPath := os.Getenv("DNFBRIDGE_BASTET_PATCHED_PVF")
	if patchedPath == "" {
		t.Skip("set DNFBRIDGE_BASTET_PATCHED_PVF to validate against patched Script.bastet-stageA.pvf")
	}
	patched, err := platformpvf.Open(patchedPath)
	if err != nil {
		t.Fatalf("open patched PVF %s: %v", patchedPath, err)
	}
	if err := validateCurrentBastetOrdealActivity(patched); err != nil {
		t.Fatalf("validateCurrentBastetOrdealActivity on patched PVF failed: %v", err)
	}

	for _, missing := range []string{"8918", "worldmap/20180918_bastetordeal.wdm", "n_quest/gcontents/180917_bastetordeal/bastetordeal_tuto_07.qst"} {
		if err := validateCurrentBastetOrdealActivity(partialBastetSource{patched, missing}); err == nil {
			t.Errorf("activity enabled without %s", missing)
		}
	}
	if origPath := os.Getenv("DNFBRIDGE_BASTET_ORIG_PVF"); origPath != "" {
		orig, err := platformpvf.Open(origPath)
		if err != nil {
			t.Fatalf("open orig PVF %s: %v", origPath, err)
		}
		if err := validateCurrentBastetOrdealActivity(orig); err == nil {
			t.Fatalf("expected validateCurrentBastetOrdealActivity to reject unpatched original PVF")
		}
	}
}

func TestCurrentBastetOrdealActivityAvailableNilAndUnpatchedGuard(t *testing.T) {
	var nilSvc *Service
	if nilSvc.currentBastetOrdealActivityAvailable() {
		t.Fatal("nil service must not report bastet ordeal available")
	}
	svc := &Service{options: options{currentClientVersion: "legacy"}}
	if svc.currentBastetOrdealActivityAvailable() {
		t.Fatal("non official-24.9 service must not report bastet ordeal available")
	}
}

type partialBastetSource struct {
	*platformpvf.Archive
	missing string
}

func (s partialBastetSource) ReadText(path string) (string, error) {
	if path == s.missing {
		return "", os.ErrNotExist
	}
	text, err := s.Archive.ReadText(path)
	if path == "n_quest/quest.lst" && s.missing == "8918" {
		text = strings.ReplaceAll(text, "8918", "9918")
	}
	return text, err
}
