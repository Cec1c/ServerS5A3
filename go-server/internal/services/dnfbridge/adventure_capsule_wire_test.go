package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

// Check the bytes at the DPROTO provider boundary; the provider fixture is not
// the production cipher. The native replay consumes these decrypted inner bytes.
func TestAdventureCapsuleAcknowledgementServer16DprotoBoundary(t *testing.T) {
	for _, success := range []bool{true, false} {
		name := "failure"
		if success {
			name = "success"
		}
		t.Run(name, func(t *testing.T) {
			native := &testDprotoSession{}
			connection := &bufferConn{}
			p := &gameSession{conn: connection, dproto: native}
			s := &Service{options: options{gameDprotoMode: gameDprotoModeNative, gameUpperHeader: gameUpperHeaderServer16}}
			var err error
			body := []byte{0, 1}
			if success {
				body = []byte{1}
				err = s.sendGameUpperSuccess(p, 1496, nil)
			} else {
				err = s.sendGameUpperFailure(p, 1496, 1)
			}
			if err != nil || len(native.encodeInputs) != 1 {
				t.Fatalf("provider inputs=%d error=%v", len(native.encodeInputs), err)
			}
			inner := native.encodeInputs[0]
			if len(inner) != 16+len(body) || inner[0] != 1 || binary.LittleEndian.Uint16(inner[1:3]) != 1496 ||
				int(binary.LittleEndian.Uint32(inner[3:7])) != len(inner) || !bytes.Equal(inner[11:16], make([]byte, 5)) ||
				!bytes.Equal(inner[16:], body) {
				t.Fatalf("unexpected C1/1496 inner packet: %x", inner)
			}
			checksum, err := dnfproto.ChecksumRange(inner, 11, len(inner)-11)
			if err != nil || binary.LittleEndian.Uint32(inner[7:11]) != checksum {
				t.Fatalf("checksum mismatch: %x %v", inner, err)
			}
			outer, err := dnfproto.ParseChannelPacket(connection.write.Bytes())
			if err != nil || outer.Header.MsgID != dnfproto.DprotoServerEnvelopeOpcode || !bytes.Equal(outer.Body, inner) {
				t.Fatalf("DPROTO fixture did not receive/publish the same inner: %v", err)
			}
			t.Logf("server16 decrypted %s C1/1496: %x", name, inner)
			if directory := os.Getenv("DNF_CAPSULE_WIRE_EVIDENCE"); directory != "" {
				if err := os.WriteFile(filepath.Join(directory, "capsule-"+name+".bin"), inner, 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
