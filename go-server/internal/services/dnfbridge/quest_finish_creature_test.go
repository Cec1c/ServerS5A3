package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestCurrentFinishQuestCreatureRewardUsesPetContainer(t *testing.T) {
	const titleID = 100331543
	const creatureID = 63493
	source := finishBridgePVFSource{
		dnfquest.DefaultList: "2675 `pvp/poonwoona.qst`\n",
		"n_quest/pvp/poonwoona.qst": "[grade]\n`[side]`\n[type]\n`[meet npc]`\n[difficulty]\n`N`\n" +
			"[level]\n1 99\n[job]\n`[all]`\n[gold multiple]\n10\n" +
			"[reward type]\n`[item]`\n[reward int data]\n100331543 1 63493 1\n[/reward int data]\n",
	}
	catalog := finishEquipmentBatchQuestCatalog(t, source)
	items := &pvfDungeonDropCatalog{source: source, itemCache: map[uint32]dungeonDropItemDefinition{
		titleID: {ItemID: titleID, Kind: dungeonDropItemEquipment, PVFPath: "equipment/character/common/title/100331543.equ",
			EquipmentType: "[title name]", SlotStart: 9, SlotEnd: 64},
		creatureID: {ItemID: creatureID, Kind: dungeonDropItemEquipment, PVFPath: "equipment/creature/63493.equ",
			EquipmentType: "[creature]"},
	}}
	for _, full := range []bool{false, true} {
		name := "称号和宠物分别入栏，重放不重复"
		if full {
			name = "宠物栏满时称号和任务一并回滚"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repos := finishBridgeSeed(t)
			character, _, _ := repos.Character.Load(ctx, "19")
			accepted := time.Date(2026, 11, 24, 10, 26, 3, 0, time.UTC)
			quest := dnfrepo.QuestRecord{CharacterID: "19", States: map[int64]dnfrepo.QuestState{
				2675: {Status: "active", UpdatedAt: accepted},
			}}
			if err := repos.Quest.Save(ctx, quest); err != nil {
				t.Fatal(err)
			}
			inventory, _, _ := repos.Inventory.Load(ctx, "19")
			inventory.Slots = make(map[string]dnfrepo.ItemStack)
			occupied := dnfrepo.ItemStack{ItemID: 1000, Count: 1}
			inventory.Slots["7:0"] = occupied
			if full {
				for slot := int16(1); slot <= 139; slot++ {
					inventory.Slots[currentCeraShopInventorySlotKey(currentPetInventoryListType, slot)] = occupied
				}
			}
			if err := repos.Inventory.Save(ctx, inventory); err != nil {
				t.Fatal(err)
			}
			owner, err := dnfquest.NewOwner(repos)
			if err != nil {
				t.Fatal(err)
			}
			input := dnfquest.FinishCommitInput{AccountID: character.AccountID, CharacterID: "19", QuestID: 2675,
				RewardSelectIndex: ^uint16(0), Multiplier: 1, CommittedAt: accepted.Add(2 * time.Second),
				Progression: finishBridgeProgression(t), AllocateItem: currentQuestFinishItemAllocator(items)}
			result, err := owner.ApplyFinishSettlement(ctx, catalog, input)
			if full {
				after, _, _ := repos.Inventory.Load(ctx, "19")
				state, _, _ := repos.Quest.Load(ctx, "19")
				_, petFound, _ := repos.Pet.Load(ctx, "19")
				if !errors.Is(err, errDungeonPickupInventoryFull) || !reflect.DeepEqual(inventory, after) ||
					state.States[2675].Status != "active" || petFound {
					t.Fatalf("宠物栏满未整笔回滚：%v，任务状态=%s，存在宠物记录=%t", err, state.States[2675].Status, petFound)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 2 || result.Items[0].ItemID != titleID || result.Items[0].ListType != 0 ||
				result.Items[1].ItemID != creatureID || result.Items[1].ListType != currentPetInventoryListType ||
				result.Items[1].SlotKey != "7:1" {
				t.Fatalf("奖励分栏错误：%+v", result.Items)
			}
			stack := result.PostCommitInventory.Slots["7:1"]
			pets, found, err := repos.Pet.Load(ctx, "19")
			entry := pets.Entries[stack.Extra["creature_key"]]
			if err != nil || !found || len(pets.Entries) != 1 || stack.ItemID != creatureID || entry.ItemID != creatureID ||
				entry.SourceListType != currentPetInventoryListType || entry.SourceSlotIndex != 1 ||
				entry.Level != 1 || entry.Satiety != 100 || entry.CreatureKey == 0 {
				t.Fatalf("奖励宠物状态或存档错误：%+v %+v %v", stack, pets, err)
			}
			replay, err := owner.ApplyFinishSettlement(ctx, catalog, input)
			if after, _, _ := repos.Pet.Load(ctx, "19"); err != nil || !replay.Replayed ||
				!reflect.DeepEqual(result.Items, replay.Items) || !reflect.DeepEqual(pets, after) {
				t.Fatalf("宠物结算重放错误：%+v %v", replay.Items, err)
			}
			assertCurrentFinishCreatureRewardPackets(t, repos, result, titleID, creatureID, entry.CreatureKey)
		})
	}
}

func assertCurrentFinishCreatureRewardPackets(t *testing.T, repos dnfrepo.Group, result dnfquest.FinishCommitResult, titleID, creatureID, serial uint32) {
	t.Helper()
	ack, err := buildCurrentFinishQuestSuccessBody(result)
	if err != nil || len(ack) != 29 || ack[9] != 1 || binary.LittleEndian.Uint32(ack[12:16]) != titleID {
		t.Fatalf("任务 ACK 只应包含称号奖励行：%x %v", ack, err)
	}
	conn := &bufferConn{}
	queue := &itemGrantNoticeTimerQueue{now: time.Now()}
	service := &Service{options: options{gameUpperBodyCodec: gameUpperBodyCodecPlain}, gameplayTimers: queue,
		repositoryProvider: func() (dnfrepo.Group, bool) { return repos, true }}
	session := &gameSession{conn: conn, connID: "quest-creature-reward", selectedCharacterID: 19}
	if err := service.sendCurrentFinishQuestRewardItemUpdate(session, result); err != nil {
		t.Fatal(err)
	}
	packets := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(packets) != 1 || packets[0].Header.MsgID != uint16(dnfenum.CmdPacketWalkoutPartyMember) ||
		len(packets[0].Body) != 3+currentItemListEntryWireSize || packets[0].Body[0] != 0 ||
		binary.LittleEndian.Uint32(packets[0].Body[5:9]) != titleID || len(queue.scheduled) != 1 {
		t.Fatalf("即时更新只应包含普通栏称号：%v", finishBridgePacketIDs(packets))
	}
	conn.write.Reset()
	queue.fire(t)
	state, rest := splitGameServerUpperPacket(t, conn.write.Bytes())
	container, trailing := splitCurrentGameServerUpperPacketAuto(t, rest)
	if state.Header.MsgID != currentCreatureStateTableMsgID ||
		container.Header.MsgID != uint16(dnfenum.CmdPacketLeaveParty) ||
		len(container.Body) == 0 || container.Body[0] != currentPetInventoryListType || len(trailing) != 0 {
		t.Fatalf("延时更新应先发宠物状态再发整栏，实际消息号 %d、%d，剩余 %d 字节",
			state.Header.MsgID, container.Header.MsgID, len(trailing))
	}
	var identity [10]byte
	binary.LittleEndian.PutUint16(identity[0:2], 1)
	binary.LittleEndian.PutUint32(identity[2:6], creatureID)
	binary.LittleEndian.PutUint32(identity[6:10], serial)
	if !bytes.Contains(container.Body, identity[:]) {
		t.Fatal("整栏缺少任务宠物和它的真实序号")
	}
}

type finishCreatureQuestSource struct{ dnfpvf.Source }

func (s finishCreatureQuestSource) ReadText(path string) (string, error) {
	if path == dnfquest.DefaultList {
		return "2675 `pvp/pvp_poonwoona_01.qst`\n", nil
	}
	return s.Source.ReadText(path)
}

func TestRealPVFCurrentFinishQuest2675UsesPetContainer(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("设置 DNFBRIDGE_REAL_PVF_SMOKE 核对实际2675奖励")
	}
	archive, err := platformpvf.LoadArchive(platformpvf.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	catalog := finishEquipmentBatchQuestCatalog(t, finishCreatureQuestSource{archive})
	plan, err := catalog.PlanFinishReward(dnfquest.CharacterEligibility{Level: 90, Job: 0, GrowType: 37}, 2675, ^uint16(0), false)
	if err != nil || len(plan.Items) != 2 {
		t.Fatalf("实际2675奖励解析错误：%+v %v", plan, err)
	}
	items, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	inventory := dnfrepo.InventoryRecord{}
	for i, template := range []struct {
		itemID int64
		list   byte
	}{{100331543, 0}, {63493, currentPetInventoryListType}} {
		rule := plan.Items[i]
		if rule.ItemID != template.itemID || rule.Count != 1 {
			t.Fatalf("实际2675奖励规则不符：%+v", rule)
		}
		receipt, err := currentQuestFinishItemAllocator(items)(&inventory, dnfquest.FinishItemGrantRequest{
			QuestID: 2675, ItemID: rule.ItemID, Count: rule.Count,
		})
		if err != nil || len(receipt) != 1 || receipt[0].ListType != template.list {
			t.Fatalf("实际物品分栏错误：%+v %v", receipt, err)
		}
	}
}
