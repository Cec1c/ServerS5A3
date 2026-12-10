package dnfbridge

import (
	"encoding/binary"
	"errors"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/itemusage"
)

const (
	currentBoosterSelectionBodySize = 10
	currentBoosterRandomBodySize    = 2
	currentBoosterMultiBodyBaseSize = 6
	currentBoosterMultiEntrySize    = 9
	currentBoosterMaxRewardRows     = 128
	currentBoosterMaxRewardUnits    = 1_000_000
	currentBoosterPetArtifactStart  = int16(140)
	currentBoosterPetArtifactEnd    = int16(188)
)

var (
	errCurrentBoosterRequestMalformed = errors.New("dnf booster request is malformed")
	errCurrentBoosterOwnerUnavailable = errors.New("dnf booster selected character is unavailable")
	errCurrentBoosterSourceMissing    = errors.New("dnf booster source item is unavailable")
	errCurrentBoosterPVFInvalid       = errors.New("dnf booster runtime PVF data is invalid")
	errCurrentBoosterSelectionInvalid = errors.New("dnf booster selection is invalid")
	errCurrentBoosterExpired          = errors.New("dnf booster source item has expired")
)

// Current 1FDD230's jump table resolves 4 to dstr FILE/102 key 2057
// (inventory full), 17 to 60113 (missing item), and 23 to 797
// (cannot use item now). Reserve the full-bag message for actual placement
// failures; malformed/PVF/authorization failures must not claim space is full.
func (s *Service) currentBoosterFailureCode(err error) byte {
	if s == nil || s.options.currentClientVersion != "official-24.9" {
		return 4
	}
	if errors.Is(err, errDungeonPickupInventoryFull) {
		return 4
	}
	if errors.Is(err, errCurrentBoosterSourceMissing) {
		return 17
	}
	return 23
}

type currentBoosterRequestKind byte

const (
	currentBoosterRequestRandom currentBoosterRequestKind = iota
	currentBoosterRequestSelection
)

// currentBoosterSelectionRequest is one PVF-backed item/attribute pair written
// by the current NoPack op160 selection UI.
type currentBoosterSelectionRequest struct {
	ItemID uint32
	Option byte
}

// The op160 UI sends the selected IDs first, then a count and separate
// attribute records, followed by a UI byte. A plain selection has no
// attribute records; an avatar outfit may have one per selected piece.
type currentBoosterOpenRequest struct {
	AllowLotteryGold    bool
	PartialAttributes   bool
	AttributeItems      map[uint32]bool
	Kind                currentBoosterRequestKind
	SourceSlot          int16
	SelectionContext    uint16
	Selections          []currentBoosterSelectionRequest
	SelectedItemID      uint32
	SelectionOption     byte
	TrailingUIByte      byte
	RewardMultiplier    uint32
	ConsumePremiumDaily bool
	PremiumDailySlot    int64
}

type currentBoosterSelectionCandidate struct {
	ItemID       uint32
	Count        uint32
	CategoryKind int64
	Option       byte
	// DefaultSelected is category-local metadata; quantity/attributes still
	// come from the actual reward row, never from the default-select list.
	DefaultSelected       bool
	EquipmentUpgrade      byte
	EquipmentSeparate     byte
	EquipmentUpgradeTable currentBoosterUpgradeTable
}

type currentBoosterRewardPlacement byte

const (
	currentBoosterRewardMain currentBoosterRewardPlacement = iota
	currentBoosterRewardAvatar
	currentBoosterRewardPetBody
	currentBoosterRewardPetArtifact
	currentBoosterRewardPetConsumable
	// currentBoosterRewardGuildMedal = wire list 38（公会勋章 0..48 / 守护珠 49..97）。
	currentBoosterRewardGuildMedal
)

type currentBoosterReward struct {
	Definition        dungeonDropItemDefinition
	Count             uint32
	Option            byte
	Seal              bool
	Placement         currentBoosterRewardPlacement
	EquipmentUpgrade  byte
	EquipmentSeparate byte
}

type currentBoosterGrantedReward struct {
	ItemID uint32
	Count  uint32
}

type currentBoosterDefinition struct {
	ItemUsage         *itemusage.Definition
	GoldMinimumLevel  int64
	Source            dungeonDropItemDefinition
	StackableType     string
	SelectionRequired int
	Selection         []currentBoosterSelectionCandidate
	SelectionCategory map[uint16][]currentBoosterSelectionCandidate
	MaterialItemID    int64
	MaterialCount     int64
	LotteryGoldCost   int64
	Random            alignedcmd.MagicBoxResolution
	RandomCharacter   *currentBoosterRewardCharacter
}

// Job/level-dependent rewards must still belong to this character snapshot
// when the asset transaction commits, rather than only at the preflight read.
type currentBoosterRewardCharacter struct {
	Job   string
	Level int
}

type currentBoosterRewardSlotDelta struct {
	RewardItemID uint32
	ListType     byte
	SlotIndex    int16
	Delta        uint32
}

type currentBoosterCommitResult struct {
	WalletChanged       bool
	NormalPointCredits  uint32
	FateCurrencyChanged bool
	FateGranted         uint32
	ContractActivations []alignedcmd.PremiumContractActivation
	EpicPieceCredits    []alignedcmd.MailboxEpicPieceCredit
	RewardSlotDeltas    []currentBoosterRewardSlotDelta
	GoldAmount          uint32
	GoldAfter           uint32
	SourceItemID        uint32
	SourceSlot          int16
	SourceRemaining     uint32
	// The last box may be replaced by its reward in the same inventory slot.
	// Native op14 must remove the old object before creating the new template.
	SourceSlotReused bool
	Rewards          []currentBoosterGrantedReward
	ChangedLists     []byte
	// GrantSlots 是本次 op160 在发放事务里**真正写过的 (list, slot)**：源格、被扣的材料格
	// 与每个奖励落点（键来自 `grantCurrentBoosterRewardByOwner` 的返回集合，形状是
	// `"list:slot"`）。delta 档用它替代"逐个 ChangedList 整容器回放"，见
	// item_grant_notice.go。containers 档下这个字段不被读，线格式逐字节不变。
	GrantSlots []alignedcmd.ItemSlotRefresh
}

