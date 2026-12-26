package dnfbridge

import (
	"encoding/binary"
	"testing"
)

func TestCurrentPVPPrivateConvertProgressWireOrderAndLength(t *testing.T) {
	body := buildCurrentPVPPrivateConvertProgress(7, 20, true)
	if len(body) != 5 || binary.LittleEndian.Uint16(body[:2]) != 20 || binary.LittleEndian.Uint16(body[2:4]) != 7 || body[4] != 1 {
		t.Fatalf("unexpected op1233 body: %x", body)
	}
	if got := buildCurrentPVPPrivateConvertProgress(99, 0, false); len(got) != 5 || binary.LittleEndian.Uint16(got[:2]) != 20 || binary.LittleEndian.Uint16(got[2:4]) != 20 || got[4] != 0 {
		t.Fatalf("unexpected capped op1233 body: %x", got)
	}
}
