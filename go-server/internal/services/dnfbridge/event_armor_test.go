package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/inventory"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestStackableActionFailureAndNextCommand(t *testing.T) {
	s, p, g := guildMileageFixture(t)
	ctx := context.Background()
	before, _, err := g.Inventory.Load(ctx, "29")
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []uint32{183, 135} {
		body := testQuestClearCouponRequestBody(87, action)
		binary.LittleEndian.PutUint32(body[15:], 10)
		ok, err := s.handleAlignedGameCommand(p, 1, 515, body)
		if !ok || err != nil {
			t.Fatalf("action %d handled=%v err=%v", action, ok, err)
		}
		w := &p.conn.(*bufferConn).write
		frame, rest := splitCurrentGameServerUpperPacketAuto(t, w.Bytes())
		if len(rest) != 0 || frame.Header.Classification != 1 || frame.Header.MsgID != 515 || len(frame.Body) != 6 || frame.Body[0] != 0 || frame.Body[1] == 0 || !bytes.Equal(frame.Body[2:], []byte{87, 0, 0, byte(action)}) {
			t.Fatalf("action %d unexpected failure %x, extra bytes=%d", action, frame.Body, len(rest))
		}
		w.Reset()
	}
	after, _, err := g.Inventory.Load(ctx, "29")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("rejection changed inventory: %v", err)
	}
}

func TestPermanentArmorNativeRequest(t *testing.T) {
	body := testQuestClearCouponRequestBody(70, 135)
	binary.LittleEndian.PutUint32(body[15:], 10)
	kind, src, dst, err := parseCurrentEventItemRequest(515, body)
	if err != nil || kind != inventory.EventPermanentArmor || src != 70 || dst != 10 {
		t.Fatalf("kind=%v src=%d dst=%d err=%v", kind, src, dst, err)
	}
	for _, offset := range []int{1, 2, 3, 6, 8, 11, 14, 16, 18} {
		bad := bytes.Clone(body)
		bad[offset] = 255
		if _, _, _, err := parseCurrentEventItemRequest(515, bad); err == nil {
			t.Errorf("accepted invalid byte at %d", offset)
		}
	}
	for _, bad := range [][]byte{body[:18], append(bytes.Clone(body), 0)} {
		if _, _, _, err := parseCurrentEventItemRequest(515, bad); err == nil {
			t.Errorf("accepted length %d", len(bad))
		}
	}
}