func parseCurrentBoosterOpenRequest(body []byte) (currentBoosterOpenRequest, error) {
	switch len(body) {
	case currentBoosterRandomBodySize:
		return currentBoosterOpenRequest{
			Kind:       currentBoosterRequestRandom,
			SourceSlot: int16(binary.LittleEndian.Uint16(body[0:2])),
		}, nil
	case currentBoosterSelectionBodySize:
		selectedItemID := binary.LittleEndian.Uint32(body[4:8])
		if selectedItemID == 0 {
			return currentBoosterOpenRequest{}, errCurrentBoosterRequestMalformed
		}
		return currentBoosterOpenRequest{
			Kind:             currentBoosterRequestSelection,
			SourceSlot:       int16(binary.LittleEndian.Uint16(body[0:2])),
			SelectionContext: binary.LittleEndian.Uint16(body[2:4]),
			Selections: []currentBoosterSelectionRequest{{
				ItemID: selectedItemID,
				Option: body[8],
			}},
			SelectedItemID:  selectedItemID,
			SelectionOption: body[8],
			TrailingUIByte:  body[9],
		}, nil
	default:
		return parseCurrentBoosterMultiSelectionRequest(body)
	}
}

func parseCurrentBoosterMultiSelectionRequest(body []byte) (currentBoosterOpenRequest, error) {
	// The two vectors in the native writer have independent lengths. Each
	// selected row contributes an ID. Only rows with an attribute contribute
	// a second ID/option record. The last byte belongs to the UI.
	if len(body) < 14 || len(body) > currentBoosterMultiBodyBaseSize+currentBoosterMaxRewardRows*currentBoosterMultiEntrySize {
		return currentBoosterOpenRequest{}, errCurrentBoosterRequestMalformed
	}
	var result currentBoosterOpenRequest
	for itemCount := 1; itemCount <= currentBoosterMaxRewardRows; itemCount++ {
		countAt := 4 + 4*itemCount
		bytesLeft := len(body) - countAt - 2
		if bytesLeft < 0 {
			break
		}
		if bytesLeft%5 != 0 {
			continue
		}
		attributeCount := bytesLeft / 5
		if attributeCount > itemCount || int(body[countAt]) != attributeCount || (attributeCount < itemCount && body[len(body)-1] != 0) {
			continue
		}
		choices, attributeItems, ok := currentBoosterWireChoices(body, itemCount, attributeCount)
		if !ok {
			continue
		}
		if result.Kind == currentBoosterRequestSelection {
			return currentBoosterOpenRequest{}, errCurrentBoosterRequestMalformed
		}
		result = currentBoosterOpenRequest{
			Kind:              currentBoosterRequestSelection,
			SourceSlot:        int16(binary.LittleEndian.Uint16(body)),
			SelectionContext:  binary.LittleEndian.Uint16(body[2:]),
			Selections:        choices,
			SelectedItemID:    choices[0].ItemID,
			SelectionOption:   choices[0].Option,
			TrailingUIByte:    body[len(body)-1],
			PartialAttributes: attributeCount < itemCount,
			AttributeItems:    attributeItems,
		}
	}
	if result.Kind != currentBoosterRequestSelection {
		return currentBoosterOpenRequest{}, errCurrentBoosterRequestMalformed
	}
	return result, nil
}

func currentBoosterWireChoices(body []byte, itemCount, attributeCount int) ([]currentBoosterSelectionRequest, map[uint32]bool, bool) {
	choices := make([]currentBoosterSelectionRequest, itemCount)
	positions := make(map[uint32]int, itemCount)
	for i := range choices {
		id := binary.LittleEndian.Uint32(body[4+4*i:])
		if _, seen := positions[id]; id == 0 || seen {
			return nil, nil, false
		}
		positions[id] = i
		choices[i].ItemID = id
	}
	var attributeItems map[uint32]bool
	if attributeCount > 0 && attributeCount < itemCount {
		attributeItems = make(map[uint32]bool, attributeCount)
	}
	for i := 0; i < attributeCount; i++ {
		offset := 5 + 4*itemCount + 5*i
		id := binary.LittleEndian.Uint32(body[offset:])
		position, ok := positions[id]
		if !ok || (attributeCount == itemCount && position != i) || attributeItems[id] {
			return nil, nil, false
		}
		if attributeItems != nil {
			attributeItems[id] = true
		}
		choices[position].Option = body[offset+4]
	}
	return choices, attributeItems, true
}

// buildCurrentBoosterSuccessBody matches current NoPack sub_1D2BFF0 after
// the shared success byte: u32 source item, u16 source slot, u32 remaining,
// u32 special-result mode (zero for ordinary boxes), u16 reward count, then
// rewardCount * {u32 item, u32 display count}.
func buildCurrentBoosterSuccessBody(result currentBoosterCommitResult) []byte {
	var writer packetWriter
	writer.writeUint32(result.SourceItemID)
	writer.writeUint16(uint16(result.SourceSlot))
	writer.writeUint32(result.SourceRemaining)
	writer.writeUint32(0)
	writer.writeUint16(uint16(len(result.Rewards)))
	for _, reward := range result.Rewards {
		writer.writeUint32(reward.ItemID)
		writer.writeUint32(reward.Count)
	}
	return writer.bytes()
}
