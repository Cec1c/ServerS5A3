package dnfbridge

import (
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestPVPPrivateInitialEquipmentUsesCurrentActorSlots(t *testing.T) {
	// These are the eleven worn slots produced by private-character creation.
	// The private source marker must follow the same legacy worn-slot mapping as
	// the ordinary PVF starter marker.
	cases := []struct {
		worn, actor int16
	}{
		{11, 12}, {13, 14}, {14, 15}, {15, 16}, {16, 17}, {17, 18},
		{18, 19}, {19, 20}, {20, 21}, {21, 22}, {22, 23},
	}
	for _, tc := range cases {
		entry := dnfrepo.EquipmentEntry{
			SlotIndex: tc.worn,
			ItemID:    100000 + int64(tc.worn),
			Extra: map[string]string{
				"source": dnfrepo.PVPPrivateInitialEquipmentSource,
			},
		}
		if got, ok := currentEXEActorEquipmentSlot(entry); !ok || got != uint64(tc.actor) {
			t.Fatalf("worn slot %d mapped to (%d,%t), want (%d,true)", tc.worn, got, ok, tc.actor)
		}
		row, ok := currentItemListEntryFromEquipment(entry)
		if !ok {
			t.Fatalf("worn slot %d was not projected", tc.worn)
		}
		if row.list3WornAvatar {
			t.Fatalf("worn slot %d was framed as list-3 avatar", tc.worn)
		}
	}
	ear := dnfrepo.EquipmentEntry{SlotIndex: 23, ItemID: 100023, Extra: map[string]string{"source": dnfrepo.PVPPrivateInitialEquipmentSource}}
	if got, ok := currentEXEActorEquipmentSlot(ear); !ok || got != 25 {
		t.Fatalf("earring mapped to (%d,%t), want (25,true)", got, ok)
	}
}
