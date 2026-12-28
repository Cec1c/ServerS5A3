package dnfbridge

import (
	"context"
	"encoding/binary"
	"testing"

	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/wedding"
)

// 回归：结婚成长胶囊制作(1052)和赠送(1053)必须只发 C1/1052(或1053) + C0/1015，
// 绝不可补发 C0/1000 或 C1/1035（客户端打开 0x251 窗口时收到 C0/1000+C1/1035 必现空指针闪退）。
func TestWeddingCapsuleMakeAndSendDoNotEmitInfo1000OrProfile1035(t *testing.T) {
	ctx := context.Background()
	s, peers, owner, req := weddingCancellationProjectionFixture(t)
	if _, err := owner.Engage(ctx, req); err != nil {
		t.Fatal(err)
	}
	s.wedding.rules = &wedding.Rules{
		MinimumLevel:               30,
		EngagementCancellationGold: 500000,
		QuestIDs:                   []int64{20737, 20738},
		Furniture:                  map[int64]wedding.Furniture{},
	}
	capsuleRules := wedding.CapsuleRules{ItemID: 10002910, MaximumOwn: 10, MaximumTaken: 10, Gain: 10, MaximumGauge: 100}
	s.wedding.extensionRules = &wedding.ExtensionRules{Capsule: capsuleRules}

	// 将已订婚角色切到 Married 并加满角色 1 的胶囊进度条（progress=100）。
	for idx, id := range []string{"1", "2"} {
		c, found, err := owner.Repositories.Character.Load(ctx, id)
		if err != nil || !found {
			t.Fatalf("load %s: %v %v", id, found, err)
		}
		if c.Stats == nil {
			c.Stats = map[string]int64{}
		}
		partnerID := int64(2)
		if idx == 1 {
			partnerID = 1
		}
		c.Stats["wedding_v1_phase"] = int64(wedding.Married)
		c.Stats["wedding_v1_partner"] = partnerID
		c.Stats["wedding_v1_married_at"] = 1700000000
		c.Stats["wedding_v1_capsule_partner"] = partnerID
		c.Stats["wedding_v1_capsule_married_at"] = 1700000000
		if idx == 0 {
			c.Stats["wedding_v1_capsule_progress"] = 100
		}
		if err := r.SaveCharacterFields(ctx, owner.Repositories.Character, c, r.CharacterFieldStats, r.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		if err := owner.Repositories.Inventory.Save(ctx, r.InventoryRecord{CharacterID: id}); err != nil {
			t.Fatal(err)
		}
	}

	// 自检前置状态：确认双方已处于 Married 且角色 1 胶囊进度为 100。
	aRec, _, _ := owner.Repositories.Character.Load(ctx, "1")
	bRec, _, _ := owner.Repositories.Character.Load(ctx, "2")
	if _, _, err := wedding.ValidatePair(aRec, bRec); err != nil {
		t.Fatalf("ValidatePair failed: %v", err)
	}
	cs, err := wedding.ReadCapsule(aRec, capsuleRules)
	if err != nil || cs.Progress != 100 {
		t.Fatalf("ReadCapsule=%+v err=%v", cs, err)
	}

	for idx, op := range []uint16{1052, 1053} {
		peers[0].conn.(*bufferConn).write.Reset()
		peers[1].conn.(*bufferConn).write.Reset()
		seq := uint64(idx + 1)
		if err := s.handleCurrentWeddingExtension(peers[0], gameplayRequest{Opcode: op, Sequence: &seq}); err != nil {
			t.Fatalf("op=%d err=%v", op, err)
		}
		opsA, bodiesA := cargoReplies(t, peers[0])
		opsB, _ := cargoReplies(t, peers[1])
		seenAck, seenCapsule := false, false
		for i, got := range opsA {
			if got == 1000 || got == 1035 {
				t.Fatalf("op=%d actor received crash-inducing opcode %d (all=%v)", op, got, opsA)
			}
			if got == op {
				if len(bodiesA[i]) < 5 || binary.LittleEndian.Uint32(bodiesA[i][1:5]) != 0 {
					t.Fatalf("op=%d expected success ACK, got %x", op, bodiesA[i])
				}
				seenAck = true
			}
			if got == 1015 {
				seenCapsule = true
			}
		}
		if !seenAck || !seenCapsule {
			t.Fatalf("op=%d actor missing ack or 1015: ops=%v", op, opsA)
		}
		seenPartnerCapsule := false
		for _, got := range opsB {
			if got == 1000 || got == 1035 {
				t.Fatalf("op=%d partner received crash-inducing opcode %d (all=%v)", op, got, opsB)
			}
			if got == 1015 {
				seenPartnerCapsule = true
			}
		}
		if !seenPartnerCapsule {
			t.Fatalf("op=%d partner missing 1015: ops=%v", op, opsB)
		}
	}
}