func TestPermanentArmorRealPVF(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("real PVF required")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DNFBRIDGE_REAL_PVF_SMOKE", "")
	const ticket = 490009863
	def, err := catalog.ResolveItem(ticket)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseDungeonCardPVFDocument(archive, def.PVFPath)
	if err != nil {
		t.Fatal(err)
	}
	action, _ := doc.Section("action type")
	if len(action) != 101 || action[0].Value != "[equipment item period change]" {
		t.Fatalf("unexpected action length %d", len(action))
	}
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	resolve := func(source, target int64, until time.Time) (inventory.EventItemPolicy, error) {
		p, _, _, err := currentEventItemPolicy(catalog, inventory.EventPermanentArmor, repo.ItemStack{ItemID: source, Count: 1}, repo.ItemStack{ItemID: target, Count: 1, ExpireAt: until}, now, "[village]")
		return p, err
	}
	for i := 1; i < len(action); i += 2 {
		from, to := action[i].Int, action[i+1].Int
		p, err := resolve(ticket, from, now.Add(time.Hour))
		if err != nil || p.OutputItemID != to || p.OutputPVFPath == "" {
			t.Fatalf("%d -> %d: %+v err=%v", from, to, p, err)
		}
		if _, err := resolve(ticket, to, now.Add(time.Hour)); err == nil {
			t.Fatalf("accepted permanent %d", to)
		}
	}
	for _, pair := range [][2]int64{{ticket, 100190058}, {490009319, 400190057}, {ticket, 404000036}} {
		if _, err := resolve(pair[0], pair[1], now.Add(time.Hour)); err == nil {
			t.Errorf("accepted cross-use %v", pair)
		}
	}
	if _, err := resolve(ticket, 400190057, time.Time{}); err == nil {
		t.Error("accepted missing deadline")
	}

	ctx := context.Background()
	t.Run("locked_then_unlocked_with_spare_ticket", func(t *testing.T) {
		s, p, g := eventItemBridgeFixture(t, catalog, archive, ticket)
		bag, _, err := g.Inventory.Load(ctx, "29")
		if err != nil {
			t.Fatal(err)
		}
		source, target := bag.Slots["0:70"], bag.Slots["0:10"]
		source.Count = 2
		target.ItemID = 400190057
		target.Extra["equipment_lock_state"] = "locked"
		bag.Slots["0:70"], bag.Slots["0:10"] = source, target
		if err := g.Inventory.Save(ctx, bag); err != nil {
			t.Fatal(err)
		}
		body := testQuestClearCouponRequestBody(70, 135)
		binary.LittleEndian.PutUint32(body[15:], 10)
		for i, want := range []byte{0, 1, 0} {
			if i == 1 {
				delete(target.Extra, "equipment_lock_state")
				if err := g.Inventory.Save(ctx, bag); err != nil {
					t.Fatal(err)
				}
			}
			before, _, err := g.Inventory.Load(ctx, "29")
			if err != nil {
				t.Fatal(err)
			}
			w := &p.conn.(*bufferConn).write
			w.Reset()
			ok, err := s.handleAlignedGameCommand(p, 1, 515, body)
			if !ok || err != nil {
				t.Fatalf("attempt %d: handled=%v err=%v", i, ok, err)
			}
			f, rest := splitCurrentGameServerUpperPacketAuto(t, w.Bytes())
			if f.Header.MsgID != 515 || len(f.Body) == 0 || f.Body[0] != want {
				t.Fatalf("attempt %d: response %x", i, f.Body)
			}
			after, _, err := g.Inventory.Load(ctx, "29")
			if err != nil {
				t.Fatal(err)
			}
			if want == 0 && (len(rest) != 0 || !reflect.DeepEqual(before, after)) {
				t.Fatalf("attempt %d mutated assets or sent extra frames", i)
			}
			if want == 1 && (after.Slots["0:70"].Count != 1 || after.Slots["0:10"].ItemID != 400190058) {
				t.Fatal("expected one ticket consumed and one permanent armor")
			}
		}
	})
	for _, mode := range []string{"normal", "disconnected"} {
		t.Run(mode, func(t *testing.T) {
			s, p, g := eventItemBridgeFixture(t, catalog, archive, ticket)
			bag, _, err := g.Inventory.Load(ctx, "29")
			if err != nil {
				t.Fatal(err)
			}
			target := bag.Slots["0:10"]
			target.ItemID = 400190057
			bag.Slots["0:10"] = target
			if err := g.Inventory.Save(ctx, bag); err != nil {
				t.Fatal(err)
			}
			body := testQuestClearCouponRequestBody(70, 135)
			binary.LittleEndian.PutUint32(body[15:], 10)
			if mode == "disconnected" {
				p.conn = &eventItemSendFailure{}
			} else {
				// An unsupported action followed immediately by a valid exchange.
				ok, err := s.handleAlignedGameCommand(p, 1, 515, testQuestClearCouponRequestBody(70, 183))
				if !ok || err != nil {
					t.Fatalf("unsupported action: %v %v", ok, err)
				}
				w := &p.conn.(*bufferConn).write
				f, rest := splitCurrentGameServerUpperPacketAuto(t, w.Bytes())
				if len(rest) != 0 || !bytes.Equal(f.Body, []byte{0, 1, 70, 0, 0, 183}) {
					t.Fatalf("failure=%x", f.Body)
				}
				w.Reset()
			}
			ok, err := s.handleAlignedGameCommand(p, 1, 515, body)
			if !ok || (err != nil) != (mode == "disconnected") {
				t.Fatalf("handled=%v err=%v", ok, err)
			}
			after, _, err := g.Inventory.Load(ctx, "29")
			if err != nil {
				t.Fatal(err)
			}
			got := after.Slots["0:10"]
			if _, found := after.Slots["0:70"]; found || got.ItemID != 400190058 || !got.ExpireAt.IsZero() || got.Extra["upgrade_level"] != "12" || got.Extra["forge_level"] != "7" {
				t.Fatalf("bad conversion: %+v", after.Slots)
			}
			if mode == "normal" {
				ack, next := splitCurrentGameServerUpperPacketAuto(t, p.conn.(*bufferConn).write.Bytes())
				if ack.Header.MsgID != 515 || ack.Header.Classification != 1 || !bytes.Equal(ack.Body, []byte{1, 70, 0, 0, 135, 0, 0, 0}) {
					t.Fatalf("ack=%x", ack.Body)
				}
				clearFrame, next := splitCurrentGameServerUpperPacketAuto(t, next)
				var empty currentItemListEntry
				empty.patchCore(10, 0xffffffff, 0)
				if clearFrame.Header.MsgID != 14 || !bytes.Equal(clearFrame.Body, buildCurrentItemUpdateBody(0, []currentItemListEntry{empty})) {
					t.Fatal("expected removal of old armor")
				}
				update, next := splitCurrentGameServerUpperPacketAuto(t, next)
				size := len(empty.data)
				if len(next) != 0 || update.Header.MsgID != 14 || update.Header.Classification != 0 || len(update.Body) != 3+2*size || !bytes.Equal(update.Body[:3], []byte{0, 2, 0}) {
					t.Fatalf("update=%x", update.Body)
				}
				rows := map[uint16]uint32{}
				for off := 3; off < len(update.Body); off += size {
					row := update.Body[off:]
					slot := binary.LittleEndian.Uint16(row)
					rows[slot] = binary.LittleEndian.Uint32(row[2:])
					if slot == 10 && binary.LittleEndian.Uint32(row[currentItemListExpireTimeOffset:]) != 0 {
						t.Fatal("permanent row still expires")
					}
				}
				if rows[10] != 400190058 || rows[70] != 0xffffffff {
					t.Fatalf("rows=%v", rows)
				}
			}
			p.conn = &bufferConn{}
			if ok, err := s.handleAlignedGameCommand(p, 1, 515, body); !ok || err != nil {
				t.Fatalf("replay: %v %v", ok, err)
			}
			f, rest := splitCurrentGameServerUpperPacketAuto(t, p.conn.(*bufferConn).write.Bytes())
			if len(rest) != 0 || f.Header.MsgID != 515 || len(f.Body) != 6 || f.Body[0] != 0 || !bytes.Equal(f.Body[2:], []byte{70, 0, 0, 135}) {
				t.Fatalf("replay response %x", f.Body)
			}
			replayed, _, err := g.Inventory.Load(ctx, "29")
			if err != nil || !reflect.DeepEqual(after, replayed) {
				t.Fatalf("replay changed assets: %v", err)
			}
		})
	}
}

func TestPermanentArmorPairValidation(t *testing.T) {
	for _, tc := range []struct {
		name, pairs, limits string
		want                int64
	}{
		{"valid", "10 11 20 21", "20 1 10 1", 11},
		{"missing_limit", "10 11", "", 0},
		{"wrong_limit", "10 11", "10 2", 0},
		{"duplicate_limit", "10 11 20 21", "10 1 10 1", 0},
		{"duplicate_input", "10 11 10 21", "10 1 20 1", 0},
		{"duplicate_output", "10 11 20 11", "10 1 20 1", 0},
		{"chain", "10 11 11 21", "10 1 11 1", 0},
		{"bad_output", "10 4294967296", "10 1", 0},
		{"truncated", "10 11 20", "10 1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := dnfpvf.Parse("armor.stk", "[action type]\n`[equipment item period change]` "+tc.pairs+"\n[/action type]\n[stackable action limit indexes]\n"+tc.limits+"\n[/stackable action limit indexes]\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := permanentArmorOutput(doc, 10); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}
