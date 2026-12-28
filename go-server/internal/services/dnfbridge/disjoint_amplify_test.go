package dnfbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"

	dnfexpertjob "longheng.io/server/internal/modules/dnf/expertjob"
	r "longheng.io/server/internal/modules/dnf/repository"
)

func TestDisjointAmplifyInstancePrecedence(t *testing.T) {
	raw := make([]byte, 20)
	raw[10], raw[19] = 0x47, 131
	stack := r.ItemStack{RawEntry: raw, Extra: map[string]string{"prefix0e": "0000000000020000", "amplification_attr": "4", "ext_data0": "76", "chronicle_count": "1"}}
	if kind, level := currentEquipmentAmplifyState(stack); kind != 4 || level != 12 || currentExpertJobEquipmentState(stack) != 1 || currentExtractorEquipmentState(stack) != 2 {
		t.Fatalf("extra precedence: %d %d", kind, level)
	}
	delete(stack.Extra, "amplification_attr")
	delete(stack.Extra, "ext_data0")
	if kind, level := currentEquipmentAmplifyState(stack); kind != 131 || level != 7 || currentDisjointAmplifyState(kind) != dnfexpertjob.AmplifyUnidentified {
		t.Fatalf("raw precedence: %d %d", kind, level)
	}
	raw[19] = 0
	if kind, _ := currentEquipmentAmplifyState(stack); kind != 2 || currentDisjointAmplifyState(kind) != dnfexpertjob.AmplifyPurified {
		t.Fatal(kind)
	}
	if currentDisjointAmplifyState(5) != dnfexpertjob.AmplifyNone || currentDisjointFailureCode(errors.Join(errDungeonPickupInventoryFull, errCurrentDisjointAmplifyForbidden)) != 19 {
		t.Fatal("invalid amplification mapping")
	}
}

func TestSystemDisjointAmplificationAtomic(t *testing.T) {
	ctx := context.Background()
	cases := map[string]r.ItemStack{"plain": {}}
	for _, kind := range []int{128, 131, 1, 2, 3, 4} {
		for _, key := range []string{"amplify_type", "amplification_type", "amplify_attr", "amplification_attr", "byte_13", "value_13", "value_c"} {
			cases[fmt.Sprintf("%s-%d", key, kind)] = r.ItemStack{Extra: map[string]string{key: strconv.Itoa(kind)}}
		}
		raw := make([]byte, 20)
		raw[19] = byte(kind)
		cases[fmt.Sprintf("raw-%d", kind)] = r.ItemStack{RawEntry: raw}
		for _, key := range []string{"prefix_data_0e", "prefix0e", "raw_data_0e"} {
			cases[fmt.Sprintf("%s-%d", key, kind)] = r.ItemStack{Extra: map[string]string{key: fmt.Sprintf("0000000000%02x0000", kind)}}
		}
	}
	for name, stack := range cases {
		stack.ItemID, stack.Count = 5000, 1
		for _, batch := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/batch=%t", name, batch), func(t *testing.T) {
				repos, items := mustCurrentDisjointPlacementAssets(t, map[string]r.ItemStack{"0:60": {ItemID: 5000, Count: 1}, "0:61": stack})
				seedCurrentDisjointAccount(t, repos, nil)
				conn := &bufferConn{}
				svc := currentDisjointTestService(repos, items)
				before, _, _ := repos.Inventory.Load(ctx, "19")
				warehouse, _, _ := repos.AccountInventory.Load(ctx, "account-1")
				character, _, _ := repos.Character.Load(ctx, "19")
				body := currentDisjointItemTestBody(61, 0, -1, 0)
				if batch {
					body = currentDisjointBatchBody([]int16{60, 61}, -1, 0x13d)
				}
				if err := svc.handleCurrentDisjointItem(&gameSession{conn: conn, selectedCharacterID: 19}, body); err != nil {
					t.Fatal(err)
				}
				ack, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
				after, _, _ := repos.Inventory.Load(ctx, "19")
				if name == "plain" {
					if len(ack.Body) == 0 || ack.Body[0] != 1 || after.Slots["0:61"].ItemID != 0 {
						t.Fatalf("plain failed: %x", ack.Body)
					}
					return
				}
				got, _, _ := repos.AccountInventory.Load(ctx, "account-1")
				char, _, _ := repos.Character.Load(ctx, "19")
				if !bytes.Equal(ack.Body, []byte{0, 19}) || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(warehouse, got) || !reflect.DeepEqual(character, char) {
					t.Fatalf("rejection changed assets or code: %x", ack.Body)
				}
			})
		}
	}
}

func TestNativeNPCDisjointAmplificationRollsBackEverySlot(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []byte{128, 131, 1, 2, 3, 4} {
		s, p, repos, _, packets := nativeNPCBatchFixture(t, 3)
		bag, _, err := repos.Inventory.Load(ctx, "19")
		if err != nil {
			t.Fatal(err)
		}
		stack := bag.Slots["0:11"]
		stack.Extra = map[string]string{"amplify_type": strconv.Itoa(int(kind))}
		bag.Slots["0:11"] = stack
		if err = repos.Inventory.Save(ctx, bag); err != nil {
			t.Fatal(err)
		}
		before, _, _ := repos.Inventory.Load(ctx, "19")
		warehouse, _, _ := repos.AccountInventory.Load(ctx, "account-1")
		handled, err := s.handleNativeNPCDisjointBatch(p, packets)
		if err != nil || !handled {
			t.Fatal(handled, err)
		}
		if err = s.finishNativeResultDelivery(p, "分解红字回滚"); err != nil {
			t.Fatal(err)
		}
		wire := p.conn.(*channelSceneWriteConn).write.Bytes()
		for range packets {
			ack, rest := splitGameServerUpperPacketWithHeader(t, wire, s.gameUpperHeaderSize())
			if ack.Header.MsgID != 26 || !bytes.Equal(ack.Body, []byte{0, 19}) {
				t.Fatalf("kind=%d packet=%+v", kind, ack)
			}
			wire = rest
		}
		after, _, _ := repos.Inventory.Load(ctx, "19")
		got, _, _ := repos.AccountInventory.Load(ctx, "account-1")
		if len(wire) != 0 || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(warehouse, got) {
			t.Fatalf("kind=%d partial settlement", kind)
		}
	}
}
