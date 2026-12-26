package pvp

import "testing"

func TestAdvancePrivateConvertProgressTiersAndCap(t *testing.T) {
	stats := map[string]int64{PrivateCharacterKey: 1}
	if cur, max, advanced, reached := AdvancePrivateConvertProgress(stats, 3, 2); cur != 0 || max != 2 || advanced || reached {
		t.Fatalf("tier 3 advanced: cur=%d max=%d advanced=%v reached=%v", cur, max, advanced, reached)
	}
	cur, max, advanced, reached := AdvancePrivateConvertProgress(stats, 0, 2)
	if cur != 1 || max != 2 || !advanced || reached {
		t.Fatalf("first completion: cur=%d max=%d advanced=%v reached=%v", cur, max, advanced, reached)
	}
	cur, max, advanced, reached = AdvancePrivateConvertProgress(stats, 1, 2)
	if cur != 2 || max != 2 || !advanced || !reached {
		t.Fatalf("second completion: cur=%d max=%d advanced=%v reached=%v", cur, max, advanced, reached)
	}
	cur, max, advanced, reached = AdvancePrivateConvertProgress(stats, 2, 2)
	if cur != 2 || max != 2 || advanced || reached {
		t.Fatalf("cap replay: cur=%d max=%d advanced=%v reached=%v", cur, max, advanced, reached)
	}
	stats[PrivateConvertedKey] = 1
	if cur, _, advanced, _ := AdvancePrivateConvertProgress(stats, 0, 2); cur != 2 || advanced {
		t.Fatalf("converted character advanced: cur=%d advanced=%v", cur, advanced)
	}
}
