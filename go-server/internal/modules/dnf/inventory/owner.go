// 本文件负责背包 owner 的真实库存变更边界。
// handler 只提交命令；这里只写 repository，不生成旧客户端成功 ACK。
package inventory

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	dnfitemlock "longheng.io/server/internal/modules/dnf/itemlock"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/creaturestate"
	dnfequip "longheng.io/server/internal/modules/dnf/equip"
	dnfplacement "longheng.io/server/internal/modules/dnf/itemplacement"
	"longheng.io/server/internal/modules/dnf/premium"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrevivecoin "longheng.io/server/internal/modules/dnf/revivecoin"
)

var (
	ErrOwnerUnavailable              = errors.New("inventory owner unavailable")
	ErrCharacterRequired             = errors.New("selected character id required")
	ErrInventoryNotFound             = errors.New("inventory record not found")
	ErrUnsupportedList               = errors.New("inventory list type is not supported")
	ErrSlotNotFound                  = errors.New("inventory slot not found")
	ErrItemMismatch                  = errors.New("inventory item mismatch")
	ErrSellPriceMissing              = errors.New("sell price evidence is missing")
	ErrSellPriceInvalid              = errors.New("sell price is invalid")
	ErrWalletTxnRequired             = errors.New("wallet transaction is required")
	ErrItemLocked                    = errors.New("inventory item is equipment locked")
	ErrMoveRequiresEquipmentOwner    = errors.New("move requires equipment owner")
	ErrMoveAccountCargoUnsupported   = errors.New("account cargo move is unsupported")
	ErrAccountCargoNotCreated        = errors.New("account cargo is not created")
	ErrAccountCargoSlotOutOfRange    = errors.New("account cargo slot is outside current capacity")
	ErrSortRequiresEquipmentOwner    = errors.New("sort requires equipment owner")
	ErrSortAccountCargoUnsupported   = errors.New("account cargo sort is unsupported")
	ErrRepairRequiresEquipmentOwner  = errors.New("repair requires equipment owner")
	ErrRepairAllRequiresOwners       = errors.New("repair all requires equipment and wallet owners")
	ErrRepairDurabilityMissing       = errors.New("repair durability evidence is missing")
	ErrRepairDurabilityInvalid       = errors.New("repair durability evidence is invalid")
	ErrRepairCostMissing             = errors.New("repair cost evidence is missing")
	ErrRepairCostInvalid             = errors.New("repair cost evidence is invalid")
	ErrDeleteRequiresEquipmentOwner  = errors.New("equipment delete requires a typed equipment owner and proven ACK")
	ErrPetInventoryOwnerRequired     = errors.New("pet inventory mutation requires a typed pet owner")
	ErrPetEquippedCannotDelete       = errors.New("equipped pet cannot be deleted")
	ErrUseStackableContractRequired  = errors.New("use stackable requires PVF-proven [waste] provenance and stable item identity")
	ErrInventoryTransactionRequired  = errors.New("inventory mutation requires a character item transaction")
	ErrCharacterAssetTxnRequired     = errors.New("inventory mutation requires a character asset transaction")
	ErrAccountSharedOwnerUnavailable = errors.New("account-shared inventory owner unavailable")
	ErrReservedSlotRelocationFull    = errors.New("reserved main inventory slot cannot be relocated into the proven item range")
	ErrAccountRequired               = errors.New("authenticated account id required")
	ErrAccountNotFound               = errors.New("authenticated account record not found")
	ErrEnchantResolverRequired       = errors.New("enchant by bead requires a runtime-PVF resolver")
	ErrUpgradeTicketResolverRequired = errors.New("upgrade ticket requires a runtime-PVF resolver")
	ErrPremiumContractResolveFailed  = errors.New("premium contract runtime-PVF resolution failed")
	ErrRandomRewardResolveFailed     = errors.New("random reward item runtime-PVF resolution failed")
	ErrRandomRewardContractRequired  = errors.New("random reward item requires a complete runtime-PVF outcome table")
	ErrRandomRewardInventoryFull     = errors.New("random reward item result has no compatible inventory slot")
	ErrRepairNotRepairable           = errors.New("inventory item is not repairable by PVF durability evidence")
	ErrRepairGoldInsufficient        = errors.New("repair gold is insufficient")
)

const (
	upgradeErrorInvalidTarget              byte = 4
	upgradeErrorInsufficientGold           byte = 10
	upgradeErrorUnsupportedOptionalTicket  byte = 21
	upgradeErrorInvalidMaterial            byte = 22
	upgradeErrorWrongMode                  byte = 23
	upgradeErrorDurability                 byte = 7
	upgradeErrorMaxLevel                   byte = 95
	upgradeErrorAmplifyNotIdentified       byte = 174
	upgradeErrorLocked                     byte = 213
	upgradeResultCodeSuccess               byte = 0
	upgradeResultCodeFailNoChange          byte = 1
	upgradeResultCodeDowngrade             byte = 2
	upgradeResultCodeDestroy               byte = 3
	upgradeMaximumCurrentLevelBeforeReject byte = 30
	currentUpgradeSuccessBase                   = 100000
)

// Enchant-by-bead client-visible error codes, matching the current EXE S2C
// 0x0110 handler (sub_1D0B960): 0x11 -> text 22223, 0x13 -> text 46371,
// 0x17 -> text 27162; any other value falls back to the generic text 44171.
const (
	enchantErrorInvalidBead   byte = 0x11
	enchantErrorInvalidTarget byte = 0x13
	enchantErrorUnsupported   byte = 0x17
)

// op272 部位限制的拒绝原因（写进 EnchantResult.PartRejection，由 handler 记进
// reason=... 日志；客户端侧仍然只收到上面那三种已验证的 0x0110 错误码）。
const (
	// enchantPartRejectionMismatch：目标部位不在该宝珠允许的部位表里。
	// 现场口径："同颗宝珠无法同时打宠物和装备，宝珠是有部位限制的"。
	enchantPartRejectionMismatch = "bead_part_mismatch"
	// enchantPartRejectionUnresolved：宝珠或目标的部位证据缺省（部位表为空 /
	// 目标没有 [equipment type] / 解析器没给出目标部位）——一律拒绝，不去猜。
	enchantPartRejectionUnresolved = "bead_part_unresolved"
	// enchantPartRejectionPetLane：请求把目标放在宠物坐标（list 7 / 穿戴槽 26），
	// 但目标装备的 [equipment type] 不是 `[creature]`（宠物栏里放的不是宠物）。
	enchantPartRejectionPetLane = "bead_pet_lane_target_not_creature"
)

// Owner 是背包资产的 durable owner 边界。
// 当前只改 repository 状态；旧客户端 ACK/刷新顺序必须在 EXE 证据闭合后再开放。
type Owner struct {
	settings      dnfrepo.SettingsRepository
	cardSettings  dnfrepo.SettingsRepository
	repo          dnfrepo.InventoryRepository
	accountRepo   dnfrepo.AccountInventoryRepository
	accounts      dnfrepo.AccountRepository
	characters    dnfrepo.CharacterRepository
	items         dnfrepo.CharacterItemUnitOfWork
	accountItems  dnfrepo.AccountCharacterItemUnitOfWork
	assets        dnfrepo.CharacterAssetUnitOfWork
	accountAssets dnfrepo.AccountCharacterAssetUnitOfWork
	rentalAssets  dnfrepo.RentalAssetUnitOfWork
	pets          dnfrepo.PetRepository
	petItems      dnfrepo.CharacterPetUnitOfWork
	guild         dnfrepo.GuildUnitOfWork
	// equipment 只在宠物事务里被赋值：宝珠要打在**穿戴中**的宠物上时
	// （目标坐标 list 3 槽 26）需要读/写装备行的附魔字段。
	equipment         dnfrepo.EquipmentRepository
	inItemTransaction bool
	inAccountItemTx   bool
	inPetTransaction  bool
}

// DeleteResult 描述一次删除物品写库结果，不代表已经允许回包。
type DeleteResult struct {
	CharacterID string
	Removed     []DeletedItem
	Changed     bool
}

// SellResult 描述一次出售物品写库结果；金币为 0 时只涉及背包 repo。
type SellResult struct {
	CharacterID string
	Sold        DeletedItem
	GoldDelta   int64
	UpdatedGold int64
	Changed     bool
}

// MoveResult 描述一次物品格子移动的写库结果；它不代表已经可以向旧客户端回成功 ACK。
type MoveResult struct {
	AccountCargoMove     *alignedcmd.AccountCargoMoveProjection
	CharacterID          string
	SourceListType       byte
	SourceSlotIndex      int16
	DestinationListType  byte
	DestinationSlotIndex int16
	MoveCount            int64
	Mode                 string
	RefreshListTypes     []byte
	Refresh              map[byte]map[string]dnfrepo.ItemStack
	Changed              bool
	ItemSlotRefreshes    []alignedcmd.ItemSlotRefresh
}

// SortResult 描述一次整理物品栏的写库结果；Refresh 是上层构造 0x000D 全量刷新所需的列表快照。
type SortResult struct {
	CharacterID string
	ListType    byte
	Category    byte
	StartSlot   int16
	EndSlot     int16
	MovedCount  int
	Mode        string
	Refresh     map[string]dnfrepo.ItemStack
	Changed     bool
	// ContainerStateLoaded records the state already read by the inventory
	// transaction so the refresh body does not issue the same settings read again.
	ContainerStateLoaded bool
	ContainerState       *dnfrepo.CharacterContainerState
}

// RepairResult 描述一次耐久修理的写库结果；当前只允许零金币单件修理回成功 ACK。
// 正价扣费、全修和装备刷新仍需 wallet/equipment owner 闭合后再开放。
type RepairResult struct {
	CharacterID   string
	ListType      byte
	SlotIndex     int16
	OldDurability int64
	NewDurability int64
	Cost          int64
	UpdatedGold   int64
	Changed       bool
	// FreeRepair marks the 魔王契约 auto-repair path (premium type 586).
	FreeRepair bool
}

// UpgradeResult describes one equipment reinforcement/amplification attempt.
// Success=false is still a handled client-visible result and maps to an op50
// failure ACK; Changed only means repository state changed.
type UpgradeResult struct {
	CharacterID                      string
	Mode                             string
	Success                          bool
	ErrorCode                        byte
	TargetSlotIndex                  int16
	TargetItemTemplateID             int32
	MaterialSlotIndex                int16
	OptionalTicketSlotIndex          int16
	OldLevel                         byte
	NewLevel                         byte
	ResultCode                       byte
	UpgradeSucceeded                 bool
	MaterialRemainingStackCount      int64
	GoldCost                         int64
	UpdatedGold                      int64
	MainRefresh                      map[string]dnfrepo.ItemStack
	TargetUpdatedStack               dnfrepo.ItemStack
	MaterialUpdated                  bool
	MaterialUpdatedStack             dnfrepo.ItemStack
	ConversionMaterialUpdated        bool
	ConversionMaterialSlot           int16
	ConversionMaterialRemainingCount int64
	Changed                          bool
	TargetNoticeStack                dnfrepo.ItemStack
	// DestroyBonusSlot 是 op50 摧毁档 ACK 里报给客户端的那个槽：有并入时是第一个并入的
	// 既有行，没有可并的行时就是新开的那一格（修复前语义 = 恒为新开格）。
	DestroyBonusSlot   int16
	DestroyBonusItemID int32
	DestroyBonusCount  int32
	// DestroyBonusSlots 是本次真正改动的主背包槽（并入的每一行 + 溢出新开格），
	// 供 ACK 之后的 op14 逐槽增量；为空时调用方回落到 DestroyBonusSlot 单槽。
	DestroyBonusSlots []int16
	// DestroyBonusMerged 表示至少并进了一个既有同身份行。
	DestroyBonusMerged bool
	// DestroyBonusCreated 表示新开了一格。
	DestroyBonusCreated bool
	// DestroyBonusPlacedCount 是真正落位的数量（既有行按 PVF [stack limit] 封顶后的合计）。
	DestroyBonusPlacedCount int64
	// 装备保护券（装备强化/增幅保护券）这一档的事实，供 dnfbridge 记一条可 grep 的事件。
	// ProtectTicketScanned 为真 = 这次真的走过"失败 + 惩罚=摧毁 ⇒ 先找保护券"这一步
	// （默认档且解析器可用）。Scanned=true 而 Consumed=false 就是"背包里没有本模式的券"，
	// 复测时这两条事件足以区分"没实现"和"没有券"。判定与开关见 upgrade_protect_ticket.go。
	ProtectTicketScanned     bool
	ProtectTicketConsumed    bool
	ProtectTicketSlot        int16
	ProtectTicketItemID      int64
	ProtectTicketRemaining   int64
	ProtectTicketPVFPath     string
	ProtectTicketRetainLevel int
	ProtectTicketCandidates  int
	ProtectTicketScanError   string
	// 便携强化/增幅消耗品这次用没用上、以及最终成功率（十万分比）。只用于日志取证：
	// UpgradeSuccessWeight 是**加成之后**真正参与掷点的权重（封顶 100000），
	// UpgradeSuccessBonus 是消耗品 `[action type]` 第 3 参数（0 = 无）。
	PortableConsumable   *alignedcmd.UpgradePortableConsumable
	UpgradeSuccessWeight int
	UpgradeSuccessBonus  int
	// 成功率 buff 药水这一次实际生效的加成与到期时间（0 = 没生效）。
	UpgradeRateBuffBonus int
	UpgradeRateBuffUntil int64
}

// EnchantResult describes one enchant-by-bead attempt. Success=false is still
// a handled client-visible result and maps to a 0x0110 failure ACK carrying
// ErrorCode; Changed only means repository state changed.
type EnchantResult struct {
	CharacterID         string
	Success             bool
	ErrorCode           byte
	TargetListType      byte
	TargetSlotIndex     int16
	TargetItemID        int64
	BeadSlotIndex       int16
	BeadItemID          int64
	CardItemID          int64
	EnchantUpgradeCount byte
	BeadRemainingCount  int64
	TargetUpdatedStack  dnfrepo.ItemStack
	BeadUpdatedStack    dnfrepo.ItemStack
	// WornPetTarget/WornPetUpdatedStack：宝珠打在**穿戴中**的宠物上
	// （目标坐标 list 3 槽 26）。此时没有 list 7 行可刷新，穿戴行本身要重发。
	WornPetTarget       bool
	WornPetUpdatedStack dnfrepo.ItemStack
	WornEquipmentTarget bool
	MainRefresh         map[string]dnfrepo.ItemStack
	Changed             bool
	// 部位限制的取证字段：PartRejection 非空表示这次拒绝来自部位判定
	// （enchantPartRejectionMismatch / enchantPartRejectionUnresolved），
	// BeadParts 是该宝珠卡片的部位表，TargetPart 是目标装备的 [equipment type]。
	// 只用于日志取证，不上行到客户端。
	PartRejection string
	BeadParts     []string
	TargetPart    string
}

// DeletedItem 是已扣减物品的审计摘要。
// UseStackableResult 描述一次消耗品使用写库结果；premium 通知仍由上层 S2C writer 闭合。
// UseStackableResult describes a typed stackable-use result once that owner is implemented.

// UseStackableResult describes a typed stackable-use result once that owner is implemented.
type UseStackableResult struct {
	ExperienceBuffChanged bool
	ItemUsageChanged      bool
	CharacterID           string
	AccountID             string
	ListType              byte
	SlotIndex             int16
	InstanceValue         int32
	ItemID                int64
	RemainingCount        int64
	PreviousCount         int64
	Changed               bool
	// UnlimitedUse 为真表示这次命中的是 `[unlimited waste]` 族：PVF 明确"使用后不会
	// 被消耗"，所以只回成功 ACK、**不扣源道具数量**（见 use_limited_waste.go）。
	// 零值 false = 既有行为（扣 1 件）。
	UnlimitedUse bool
	// TrainingRoomPreserved 为真表示本次使用发生在已提交的风振修炼道场内，
	// 经运行时 PVF 确证无持久/经济副作用的战斗消耗品保留原数量不扣库。
	TrainingRoomPreserved   bool
	PVFPath                 string
	StackableType           string
	PremiumActivated        bool
	PremiumType             int64
	PremiumRemainingSeconds int64
	ReviveCoinWalletUpdated bool
	ReviveCoinWalletTotal   int64
	RandomRewardItemID      int64
	RandomRewardSlots       []int16
	HasRandomRewardEffect   bool
	RandomRewardEffectIndex byte
	// RandomRewardListType 是 RandomRewardSlots 所在容器：0 = 主背包，
	// 7 = 宠物背包消耗品段（[feed]/[creature] 消耗品的 PVF 归属容器）。
	// 零值即主背包，保持既有 op44 行为不变。
	RandomRewardListType byte
	// 成功率 buff 药水这一次记账的事实（见 upgrade_rate_buff.go）。
	// UpgradeRateBuffMode 为空 = 这次不是 buff 药水（或记账被开关关掉）。
	UpgradeRateBuffMode   string
	UpgradeRateBuffBonus  int
	UpgradeRateBuffUntil  int64
	UpgradeRateBuffItemID int64
}

// DeletedItem records one applied inventory removal.
type DeletedItem struct {
	ListType       byte
	SlotIndex      int16
	ItemID         int64
	RequestedCount int64
	AppliedCount   int64
	RemainingCount int64
}

// NewOwner 创建背包 owner；缺少背包仓储时拒绝处理，避免 handler 直接写状态。
func NewOwner(repos dnfrepo.Group) (*Owner, error) {
	if repos.Inventory == nil {
		return nil, ErrOwnerUnavailable
	}
	return &Owner{
		settings:      repos.Settings,
		cardSettings:  repos.Settings,
		repo:          repos.Inventory,
		accountRepo:   repos.AccountInventory,
		accounts:      repos.Account,
		characters:    repos.Character,
		items:         repos.CharacterItems,
		accountItems:  repos.AccountItems,
		assets:        repos.CharacterAssets,
		accountAssets: repos.AccountAssets,
		rentalAssets:  repos.RentalAssets,
		pets:          repos.Pet,
		petItems:      repos.CharacterPets,
		guild:         repos.Guild,
	}, nil
}

func (o *Owner) withinInventoryTransaction(ctx context.Context, characterID string, apply func(*Owner) error) error {
	if o.items == nil {
		return ErrInventoryTransactionRequired
	}
	return o.items.WithinCharacterItems(ctx, characterID, func(inventory dnfrepo.InventoryRepository, equipment dnfrepo.EquipmentRepository) error {
		txOwner := *o
		txOwner.repo = inventory
		// 锻造（op438）的目标可能是**穿戴中**的武器（list 3）：它住在装备聚合里，
		// 与主背包同属角色物品事务。这里把事务内的装备仓储一并交给 owner，
		// 让"材料消耗 + 锻造等级写入"落在同一个事务里。既有调用方不使用这个字段。
		txOwner.equipment = equipment
		txOwner.inItemTransaction = true
		return apply(&txOwner)
	})
}

func (o *Owner) withinCharacterAssetTransaction(ctx context.Context, characterID string, apply func(*Owner) error) error {
	if o.assets == nil {
		return ErrCharacterAssetTxnRequired
	}
	return o.assets.WithinCharacterAssets(ctx, characterID, func(characters dnfrepo.CharacterRepository, inventory dnfrepo.InventoryRepository, equipment dnfrepo.EquipmentRepository) error {
		txOwner := *o
		txOwner.characters = characters
		txOwner.repo = inventory
		txOwner.equipment = equipment
		txOwner.inItemTransaction = true
		return apply(&txOwner)
	})
}

func (o *Owner) withinAccountCharacterAssetTransaction(ctx context.Context, accountID string, characterID string, apply func(*Owner) error) error {
	if o.accountAssets == nil {
		return dnfrepo.ErrAccountCharacterAssetTransactionUnavailable
	}
	return o.accountAssets.WithinAccountCharacterAssets(ctx, accountID, characterID, func(accountInventory dnfrepo.AccountInventoryRepository, characters dnfrepo.CharacterRepository, inventory dnfrepo.InventoryRepository, equipment dnfrepo.EquipmentRepository) error {
		txOwner := *o
		txOwner.accountRepo = accountInventory
		txOwner.characters = characters
		txOwner.repo = inventory
		txOwner.equipment = equipment
		txOwner.inItemTransaction = true
		return apply(&txOwner)
	})
}

// Delete 按 EXE/C# 已确认的删除语义扣减物品。
// 这里只保存背包字段；成功 ACK 与背包刷新顺序由上层在证据闭合后处理。
func (o *Owner) Delete(ctx context.Context, cmd Command) (DeleteResult, error) {
	if o == nil || o.repo == nil {
		return DeleteResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return DeleteResult{}, ErrCharacterRequired
	}
	if err := checkDeleteListType(cmd.SourceListType); err != nil {
		return DeleteResult{}, err
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	mutations := deleteMutations(cmd)
	if len(mutations) == 0 {
		return DeleteResult{}, ErrSlotNotFound
	}
	if cmd.SourceListType == listTypePet {
		return o.deletePetInventory(ctx, characterID, mutations)
	}
	usesAccountShared := false
	for _, mutation := range mutations {
		if dnfrepo.IsAccountSharedInventorySlot(mutation.listType, mutation.slotIndex) {
			usesAccountShared = true
			break
		}
	}
	if usesAccountShared {
		accountID := strings.TrimSpace(cmd.AccountID)
		if accountID == "" {
			return DeleteResult{}, ErrAccountRequired
		}
		if o.accountRepo == nil || o.accountItems == nil {
			return DeleteResult{}, ErrAccountSharedOwnerUnavailable
		}
		if !o.inAccountItemTx {
			var result DeleteResult
			err := o.accountItems.WithinAccountCharacterItems(ctx, accountID, characterID, func(accounts dnfrepo.AccountInventoryRepository, characters dnfrepo.InventoryRepository) error {
				txOwner := *o
				txOwner.accountRepo = accounts
				txOwner.repo = characters
				txOwner.inAccountItemTx = true
				var err error
				result, err = txOwner.Delete(ctx, cmd)
				return err
			})
			return result, err
		}
	} else if !o.inItemTransaction {
		var result DeleteResult
		err := o.withinInventoryTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.Delete(ctx, cmd)
			return err
		})
		return result, err
	}
	record, ok, err := o.repo.Load(ctx, characterID)
	if err != nil {
		return DeleteResult{}, err
	}
	if !ok {
		return DeleteResult{}, ErrInventoryNotFound
	}

	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}
	if record.Warehouse == nil {
		record.Warehouse = make(map[string]dnfrepo.ItemStack)
	}

	var account dnfrepo.AccountInventoryRecord
	if usesAccountShared {
		accountID := strings.TrimSpace(cmd.AccountID)
		account, _, err = o.accountRepo.Load(ctx, accountID)
		if err != nil {
			return DeleteResult{}, err
		}
		account = dnfrepo.CloneAccountInventory(account)
		account.AccountID = accountID
		if account.Slots == nil {
			account.Slots = make(map[string]dnfrepo.ItemStack)
		}
	}

	changedSlots := false
	changedWarehouse := false
	changedAccount := false
	result := DeleteResult{CharacterID: characterID, Removed: make([]DeletedItem, 0, len(mutations))}
	for _, mutation := range mutations {
		accountOwned := dnfrepo.IsAccountSharedInventorySlot(mutation.listType, mutation.slotIndex)
		var items map[string]dnfrepo.ItemStack
		var field dnfrepo.InventoryField
		if accountOwned {
			items = account.Slots
		} else {
			items, field = itemMapForList(&record, mutation.listType)
		}
		key := slotKey(mutation.listType, mutation.slotIndex)
		stack, ok := items[key]
		if !ok {
			return DeleteResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, mutation.listType, mutation.slotIndex)
		}
		if isEquipmentLocked(stack) {
			return DeleteResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrItemLocked, mutation.listType, mutation.slotIndex)
		}
		if mutation.itemID != 0 && stack.ItemID != int64(mutation.itemID) {
			return DeleteResult{}, fmt.Errorf("%w: list=%d slot=%d want=%d got=%d", ErrItemMismatch, mutation.listType, mutation.slotIndex, mutation.itemID, stack.ItemID)
		}

		applied := normalizeDeleteCount(stack.Count, mutation.count)
		remaining := stack.Count - applied
		if remaining <= 0 {
			delete(items, key)
			remaining = 0
		} else {
			stack.Count = remaining
			items[key] = stack
		}
		if accountOwned {
			changedAccount = true
		} else if field == dnfrepo.InventoryFieldWarehouse {
			changedWarehouse = true
		} else {
			changedSlots = true
		}
		result.Removed = append(result.Removed, DeletedItem{
			ListType:       mutation.listType,
			SlotIndex:      mutation.slotIndex,
			ItemID:         stack.ItemID,
			RequestedCount: mutation.count,
			AppliedCount:   applied,
			RemainingCount: remaining,
		})
	}

	fields := make([]dnfrepo.InventoryField, 0, 2)
	if changedSlots {
		fields = append(fields, dnfrepo.InventoryFieldSlots)
	}
	if changedWarehouse {
		fields = append(fields, dnfrepo.InventoryFieldWarehouse)
	}
	if len(fields) == 0 && !changedAccount {
		return result, nil
	}
	now := time.Now()
	if len(fields) > 0 {
		record.UpdatedAt = now
		if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, fields...); err != nil {
			return DeleteResult{}, err
		}
	}
	if changedAccount {
		account.UpdatedAt = now
		if err := o.accountRepo.Save(ctx, account); err != nil {
			return DeleteResult{}, err
		}
	}
	result.Changed = true
	return result, nil
}

func (o *Owner) deletePetInventory(ctx context.Context, characterID string, mutations []deleteMutation) (DeleteResult, error) {
	if o.petItems == nil || o.pets == nil {
		return DeleteResult{}, ErrPetInventoryOwnerRequired
	}
	var result DeleteResult
	err := o.petItems.WithinCharacterPets(ctx, characterID, func(inventoryRepo dnfrepo.InventoryRepository, equipmentRepo dnfrepo.EquipmentRepository, petRepo dnfrepo.PetRepository) error {
		record, ok, err := inventoryRepo.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInventoryNotFound
		}
		record = dnfrepo.CloneInventory(record)
		record.CharacterID = characterID
		if record.Slots == nil {
			record.Slots = make(map[string]dnfrepo.ItemStack)
		}

		var equipmentRecord dnfrepo.EquipmentRecord
		if equipmentRepo != nil {
			if loadedEq, eqFound, eqErr := equipmentRepo.Load(ctx, characterID); eqErr != nil {
				return eqErr
			} else if eqFound {
				equipmentRecord = loadedEq
			}
		}
		wornPetSerial := int64(0)
		if worn, wornFound := equipmentRecord.Entries[strconv.Itoa(int(currentPetWornEquipmentSlot))]; wornFound && worn.ItemID > 0 {
			wornPetSerial = petDeleteExtraSerial(worn.Extra)
		}

		petRecord, petFound, err := petRepo.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if petFound {
			petRecord = dnfrepo.ClonePet(petRecord)
			petRecord.CharacterID = characterID
			if petRecord.Entries == nil {
				petRecord.Entries = make(map[string]dnfrepo.PetEntry)
			}
		}

		changedSlots := false
		changedPets := false
		local := DeleteResult{CharacterID: characterID, Removed: make([]DeletedItem, 0, len(mutations))}
		for _, mutation := range mutations {
			seg := petInventorySlotSegment(mutation.slotIndex)
			if seg == 0 {
				return fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, mutation.listType, mutation.slotIndex)
			}
			key := slotKey(listTypePet, mutation.slotIndex)
			stack, exists := record.Slots[key]
			if !exists {
				return fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, listTypePet, mutation.slotIndex)
			}
			if isEquipmentLocked(stack) {
				return fmt.Errorf("%w: list=%d slot=%d", ErrItemLocked, listTypePet, mutation.slotIndex)
			}
			if mutation.itemID != 0 && stack.ItemID != int64(mutation.itemID) {
				return fmt.Errorf("%w: list=%d slot=%d want=%d got=%d", ErrItemMismatch, listTypePet, mutation.slotIndex, mutation.itemID, stack.ItemID)
			}

			if seg == petInventorySegmentCreature {
				serial := petDeleteExtraSerial(stack.Extra)
				if serial > 0 && wornPetSerial > 0 && serial == wornPetSerial {
					return fmt.Errorf("%w: list=%d slot=%d serial=%d", ErrPetEquippedCannotDelete, listTypePet, mutation.slotIndex, serial)
				}
				if petFound {
					matchedKey := findPetEntryKeyForDelete(petRecord, serial, mutation.slotIndex, stack.ItemID)
					if matchedKey != "" {
						if strings.TrimSpace(petRecord.EquippedKey) != "" && petRecord.EquippedKey == matchedKey {
							return fmt.Errorf("%w: list=%d slot=%d pet=%s", ErrPetEquippedCannotDelete, listTypePet, mutation.slotIndex, matchedKey)
						}
						delete(petRecord.Entries, matchedKey)
						changedPets = true
					}
				}
			}

			applied := normalizeDeleteCount(stack.Count, mutation.count)
			remaining := stack.Count - applied
			if remaining <= 0 {
				delete(record.Slots, key)
				remaining = 0
			} else {
				stack.Count = remaining
				record.Slots[key] = stack
			}
			changedSlots = true
			local.Removed = append(local.Removed, DeletedItem{
				ListType:       listTypePet,
				SlotIndex:      mutation.slotIndex,
				ItemID:         stack.ItemID,
				RequestedCount: mutation.count,
				AppliedCount:   applied,
				RemainingCount: remaining,
			})
		}

		if !changedSlots {
			result = local
			return nil
		}
		now := time.Now()
		record.UpdatedAt = now
		if err := dnfrepo.SaveInventoryFields(ctx, inventoryRepo, record, dnfrepo.InventoryFieldSlots); err != nil {
			return err
		}
		if changedPets {
			petRecord.UpdatedAt = now
			if err := dnfrepo.SavePetFields(ctx, petRepo, petRecord, dnfrepo.PetFieldEntries); err != nil {
				return err
			}
		}
		local.Changed = true
		result = local
		return nil
	})
	return result, err
}

func petDeleteExtraSerial(extra map[string]string) int64 {
	for _, key := range []string{
		"creature_serial_or_handle",
		"creature_key",
		"creature_serial",
		"pet_serial",
		"serial",
		"handle",
		"instance_value",
		"item_uid",
	} {
		raw := strings.TrimSpace(extra[key])
		if raw == "" {
			continue
		}
		if v, err := strconv.ParseInt(raw, 0, 64); err == nil && v > 0 {
			return v
		}
	}
	return 0
}

func findPetEntryKeyForDelete(record dnfrepo.PetRecord, serial int64, slot int16, itemID int64) string {
	if serial > 0 {
		direct := strconv.FormatInt(serial, 10)
		if entry, ok := record.Entries[direct]; ok && (entry.ItemID == 0 || entry.ItemID == itemID) {
			return direct
		}
		for key, entry := range record.Entries {
			if entry.CreatureKey != 0 && int64(entry.CreatureKey) == serial {
				return key
			}
			if parsed, err := strconv.ParseInt(strings.TrimSpace(entry.PetKey), 0, 64); err == nil && parsed == serial {
				return key
			}
			if extraSerial := petDeleteExtraSerial(entry.Extra); extraSerial == serial {
				return key
			}
		}
	}
	for key, entry := range record.Entries {
		if entry.SourceListType == listTypePet && entry.SourceSlotIndex == slot && entry.ItemID == itemID {
			return key
		}
	}
	return ""
}

// Sell 校验出售价格证据并扣减物品。
// 正价格出售需要钱包和背包同事务提交；当前仓储没有跨 repo 事务实现时拒绝，避免半提交。
func (o *Owner) Sell(ctx context.Context, cmd Command) (SellResult, error) {
	if o == nil || o.repo == nil {
		return SellResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return SellResult{}, ErrCharacterRequired
	}
	if err := checkInventoryRemovalListType(cmd.SourceListType); err != nil {
		return SellResult{}, err
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	if !o.inItemTransaction {
		var result SellResult
		err := o.withinInventoryTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.Sell(ctx, cmd)
			return err
		})
		return result, err
	}
	record, ok, err := o.repo.Load(ctx, characterID)
	if err != nil {
		return SellResult{}, err
	}
	if !ok {
		return SellResult{}, ErrInventoryNotFound
	}

	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}
	if record.Warehouse == nil {
		record.Warehouse = make(map[string]dnfrepo.ItemStack)
	}

	items, field := itemMapForList(&record, cmd.SourceListType)
	key := slotKey(cmd.SourceListType, cmd.SourceSlotIndex)
	stack, ok := items[key]
	if !ok {
		return SellResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	if isEquipmentLocked(stack) {
		return SellResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrItemLocked, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	sellGold, err := sellGoldOf(stack)
	if err != nil {
		return SellResult{}, err
	}
	if o.characters == nil {
		return SellResult{}, fmt.Errorf("%w: character repository missing", ErrWalletTxnRequired)
	}
	if o.characters == nil {
		return SellResult{}, fmt.Errorf("%w: character repository missing", ErrWalletTxnRequired)
	}
	character, ok, err := o.characters.Load(ctx, characterID)
	if err != nil {
		return SellResult{}, err
	}
	if !ok {
		return SellResult{}, fmt.Errorf("%w: character=%s", ErrWalletTxnRequired, characterID)
	}

	applied := normalizeDeleteCount(stack.Count, int64(cmd.Count))
	goldDelta := sellGold * applied
	if goldDelta != 0 {
		return SellResult{}, fmt.Errorf("%w: goldDelta=%d", ErrWalletTxnRequired, goldDelta)
	}

	remaining := stack.Count - applied
	if remaining <= 0 {
		delete(items, key)
		remaining = 0
	} else {
		stack.Count = remaining
		items[key] = stack
	}

	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, field); err != nil {
		return SellResult{}, err
	}
	return SellResult{
		CharacterID: characterID,
		Sold: DeletedItem{
			ListType:       cmd.SourceListType,
			SlotIndex:      cmd.SourceSlotIndex,
			ItemID:         stack.ItemID,
			RequestedCount: int64(cmd.Count),
			AppliedCount:   applied,
			RemainingCount: remaining,
		},
		GoldDelta:   goldDelta,
		UpdatedGold: character.Stats["gold"],
		Changed:     true,
	}, nil
}

// Move 按当前已验证的安全子集移动背包格子，并只写 inventory repository。
// 装备穿脱、账号仓库和成功 ACK/刷新顺序仍需要 EXE/MCP 证据闭合后交给对应 owner。
func (o *Owner) Move(ctx context.Context, cmd Command) (MoveResult, error) {
	if o == nil || o.repo == nil {
		return MoveResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return MoveResult{}, ErrCharacterRequired
	}
	if cmd.SourceListType == listTypeAccountCargo || cmd.DestinationListType == listTypeAccountCargo {
		characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
		return o.moveAccountCargo(ctx, characterID, cmd)
	}
	if err := checkMoveListType(cmd.SourceListType); err != nil {
		return MoveResult{}, err
	}
	if err := checkMoveListType(cmd.DestinationListType); err != nil {
		return MoveResult{}, err
	}
	// list 38 是 0..48（勋章页）+ 49..97（守护珠页）拼成的 98 格容器；页外的槽位
	// 既不在客户端勋章栏的物理范围内，也不该被落库。
	if cmd.SourceListType == listTypeGuildMedal && !guildMedalContainerSlotContains(cmd.SourceSlotIndex) {
		return MoveResult{}, fmt.Errorf("%w: guild-medal source slot=%d", ErrUnsupportedList, cmd.SourceSlotIndex)
	}
	if cmd.DestinationListType == listTypeGuildMedal && !guildMedalContainerSlotContains(cmd.DestinationSlotIndex) {
		return MoveResult{}, fmt.Errorf("%w: guild-medal destination slot=%d", ErrUnsupportedList, cmd.DestinationSlotIndex)
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	petSegment, petMove := petInventoryMoveSegment(cmd)
	if cmd.SourceListType == listTypePet && cmd.DestinationListType == listTypePet {
		if !petMove {
			return MoveResult{}, fmt.Errorf("%w: pet inventory move crosses container segments src=%d dst=%d", ErrUnsupportedList, cmd.SourceSlotIndex, cmd.DestinationSlotIndex)
		}
		if !o.inPetTransaction {
			return o.movePetInventory(ctx, characterID, cmd, petSegment)
		}
	}
	if dnfrepo.IsAccountSharedInventorySlot(cmd.SourceListType, cmd.SourceSlotIndex) ||
		dnfrepo.IsAccountSharedInventorySlot(cmd.DestinationListType, cmd.DestinationSlotIndex) {
		return o.moveAccountShared(ctx, characterID, cmd)
	}
	if !o.inItemTransaction {
		var result MoveResult
		err := o.withinInventoryTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.Move(ctx, cmd)
			return err
		})
		return result, err
	}
	record, ok, err := o.loadInventoryWithContainerState(ctx, characterID)
	if err != nil {
		return MoveResult{}, err
	}
	if !ok {
		return MoveResult{}, ErrInventoryNotFound
	}

	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}
	if record.Warehouse == nil {
		record.Warehouse = make(map[string]dnfrepo.ItemStack)
	}

	srcItems, srcField := itemMapForList(&record, cmd.SourceListType)
	dstItems, dstField := itemMapForList(&record, cmd.DestinationListType)
	cmd, err = planCargoMove(cmd, srcItems, dstItems, record.ContainerState, 0)
	if err != nil {
		return MoveResult{}, err
	}
	srcKey := slotKey(cmd.SourceListType, cmd.SourceSlotIndex)
	dstKey := slotKey(cmd.DestinationListType, cmd.DestinationSlotIndex)
	result := MoveResult{
		CharacterID:          characterID,
		SourceListType:       cmd.SourceListType,
		SourceSlotIndex:      cmd.SourceSlotIndex,
		DestinationListType:  cmd.DestinationListType,
		DestinationSlotIndex: cmd.DestinationSlotIndex,
		MoveCount:            int64(cmd.MoveCount),
		Mode:                 "noop",
	}
	if srcField == dstField && srcKey == dstKey {
		return result, nil
	}
	if err := validateMovePlacement(cmd, srcItems, dstItems, record.ContainerState); err != nil {
		return MoveResult{}, err
	}

	source, sourceOK := srcItems[srcKey]
	destination, destinationOK := dstItems[dstKey]
	if !sourceOK && !destinationOK {
		return MoveResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	if sourceOK && source.Count <= 0 {
		return MoveResult{}, fmt.Errorf("%w: list=%d slot=%d count=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex, source.Count)
	}
	if !sourceOK {
		if destination.Count <= 0 {
			return MoveResult{}, fmt.Errorf("%w: list=%d slot=%d count=%d", ErrSlotNotFound, cmd.DestinationListType, cmd.DestinationSlotIndex, destination.Count)
		}
		moveCount := normalizeMoveCount(destination, int64(cmd.MoveCount))
		if moveCount <= 0 {
			return MoveResult{}, fmt.Errorf("%w: list=%d slot=%d count=%d", ErrSlotNotFound, cmd.DestinationListType, cmd.DestinationSlotIndex, destination.Count)
		}
		excludedSlots := []int16{cmd.SourceSlotIndex}
		if cmd.SourceListType == cmd.DestinationListType {
			excludedSlots = append(excludedSlots, cmd.DestinationSlotIndex)
		}
		if allowMoveAutoMerge(cmd) && !isMainItemQuickSlot(cmd.SourceListType, cmd.SourceSlotIndex) {
			if targetSlot, target, ok := findCompatibleStackSlot(
				moveMergeCandidates(srcItems, cmd, destination, cmd.SourceListType, record.ContainerState),
				cmd.SourceListType,
				destination,
				moveCount,
				excludedSlots...,
			); ok {
				preserveMergedStackLimit(&target, destination)
				target.Count += moveCount
				updateStackRawAmount(&target)
				if destination.Count <= moveCount {
					delete(dstItems, dstKey)
				} else {
					destination.Count -= moveCount
					updateStackRawAmount(&destination)
					dstItems[dstKey] = destination
				}
				srcItems[slotKey(cmd.SourceListType, targetSlot)] = target
				result.MoveCount = moveCount
				result.Mode = "auto_stack_reverse"
				// 金库跨容器自动合并记录实际落点，供 ACK 投影；其他搬运保持既有结果。
				if isVaultContainerList(cmd.SourceListType) || isVaultContainerList(cmd.DestinationListType) {
					result.SourceSlotIndex = targetSlot
				}
				result, err = o.withMoveRefresh(ctx, cmd, result, &record, cmd.SourceListType, cmd.DestinationListType)
				if err != nil {
					return MoveResult{}, err
				}
				// 源格本来是空的：被改的是"自动并入的那一格"（源容器）与目标格。
				keys := newBagMoveWriteKeys(srcField, dstField)
				keys.add(srcField, slotKey(cmd.SourceListType, targetSlot))
				keys.add(dstField, dstKey)
				return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
			}
		}
		if canSplitStack(destination, moveCount) {
			moved := cloneStack(destination)
			moved.Count = moveCount
			updateStackRawAmount(&moved)
			destination.Count -= moveCount
			updateStackRawAmount(&destination)
			dstItems[dstKey] = destination
			srcItems[srcKey] = applySortLockOnMove(moved, cmd.DestinationListType, cmd.DestinationSlotIndex, cmd.SourceListType, cmd.SourceSlotIndex)
			result.MoveCount = moveCount
			result.Mode = "reverse_split"
			if cmd.SourceListType == cmd.DestinationListType {
				result, err = o.withMoveRefresh(ctx, cmd, result, &record, cmd.SourceListType)
				if err != nil {
					return MoveResult{}, err
				}
			}
			keys := newBagMoveWriteKeys(srcField, dstField)
			keys.add(srcField, srcKey)
			keys.add(dstField, dstKey)
			return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
		}
		delete(dstItems, dstKey)
		srcItems[srcKey] = applySortLockOnMove(destination, cmd.DestinationListType, cmd.DestinationSlotIndex, cmd.SourceListType, cmd.SourceSlotIndex)
		result.MoveCount = destination.Count
		result.Mode = "reverse_move"
		keys := newBagMoveWriteKeys(srcField, dstField)
		keys.add(srcField, srcKey)
		keys.add(dstField, dstKey)
		return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
	}

	moveCount := normalizeMoveCount(source, int64(cmd.MoveCount))
	if moveCount <= 0 {
		return MoveResult{}, fmt.Errorf("%w: list=%d slot=%d count=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex, source.Count)
	}
	if !destinationOK {
		excludedSlots := []int16{cmd.DestinationSlotIndex}
		if cmd.SourceListType == cmd.DestinationListType {
			excludedSlots = append(excludedSlots, cmd.SourceSlotIndex)
		}
		if allowMoveAutoMerge(cmd) && !isMainItemQuickSlot(cmd.DestinationListType, cmd.DestinationSlotIndex) {
			if targetSlot, target, ok := findCompatibleStackSlot(
				moveMergeCandidates(dstItems, cmd, source, cmd.DestinationListType, record.ContainerState),
				cmd.DestinationListType,
				source,
				moveCount,
				excludedSlots...,
			); ok {
				preserveMergedStackLimit(&target, source)
				target.Count += moveCount
				updateStackRawAmount(&target)
				if source.Count <= moveCount {
					delete(srcItems, srcKey)
				} else {
					source.Count -= moveCount
					updateStackRawAmount(&source)
					srcItems[srcKey] = source
				}
				dstItems[slotKey(cmd.DestinationListType, targetSlot)] = target
				result.MoveCount = moveCount
				result.Mode = "auto_stack"
				// 金库自动合并记录实际落点，供 ACK 投影。
				if isVaultContainerList(cmd.SourceListType) || isVaultContainerList(cmd.DestinationListType) {
					result.DestinationSlotIndex = targetSlot
				}
				result, err = o.withMoveRefresh(ctx, cmd, result, &record, cmd.SourceListType, cmd.DestinationListType)
				if err != nil {
					return MoveResult{}, err
				}
				// 目标格本来是空的：被改的是源格与"自动并入的那一格"（目标容器）。
				keys := newBagMoveWriteKeys(srcField, dstField)
				keys.add(srcField, srcKey)
				keys.add(dstField, slotKey(cmd.DestinationListType, targetSlot))
				return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
			}
		}
		if canSplitStack(source, moveCount) {
			moved := cloneStack(source)
			moved.Count = moveCount
			updateStackRawAmount(&moved)
			source.Count -= moveCount
			updateStackRawAmount(&source)
			srcItems[srcKey] = source
			dstItems[dstKey] = applySortLockOnMove(moved, cmd.SourceListType, cmd.SourceSlotIndex, cmd.DestinationListType, cmd.DestinationSlotIndex)
			result.MoveCount = moveCount
			result.Mode = "split"
			if cmd.SourceListType == cmd.DestinationListType {
				result, err = o.withMoveRefresh(ctx, cmd, result, &record, cmd.SourceListType)
				if err != nil {
					return MoveResult{}, err
				}
			}
			keys := newBagMoveWriteKeys(srcField, dstField)
			keys.add(srcField, srcKey)
			keys.add(dstField, dstKey)
			return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
		}
		delete(srcItems, srcKey)
		dstItems[dstKey] = applySortLockOnMove(source, cmd.SourceListType, cmd.SourceSlotIndex, cmd.DestinationListType, cmd.DestinationSlotIndex)
		result.MoveCount = source.Count
		result.Mode = "move"
		keys := newBagMoveWriteKeys(srcField, dstField)
		keys.add(srcField, srcKey)
		keys.add(dstField, dstKey)
		return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
	}

	if canStack(source, destination, moveCount) {
		preserveMergedStackLimit(&destination, source)
		destination.Count += moveCount
		updateStackRawAmount(&destination)
		if source.Count <= moveCount {
			delete(srcItems, srcKey)
		} else {
			source.Count -= moveCount
			updateStackRawAmount(&source)
			srcItems[srcKey] = source
		}
		dstItems[dstKey] = destination
		result.MoveCount = moveCount
		result.Mode = "stack"
		keys := newBagMoveWriteKeys(srcField, dstField)
		keys.add(srcField, srcKey)
		keys.add(dstField, dstKey)
		if isMainPersonalCargoCrossList(cmd.SourceListType, cmd.DestinationListType) {
			// The bridge can refresh the exact source and destination rows for
			// this explicit cross-container merge. Avoid constructing full
			// list snapshots that invalidate the client's active op19 objects.
			return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
		}
		result, err = o.withMoveRefresh(ctx, cmd, result, &record, cmd.SourceListType, cmd.DestinationListType)
		if err != nil {
			return MoveResult{}, err
		}
		return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
	}

	srcItems[srcKey] = applySortLockOnMove(destination, cmd.DestinationListType, cmd.DestinationSlotIndex, cmd.SourceListType, cmd.SourceSlotIndex)
	dstItems[dstKey] = applySortLockOnMove(source, cmd.SourceListType, cmd.SourceSlotIndex, cmd.DestinationListType, cmd.DestinationSlotIndex)
	result.MoveCount = source.Count
	result.Mode = "swap"
	keys := newBagMoveWriteKeys(srcField, dstField)
	keys.add(srcField, srcKey)
	keys.add(dstField, dstKey)
	return saveMoveResult(ctx, o.repo, record, srcField, dstField, keys, result)
}

func isMainPersonalCargoCrossList(sourceListType, destinationListType byte) bool {
	return sourceListType != destinationListType &&
		(sourceListType == listTypeMain || sourceListType == listTypePersonalCargo) &&
		(destinationListType == listTypeMain || destinationListType == listTypePersonalCargo)
}

func (o *Owner) movePetInventory(ctx context.Context, characterID string, cmd Command, segment byte) (MoveResult, error) {
	if o.petItems == nil || o.pets == nil {
		return MoveResult{}, ErrPetInventoryOwnerRequired
	}
	var result MoveResult
	err := o.petItems.WithinCharacterPets(ctx, characterID, func(inventory dnfrepo.InventoryRepository, equipment dnfrepo.EquipmentRepository, pets dnfrepo.PetRepository) error {
		txOwner := *o
		txOwner.repo = inventory
		txOwner.pets = pets
		txOwner.inItemTransaction = true
		txOwner.inPetTransaction = true
		if segment == petInventorySegmentCreature {
			if _, err := creaturestate.ReconcileInventory(ctx, characterID, inventory, equipment, pets); err != nil {
				return err
			}
		}
		var err error
		result, err = txOwner.Move(ctx, cmd)
		if err != nil {
			return err
		}
		if segment == petInventorySegmentCreature && result.Changed {
			_, err = creaturestate.ReconcileInventory(ctx, characterID, inventory, equipment, pets)
		}
		return err
	})
	return result, err
}

const (
	petInventorySegmentCreature byte = iota + 1
	petInventorySegmentArtifact
	petInventorySegmentConsumable
)

func petInventoryMoveSegment(cmd Command) (byte, bool) {
	if cmd.SourceListType != listTypePet || cmd.DestinationListType != listTypePet {
		return 0, false
	}
	source := petInventorySlotSegment(cmd.SourceSlotIndex)
	destination := petInventorySlotSegment(cmd.DestinationSlotIndex)
	return source, source != 0 && source == destination
}

func petInventorySlotSegment(slot int16) byte {
	switch {
	case slot >= 0 && slot <= 139:
		return petInventorySegmentCreature
	case slot >= 140 && slot <= 188:
		return petInventorySegmentArtifact
	case slot >= 189 && slot <= 238:
		return petInventorySegmentConsumable
	default:
		return 0
	}
}

// Sort 按当前客户端已确认的 category 段整理物品栏，并只保存对应 inventory 字段。
// 根据已确认的 condition 排序，保留位置锁和未参与整理的分页；
// Main/Avatar/PersonalCargo 的专用 op13 刷新均由 handler 在成功 ACK 后发送。
// Pet/list7 同时拥有 PetRecord 状态，必须由 typed pet owner 整体整理，通用 inventory owner fail-close。
func (o *Owner) Sort(ctx context.Context, cmd Command) (SortResult, error) {
	if o == nil || o.repo == nil {
		return SortResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return SortResult{}, ErrCharacterRequired
	}
	if cmd.SourceListType == listTypeAccountCargo {
		return o.sortAccountCargo(ctx, cmd)
	}
	if err := checkSortListType(cmd.SourceListType); err != nil {
		return SortResult{}, err
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	if cmd.SourceListType == listTypeMain && strings.TrimSpace(cmd.AccountID) != "" && !o.inAccountItemTx {
		if o.accountRepo == nil || o.accountItems == nil {
			return SortResult{}, ErrAccountSharedOwnerUnavailable
		}
		var result SortResult
		err := o.accountItems.WithinAccountCharacterItems(ctx, strings.TrimSpace(cmd.AccountID), characterID, func(accounts dnfrepo.AccountInventoryRepository, characters dnfrepo.InventoryRepository) error {
			txOwner := *o
			txOwner.repo = characters
			txOwner.accountRepo = accounts
			txOwner.inItemTransaction = true
			txOwner.inAccountItemTx = true
			var err error
			result, err = txOwner.Sort(ctx, cmd)
			return err
		})
		if err != nil {
			return SortResult{}, err
		}
		return result, nil
	}
	if !o.inItemTransaction {
		var result SortResult
		err := o.withinInventoryTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.Sort(ctx, cmd)
			return err
		})
		return result, err
	}
	record, ok, err := o.loadInventoryWithContainerState(ctx, characterID)
	if err != nil {
		return SortResult{}, err
	}
	if !ok {
		return SortResult{}, ErrInventoryNotFound
	}

	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}
	if record.Warehouse == nil {
		record.Warehouse = make(map[string]dnfrepo.ItemStack)
	}

	items, field := itemMapForList(&record, cmd.SourceListType)
	start, end, ok := sortSegment(cmd.SourceListType, cmd.Category)
	result := SortResult{
		CharacterID:          characterID,
		ListType:             cmd.SourceListType,
		Category:             cmd.Category,
		StartSlot:            start,
		EndSlot:              end,
		Mode:                 "noop",
		ContainerStateLoaded: true,
	}
	if record.ContainerState != nil {
		state := *record.ContainerState
		result.ContainerState = &state
	}
	if !ok {
		result.Refresh, err = o.sortRefreshSnapshot(ctx, cmd, items)
		if err != nil {
			return SortResult{}, err
		}
		return result, nil
	}
	if cmd.SourceListType == listTypePersonalCargo && record.ContainerState != nil && record.ContainerState.PersonalCargoSlotCount > 0 {
		if capacityEnd := int16(record.ContainerState.PersonalCargoSlotCount) - 1; capacityEnd > end {
			end = capacityEnd
		}
	}
	candidates, lockedSlots := sortCandidates(items, cmd.SourceListType, start, end)
	// 旧越界行参与容量核对；装不下时拒绝整次整理，保留所有真实物品。
	end = dnfplacement.OpenRangeEnd(cmd.SourceListType, start, end, record.ContainerState)
	if len(candidates) > int(end-start+1) {
		return SortResult{}, ErrMoveSlotLocked
	}
	result.EndSlot = end
	result.MovedCount = len(candidates)
	targets := sortTargetSlots(start, end, lockedSlots)
	if len(candidates) == 0 {
		result.Refresh, err = o.sortRefreshSnapshot(ctx, cmd, items)
		if err != nil {
			return SortResult{}, err
		}
		return result, nil
	}
	if len(targets) < len(candidates) {
		return SortResult{}, fmt.Errorf("%w: candidates=%d targets=%d", ErrSortLockSlotMismatch, len(candidates), len(targets))
	}

	if err := orderSortCandidates(candidates, cmd); err != nil {
		return SortResult{}, err
	}

	changed := false
	for index, candidate := range candidates {
		if candidate.slot != targets[index] {
			changed = true
			break
		}
	}
	if !changed {
		result.Refresh, err = o.sortRefreshSnapshot(ctx, cmd, items)
		if err != nil {
			return SortResult{}, err
		}
		return result, nil
	}

	for _, candidate := range candidates {
		delete(items, slotKey(cmd.SourceListType, candidate.slot))
	}
	for index, candidate := range candidates {
		moved := candidate.stack
		if moved.Extra != nil && strings.TrimSpace(moved.Extra["equipment_lock_slot"]) != "" {
			moved = cloneStack(moved)
			moved.Extra["equipment_lock_slot"] = strconv.Itoa(int(targets[index]))
		}
		items[slotKey(cmd.SourceListType, targets[index])] = moved
	}

	result.Refresh, err = o.sortRefreshSnapshot(ctx, cmd, items)
	if err != nil {
		return SortResult{}, err
	}
	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, field); err != nil {
		return SortResult{}, err
	}
	result.Mode = "sort"
	result.Changed = true

	return result, nil
}

// sortRefreshSnapshot freezes the op13 view a sort ACK advertises. The body is
// a full-table snapshot, so every row the client owns has to be present: list 0
// keeps the account-owned crystal/soul rows at their unchanged 354..365
// addresses, exactly like the session snapshot and the post-move refresh.
// Omitting these rows constructs a partial full-table snapshot; the P66 GUI
// report is consistent with that gap, but still needs native acceptance.
func (o *Owner) sortRefreshSnapshot(
	ctx context.Context,
	cmd Command,
	items map[string]dnfrepo.ItemStack,
) (map[string]dnfrepo.ItemStack, error) {
	snapshot := cloneItemMap(items)
	if cmd.SourceListType != listTypeMain || o == nil || o.accountRepo == nil {
		return snapshot, nil
	}
	accountID := strings.TrimSpace(cmd.AccountID)
	if accountID == "" {
		return snapshot, nil
	}
	account, _, err := o.accountRepo.Load(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return dnfrepo.MergeAccountSharedInventory(dnfrepo.InventoryRecord{Slots: snapshot}, account).Slots, nil
}

// Repair 按当前仓储中已有的耐久证据修复背包/仓库装备。
// 这里只允许 repair_gold=0 的安全子集；穿戴装备、全修和金币扣减继续交给后续 equipment/wallet owner。
// Repair repairs one bag/cargo equipment stack per the 86JP TryRepairSingle
// model: runtime-PVF evidence prices the job, gold and durability commit in
// the same character-asset transaction, body[5]=1 with an active 魔王契约
// (586) is free, and body[7]=1 quick repair pays the pricetable rate.
// slot=-1 (repair all) is owned by the equipment owner upstream.
func (o *Owner) Repair(ctx context.Context, cmd Command, costResolver alignedcmd.RepairCostResolver) (RepairResult, error) {
	if o == nil || o.repo == nil || o.assets == nil {
		return RepairResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return RepairResult{}, ErrCharacterRequired
	}
	if cmd.SourceSlotIndex == -1 {
		return RepairResult{}, ErrRepairAllRequiresOwners
	}
	if err := checkRepairListType(cmd.SourceListType); err != nil {
		return RepairResult{}, err
	}
	if costResolver == nil {
		return RepairResult{}, ErrRepairCostMissing
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	var result RepairResult
	err := o.assets.WithinCharacterAssets(ctx, characterID, func(characters dnfrepo.CharacterRepository, inventoryRepo dnfrepo.InventoryRepository, _ dnfrepo.EquipmentRepository) error {
		record, ok, err := inventoryRepo.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInventoryNotFound
		}
		record = dnfrepo.CloneInventory(record)
		record.CharacterID = characterID
		if record.Slots == nil {
			record.Slots = make(map[string]dnfrepo.ItemStack)
		}
		if record.Warehouse == nil {
			record.Warehouse = make(map[string]dnfrepo.ItemStack)
		}

		items, field := itemMapForList(&record, cmd.SourceListType)
		key := slotKey(cmd.SourceListType, cmd.SourceSlotIndex)
		stack, ok := items[key]
		if !ok {
			return fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
		}
		oldDurability, _, err := repairDurabilityOf(stack)
		if err != nil {
			return err
		}
		evidence, err := costResolver(stack.ItemID)
		if err != nil {
			return err
		}
		maxDurability := evidence.MaxDurability
		if maxDurability <= 0 {
			return fmt.Errorf("%w: list=%d slot=%d item=%d", ErrRepairNotRepairable, cmd.SourceListType, cmd.SourceSlotIndex, stack.ItemID)
		}
		character, found, err := characters.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%w: character=%s", ErrWalletTxnRequired, characterID)
		}
		character = dnfrepo.CloneCharacter(character)
		if character.Stats == nil {
			return fmt.Errorf("%w: character=%s has no stats", ErrWalletTxnRequired, characterID)
		}
		gold := character.Stats["gold"]
		result = RepairResult{
			CharacterID:   characterID,
			ListType:      cmd.SourceListType,
			SlotIndex:     cmd.SourceSlotIndex,
			OldDurability: oldDurability,
			NewDurability: maxDurability,
		}
		if oldDurability >= maxDurability {
			result.NewDurability = oldDurability
			result.UpdatedGold = gold
			return nil
		}
		cost := dnfequip.CalcRepairCost(evidence, oldDurability, int(upgradeLevelOf(stack)), cmd.QuickRepair)
		freeRepair := false
		statsChanged := false
		if cost != 0 && cmd.AutoRepair && o.premiumActive(ctx, cmd.AccountID, premium.DevilSlotType(premium.DevilSlotAutoRepair)) {
			if premium.TryConsumeDaily(&character, premium.DevilSlotAutoRepair, time.Now().UTC()) {
				cost = 0
				freeRepair = true
				statsChanged = true
			}
		}
		if cost > gold {
			return fmt.Errorf("%w: cost=%d gold=%d", ErrRepairGoldInsufficient, cost, gold)
		}
		if cost > 0 {
			character.Stats["gold"] = gold - cost
			statsChanged = true
		}
		dnfrepo.AddBattlePassCounter(&character, 18, -1, 1, time.Now())
		statsChanged = true
		if statsChanged {
			character.UpdatedAt = time.Now()
			if err := dnfrepo.SaveCharacterFields(ctx, characters, character, dnfrepo.CharacterFieldStats); err != nil {
				return err
			}
		}

		stack = cloneStack(stack)
		if stack.Extra == nil {
			stack.Extra = make(map[string]string, 1)
		}
		stack.Extra["durability"] = strconv.FormatInt(maxDurability, 10)
		if len(stack.RawEntry) >= 12 {
			stack.RawEntry = append([]byte(nil), stack.RawEntry...)
			// 写回与客户端读的偏移一致：0x77 行 → +0x0B..0x0C，legacy 行 → +10..11。
			// 旧写法（raw[10]/raw[11]）在 0x77 行上把上限写进 ext/强化字节并把耐久字
			// 低字节清零，等于"收钱不修、还改强化等级"。见 equip/repair_durability_offset.go。
			dnfequip.SetRepairDurabilityWord(stack.RawEntry, stack.ItemID, maxDurability)
		}
		items[key] = stack

		record.UpdatedAt = time.Now()
		if err := dnfrepo.SaveInventoryFields(ctx, inventoryRepo, record, field); err != nil {
			return err
		}
		if err := dnfrepo.RecordCharacterGold(ctx, characters, character, dnfrepo.ActivityGoldRepair, cost, character.UpdatedAt); err != nil {
			return err
		}
		result.Cost = cost
		result.UpdatedGold = gold - cost
		result.Changed = true
		result.FreeRepair = freeRepair
		return nil
	})
	return result, err
}

// premiumActive reports whether the account currently holds an active premium
// contract of the given type. A missing account repository or record reads as
// inactive, so only the explicit free-repair bonus is gated by it.
func (o *Owner) premiumActive(ctx context.Context, accountID string, premiumType int64) bool {
	if o == nil || o.accounts == nil || strings.TrimSpace(accountID) == "" {
		return false
	}
	account, ok, err := o.accounts.Load(ctx, accountID)
	if err != nil || !ok {
		return false
	}
	return premium.Active(account, premiumType, time.Now().UTC())
}

// Upgrade applies the currently proven 86JP/current-EXE upgrade flow for
// backpack equipment: validate target, consume the runtime-PVF material from
// either character inventory or account-shared crystal/soul slots, persist the
// packed upgrade byte, then let the handler send op50 + op0D.
func (o *Owner) Upgrade(ctx context.Context, cmd Command) (UpgradeResult, error) {
	base := newUpgradeResult(cmd, upgradeErrorInvalidTarget)
	if o == nil || o.repo == nil {
		return UpgradeResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return UpgradeResult{}, ErrCharacterRequired
	}
	if cmd.Mode != "reinforce" && cmd.Mode != "amplify" {
		return newUpgradeResult(cmd, upgradeErrorWrongMode), nil
	}
	if cmd.OptionalTicketSlot >= 0 {
		return newUpgradeResult(cmd, upgradeErrorUnsupportedOptionalTicket), nil
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	if !o.inItemTransaction {
		var result UpgradeResult
		wrap := o.withinCharacterAssetTransaction
		if upgradeCommandRequiresAccountMaterial(cmd) {
			wrap = func(ctx context.Context, characterID string, apply func(*Owner) error) error {
				return o.withinAccountCharacterAssetTransaction(ctx, cmd.AccountID, characterID, apply)
			}
		}
		err := wrap(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.Upgrade(ctx, cmd)
			return err
		})
		if err != nil {
			return UpgradeResult{}, err
		}
		if result.CharacterID == "" {
			result = base
			result.CharacterID = characterID
		}
		return result, nil
	}

	record, ok, err := o.loadInventoryWithContainerState(ctx, characterID)
	if err != nil {
		return UpgradeResult{}, err
	}
	if !ok {
		return UpgradeResult{}, ErrInventoryNotFound
	}
	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}

	result := base
	result.CharacterID = characterID
	items := record.Slots
	targetKey := slotKey(listTypeMain, cmd.TargetSlotIndex)
	target, ok := items[targetKey]
	if !ok || target.Count <= 0 || target.ItemID != int64(cmd.TargetItemTemplateID) || !isUpgradeableEquipmentStack(target) {
		return result, nil
	}
	if isEquipmentLocked(target) {
		result.ErrorCode = upgradeErrorLocked
		return result, nil
	}
	if !upgradeDurabilityOK(target) {
		result.ErrorCode = upgradeErrorDurability
		return result, nil
	}
	if _, _, growth := GrowthTicketType(target.ItemID); growth {
		mode, _, valid := GrowthTicketMode(target)
		if !valid || mode != cmd.Mode || !GrowthTicketUsable(target, time.Now()) {
			result.ErrorCode = upgradeErrorWrongMode
			return result, nil
		}
	}
	result.TargetNoticeStack = cloneStack(target)
	oldLevel := upgradeLevelOf(target)
	result.OldLevel = oldLevel
	result.NewLevel = oldLevel
	if cmd.UpgradePolicyRequired && (cmd.UpgradePolicyError != "" || oldLevel != cmd.UpgradePolicyCurrentLevel) {
		result.ErrorCode = upgradeErrorInvalidMaterial
		return result, nil
	}
	if oldLevel > upgradeMaximumCurrentLevelBeforeReject {
		result.ErrorCode = upgradeErrorMaxLevel
		return result, nil
	}

	amplifyType, amplifyValue := upgradeAmplifyState(target)
	switch cmd.Mode {
	case "reinforce":
		if amplifyType != 0 {
			result.ErrorCode = upgradeErrorWrongMode
			return result, nil
		}
	case "amplify":
		if amplifyType == 0 {
			result.ErrorCode = upgradeErrorWrongMode
			return result, nil
		}
		if amplifyValue <= 0 || (amplifyType&0x80) != 0 {
			result.ErrorCode = upgradeErrorAmplifyNotIdentified
			return result, nil
		}
	}

	const (
		upgradeMaterialNone = iota
		upgradeMaterialMain
		upgradeMaterialAccount
	)
	var materialKey string
	var material dnfrepo.ItemStack
	var accountMaterial dnfrepo.AccountInventoryRecord
	materialOwner := upgradeMaterialNone
	requiredMaterialItemID, requiredMaterialCount, hasPVFMaterial := upgradeMaterialRequirement(cmd)
	if cmd.MaterialSlotIndex >= 0 && cmd.MaterialSlotIndex == cmd.TargetSlotIndex {
		result.ErrorCode = upgradeErrorInvalidMaterial
		return result, nil
	}
	// 便携强化/增幅消耗品档（一次性增幅器 / 凯丽的强化器）：材料槽里那一件**替代**
	// 表里的材料与金币（厂商 `FromPortable`：Cost = 该道具 ×1、Gold = 0），所以这一档
	// 既不读 `UpgradeMaterialItemID/Count`、也不查账号共享槽。等级窗口与模式在
	// upgrade_portable_consumable.go 里判定。见该文件头部的现场取证。
	portable := cmd.UpgradePortable
	if portable != nil && upgradePortableConsumableEnabled() {
		if code := upgradePortableConsumableError(portable, cmd, oldLevel); code != 0 {
			result.ErrorCode = code
			return result, nil
		}
		stack, key, code := upgradePortableConsumableMaterial(items, cmd, portable)
		if code != 0 {
			result.ErrorCode = code
			return result, nil
		}
		materialKey = key
		material = stack
		requiredMaterialCount = 1
		materialOwner = upgradeMaterialMain
		hasPVFMaterial = false
		result.PortableConsumable = portable
	} else if hasPVFMaterial {
		if fixedSlot, accountOwned := upgradeAccountSharedMaterialSlot(requiredMaterialItemID); accountOwned {
			if o.accountRepo == nil || strings.TrimSpace(cmd.AccountID) == "" {
				result.ErrorCode = upgradeErrorInvalidMaterial
				return result, nil
			}
			account, found, err := o.accountRepo.Load(ctx, cmd.AccountID)
			if err != nil {
				return UpgradeResult{}, err
			}
			if !found || account.Slots == nil {
				result.ErrorCode = upgradeErrorInvalidMaterial
				return result, nil
			}
			accountMaterial = dnfrepo.CloneAccountInventory(account)
			accountMaterial.AccountID = strings.TrimSpace(cmd.AccountID)
			materialKey = dnfrepo.AccountSharedInventorySlotKey(fixedSlot)
			stack, ok := accountMaterial.Slots[materialKey]
			if !ok || stack.ItemID != requiredMaterialItemID || stack.Count < requiredMaterialCount {
				result.ErrorCode = upgradeErrorInvalidMaterial
				return result, nil
			}
			material = stack
			materialOwner = upgradeMaterialAccount
		} else {
			if cmd.MaterialSlotIndex < 0 || dnfrepo.IsAccountSharedInventorySlot(listTypeMain, cmd.MaterialSlotIndex) {
				result.ErrorCode = upgradeErrorInvalidMaterial
				return result, nil
			}
			materialKey = slotKey(listTypeMain, cmd.MaterialSlotIndex)
			stack, ok := items[materialKey]
			if !ok || stack.ItemID != requiredMaterialItemID || stack.Count < requiredMaterialCount {
				result.ErrorCode = upgradeErrorInvalidMaterial
				return result, nil
			}
			material = stack
			materialOwner = upgradeMaterialMain
		}
	} else if cmd.MaterialSlotIndex >= 0 {
		if dnfrepo.IsAccountSharedInventorySlot(listTypeMain, cmd.MaterialSlotIndex) {
			result.ErrorCode = upgradeErrorInvalidMaterial
			return result, nil
		}
		materialKey = slotKey(listTypeMain, cmd.MaterialSlotIndex)
		stack, ok := items[materialKey]
		if !ok || stack.Count <= 0 {
			result.ErrorCode = upgradeErrorInvalidMaterial
			return result, nil
		}
		requiredMaterialCount = 1
		material = stack
		materialOwner = upgradeMaterialMain
	}

	character, ok, err := o.characters.Load(ctx, characterID)
	if err != nil {
		return UpgradeResult{}, err
	}
	if !ok {
		return UpgradeResult{}, fmt.Errorf("%w: character=%s", ErrWalletTxnRequired, characterID)
	}
	if character.Stats == nil {
		character.Stats = make(map[string]int64, 1)
	}
	result.UpdatedGold = character.Stats["gold"]
	equippedBonus, err := o.equippedUpgradeBonus(ctx, characterID, cmd)
	if err != nil {
		return UpgradeResult{}, err
	}
	goldCost := upgradeGoldCostOf(target, cmd.Mode, oldLevel)
	var conversionKey string
	var conversionItemID int64
	var conversionCount int64
	if cmd.UpgradeCostResolver != nil && !(portable != nil && upgradePortableConsumableEnabled()) {
		quote, err := cmd.UpgradeCostResolver(cmd.Mode, target.ItemID, int(oldLevel), cmd.UpgradeNPCPresent, cmd.UpgradeNPCID)
		if err != nil {
			return UpgradeResult{}, &upgradeCostResolutionError{cause: err}
		}
		if quote.Resolved {
			quote = discountedUpgradeQuote(quote, equippedBonus.GoldDiscount)
			if quote.GoldCost < 0 || quote.ConversionCount < 0 || (quote.ConversionCount > 0 && quote.ConversionItemID <= 0) {
				return UpgradeResult{}, &upgradeCostResolutionError{cause: fmt.Errorf("invalid upgrade cost resolution")}
			}
			goldCost = quote.GoldCost
			if quote.ConversionCount > 0 {
				slot := cmd.UpgradeNPCMaterialSlot
				// The packet supplies only a coordinate. Item identity and quantity come
				// from PVF; aliases with the target, normal material or ticket are refused.
				if !cmd.UpgradeNPCPresent || slot < upgradeProtectTicketScanStart || slot == cmd.TargetSlotIndex || slot == cmd.MaterialSlotIndex || slot == cmd.OptionalTicketSlot || dnfrepo.IsAccountSharedInventorySlot(listTypeMain, slot) {
					result.ErrorCode = upgradeErrorInvalidMaterial
					return result, nil
				}
				conversionKey = slotKey(listTypeMain, slot)
				stack, found := items[conversionKey]
				if !found || stack.ItemID != quote.ConversionItemID || stack.Count < quote.ConversionCount {
					result.ErrorCode = upgradeErrorInvalidMaterial
					return result, nil
				}
				conversionItemID = quote.ConversionItemID
				conversionCount = quote.ConversionCount
			}
		}
	}
	if portable != nil && upgradePortableConsumableEnabled() {
		// 一次性增幅器 / 凯丽的强化器：PVF `[explain]` 与厂商 `FromPortable` 都写明
		// 「不消耗矛盾的结晶体和金币」⇒ 金币恒为 0，也不做金币校验。
		goldCost = 0
	}
	if goldCost > result.UpdatedGold {
		result.ErrorCode = upgradeErrorInsufficientGold
		result.GoldCost = goldCost
		return result, nil
	}

	// RNG: determine success or failure based on PVF success weight.
	successWeight := cmd.UpgradeSuccessWeight
	if successWeight <= 0 && !cmd.UpgradePolicyRequired {
		successWeight = currentUpgradeSuccessBase // backward compat: guaranteed success
	}
	// 穿戴强化宠物/称号（赫尔德、一决胜负、凯丽的最爱等）：
	// PVF [increase upgrade compound rate]（万分比 100=1%）与 [upgrade prob increase]（十万分比）
	// 均为加算，直接叠加到基础成功率上并封顶 100000，再乘算便携器与药水 Buff。
	if successWeight > 0 {
		equippedAddWeight := int64(equippedBonus.AddWeight) + int64(equippedBonus.CompoundRate)*10
		successWeight = int(min(int64(currentUpgradeSuccessBase), max(int64(0), int64(successWeight)+equippedAddWeight)))
	}
	// 十万分比**乘算**加成（厂商 `CalculateFinalSuccessWeight` 的 multiplier 分支）：
	// 便携消耗品 `[action type]` 第 3 参数（真档只出现在「成功之兆强化器/增幅器」
	// = 30000 ⇒ ×1.3）。结果封顶 100000 = 必定成功，因此不会与失败惩罚档错位。
	if portable != nil && upgradePortableConsumableEnabled() && portable.SuccessBonus > 0 {
		successWeight = int(applyUpgradeSuccessMultiplier(int64(successWeight), portable.SuccessBonus))
		result.UpgradeSuccessBonus = portable.SuccessBonus
	}
	// 成功率 buff 药水（强化的奥秘 / 强化秘药 / 增幅秘药 …）：op44 使用时的记账，
	// 这里按模式读回（强化 buff 只加成强化、增幅 buff 只加成增幅；同模式只取一件）。
	// 没有记账 / 已过期 / 被开关关掉都返回 0 = 逐字节不变。见 upgrade_rate_buff.go。
	if buffBonus, buffUntil := upgradeRateBuffActiveBonus(character, cmd.Mode, time.Now().UTC()); buffBonus > 0 {
		successWeight = int(applyUpgradeSuccessMultiplier(int64(successWeight), buffBonus))
		result.UpgradeRateBuffBonus = buffBonus
		result.UpgradeRateBuffUntil = buffUntil
	}
	result.UpgradeSuccessWeight = successWeight
	rolled := rand.Intn(currentUpgradeSuccessBase)
	upgradeSuccess := rolled < successWeight

	var newLevel byte
	var resultCode byte
	if upgradeSuccess {
		newLevel = byte(int(oldLevel) + 1)
		resultCode = upgradeResultCodeSuccess
		target = cloneStack(target)
		setUpgradeLevel(&target, newLevel)
		items[targetKey] = target
	} else {
		newLevel = oldLevel
		switch cmd.UpgradePenaltyType {
		case 3: // destroy
			// 装备保护券先判：厂商参考实现在"惩罚=摧毁"这一档先扫自己的背包找本模式的
			// 保护券（InventoryItemUpgradeService.cs:179-193），找到就消耗一张、装备改为
			// 回落到券的 FailureRetainLevel，resultCode 从 3 变 2（= max(1, effectivePenaltyType)）；
			// 找不到才真的摧毁。判定真源与开关见 upgrade_protect_ticket.go。
			// 现场缺陷：这一档以前只有 `delete(items, targetKey)`，保护券不参与也不消耗。
			reservedConversionSlot := int16(-1)
			if conversionCount > 0 {
				reservedConversionSlot = cmd.UpgradeNPCMaterialSlot
			}
			protectSelection, protectAsked, protectErr, protectOK := findUpgradeProtectTicket(items, cmd, reservedConversionSlot)
			result.ProtectTicketScanned = upgradeProtectTicketLookupActive(cmd)
			result.ProtectTicketCandidates = protectAsked
			result.ProtectTicketScanError = protectErr
			if protectOK {
				if ticket, consumed := consumeUpgradeProtectTicket(items, protectSelection); consumed {
					resultCode = upgradeResultCodeDowngrade
					newLevel = byte(protectSelection.retainLevel)
					if newLevel > oldLevel {
						newLevel = oldLevel
					}
					target = cloneStack(target)
					setUpgradeLevel(&target, newLevel)
					items[targetKey] = target
					result.ProtectTicketConsumed = true
					result.ProtectTicketSlot = protectSelection.slot
					result.ProtectTicketItemID = protectSelection.itemID
					result.ProtectTicketRemaining = ticket.Count
					result.ProtectTicketPVFPath = protectSelection.pvfPath
					result.ProtectTicketRetainLevel = protectSelection.retainLevel
					// 保护档不进摧毁分支：不发补偿道具、不删目标行。
					break
				}
			}
			resultCode = upgradeResultCodeDestroy
			delete(items, targetKey)
			// Grant destruction compensation item. 落位（并入既有同身份行 / 另开一格）
			// 与开关见 upgrade_destroy_bonus.go：旧代码无条件 firstEmptyUpgradeSlot()，
			// 于是每摧毁一把武器就多一行（现场角色 6 的 3243 四行同源）。
			if cmd.UpgradeDestroyBonusItemID > 0 && cmd.UpgradeDestroyBonusCount > 0 {
				cmd.UpgradeDestroyBonusContainer.ContainerState = record.ContainerState
				placement, ok := placeUpgradeDestroyBonus(
					items,
					int64(cmd.UpgradeDestroyBonusItemID),
					int64(cmd.UpgradeDestroyBonusCount),
					cmd.UpgradeDestroyBonusIdentity,
					cmd.UpgradeDestroyBonusContainer,
					upgradeDestroyBonusPlacementMode(),
				)
				if ok {
					result.DestroyBonusSlot = placement.Slot
					result.DestroyBonusSlots = placement.Slots
					result.DestroyBonusMerged = placement.Merged
					result.DestroyBonusCreated = placement.Created
					result.DestroyBonusPlacedCount = placement.Placed
					result.DestroyBonusItemID = int32(cmd.UpgradeDestroyBonusItemID)
					result.DestroyBonusCount = int32(cmd.UpgradeDestroyBonusCount)
				}
			}
		case 2: // subtract the PVF penalty value, clamped at zero
			resultCode = upgradeResultCodeDowngrade
			newLevel = byte(max(0, int(oldLevel)-max(0, cmd.UpgradePenaltyValue)))
			target = cloneStack(target)
			setUpgradeLevel(&target, newLevel)
			items[targetKey] = target
		default: // 0/1: fail, no change
			resultCode = upgradeResultCodeFailNoChange
		}
	}

	if materialOwner != upgradeMaterialNone {
		material = cloneStack(material)
		material.Count -= requiredMaterialCount
		result.MaterialRemainingStackCount = material.Count
		result.MaterialUpdated = true
		if material.Count <= 0 {
			result.MaterialRemainingStackCount = 0
			result.MaterialUpdatedStack = dnfrepo.ItemStack{}
			switch materialOwner {
			case upgradeMaterialMain:
				delete(items, materialKey)
			case upgradeMaterialAccount:
				delete(accountMaterial.Slots, materialKey)
			}
		} else {
			updateStackRawAmount(&material)
			result.MaterialUpdatedStack = material
			switch materialOwner {
			case upgradeMaterialMain:
				items[materialKey] = material
			case upgradeMaterialAccount:
				accountMaterial.Slots[materialKey] = material
			}
		}
		if materialOwner == upgradeMaterialAccount {
			accountMaterial.UpdatedAt = time.Now()
			if err := o.accountRepo.Save(ctx, accountMaterial); err != nil {
				return UpgradeResult{}, err
			}
		}
	}
	if conversionCount > 0 {
		// Modify the same inventory snapshot that carries the equipment mutation;
		// the account material, wallet and this snapshot share the existing UoW.
		stack := cloneStack(items[conversionKey])
		if stack.Count < conversionCount {
			return UpgradeResult{}, fmt.Errorf("reserved conversion material changed before debit")
		}
		stack.Count -= conversionCount
		if stack.Count == 0 {
			delete(items, conversionKey)
		} else {
			updateStackRawAmount(&stack)
			items[conversionKey] = stack
		}
		result.ConversionMaterialUpdated = true
		result.ConversionMaterialSlot = cmd.UpgradeNPCMaterialSlot
		result.ConversionMaterialRemainingCount = stack.Count
		// 乔纳森普通强化用转换材料支付时，PVF 周任务 28 跟踪实际扣除的
		// 材料身份和数量。失败但仍扣料同样计入；未能进入扣料块的拒绝请求不会到这里。
		if cmd.Mode == "reinforce" && cmd.UpgradeNPCPresent && cmd.UpgradeNPCID == 476 {
			character = dnfrepo.CloneCharacter(character)
			dnfrepo.AddBattlePassCounter(&character, 28, conversionItemID, conversionCount, time.Now())
		}
	}
	character = dnfrepo.CloneCharacter(character)
	counterKind := uint32(16)
	if cmd.Mode == "amplify" {
		counterKind = 38
	}
	dnfrepo.AddBattlePassCounter(&character, counterKind, -1, 1, time.Now())
	if upgradeSuccess {
		if cmd.Mode == "amplify" && newLevel == 7 {
			dnfrepo.AddBattlePassCounter(&character, 40, 7, 1, time.Now())
		}
		if cmd.Mode != "amplify" && newLevel == 10 {
			dnfrepo.AddBattlePassCounter(&character, 39, 10, 1, time.Now())
		}
	}
	if materialOwner != upgradeMaterialNone && material.ItemID == dnfrepo.ColorlessCubeItemID {
		if err := dnfrepo.RecordCharacterColorless(ctx, o.characters, character, requiredMaterialCount, "upgrade", time.Now()); err != nil {
			return UpgradeResult{}, err
		}
	}
	if goldCost == 0 {
		character.UpdatedAt = time.Now()
		if err := dnfrepo.SaveCharacterFields(ctx, o.characters, character, dnfrepo.CharacterFieldStats); err != nil {
			return UpgradeResult{}, err
		}
	}
	if goldCost > 0 {
		character.Stats["gold"] -= goldCost
		character.UpdatedAt = time.Now()
		if err := dnfrepo.SaveCharacterFields(ctx, o.characters, character, dnfrepo.CharacterFieldStats); err != nil {
			return UpgradeResult{}, err
		}
		metric := dnfrepo.ActivityGoldReinforce
		if cmd.Mode == "amplify" {
			metric = dnfrepo.ActivityGoldAmplify
		}
		if err := dnfrepo.RecordCharacterGold(ctx, o.characters, character, metric, goldCost, character.UpdatedAt); err != nil {
			return UpgradeResult{}, err
		}
		result.GoldCost = goldCost
		result.UpdatedGold = character.Stats["gold"]
	}

	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, dnfrepo.InventoryFieldSlots); err != nil {
		return UpgradeResult{}, err
	}
	result.Success = true
	result.ErrorCode = 0
	result.NewLevel = newLevel
	result.ResultCode = resultCode
	result.UpgradeSucceeded = upgradeSuccess
	if updatedTarget, ok := items[targetKey]; ok {
		result.TargetUpdatedStack = updatedTarget
	} else {
		result.TargetUpdatedStack = dnfrepo.ItemStack{}
	}
	result.MainRefresh = cloneItemMap(record.Slots)
	result.Changed = true
	return result, nil
}

// Enchant applies one monster card carried by a bead stackable to one main
// inventory equipment entry or one list-7 creature. The durable write surface
// matches the current 86JP reference: entry +0x0E i32 card item id and +0x12
// u8 upgrade count; list-7 creatures additionally update their typed PetEntry
// in the same character-pet transaction. The server never resolves the card's
// stat values because the client renders them from its own card PVF.
func (o *Owner) Enchant(ctx context.Context, cmd Command, resolver alignedcmd.EnchantBeadResolver) (EnchantResult, error) {
	base := EnchantResult{
		ErrorCode:       enchantErrorInvalidBead,
		TargetListType:  cmd.TargetListType,
		TargetSlotIndex: cmd.TargetSlotIndex,
		BeadSlotIndex:   cmd.BeadSlotIndex,
	}
	if o == nil || o.repo == nil {
		return EnchantResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return EnchantResult{}, ErrCharacterRequired
	}
	if resolver == nil {
		return EnchantResult{}, ErrEnchantResolverRequired
	}
	// 穿戴中的宠物（list 3 槽 26）同样是合法目标：操作者现场报障"宠物要脱下才能打宝珠"，
	// 客户端给的就是 (3,26)。这条路径只写 PetEntry + 穿戴行，不经 list 7 行。
	wornPetTarget := cmd.TargetListType == listTypeEquipment && cmd.TargetSlotIndex == currentPetWornEquipmentSlot
	wornEquipmentTarget := cmd.TargetListType == listTypeEquipment && cmd.TargetSlotIndex >= 12 && cmd.TargetSlotIndex <= 25
	if cmd.BeadListType != listTypeMain ||
		(cmd.TargetListType != listTypeMain && cmd.TargetListType != listTypePet && !wornPetTarget && !wornEquipmentTarget) {
		base.ErrorCode = enchantErrorUnsupported
		return base, nil
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	base.CharacterID = characterID
	if (cmd.TargetListType == listTypePet || wornPetTarget) && !o.inPetTransaction {
		if o.petItems == nil || o.pets == nil {
			return EnchantResult{}, ErrPetInventoryOwnerRequired
		}
		var result EnchantResult
		err := o.petItems.WithinCharacterPets(ctx, characterID, func(inventory dnfrepo.InventoryRepository, equipment dnfrepo.EquipmentRepository, pets dnfrepo.PetRepository) error {
			txOwner := *o
			txOwner.repo = inventory
			txOwner.pets = pets
			txOwner.equipment = equipment
			txOwner.inItemTransaction = true
			txOwner.inPetTransaction = true
			if _, err := creaturestate.ReconcileInventory(ctx, characterID, inventory, equipment, pets); err != nil {
				return err
			}
			var err error
			result, err = txOwner.Enchant(ctx, cmd, resolver)
			return err
		})
		if err != nil {
			return EnchantResult{}, err
		}
		if result.CharacterID == "" {
			result = base
		}
		return result, nil
	}
	if (cmd.TargetListType == listTypeMain || wornEquipmentTarget) && !o.inItemTransaction {
		var result EnchantResult
		err := o.withinEnchantAssetTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.Enchant(ctx, cmd, resolver)
			return err
		})
		if err != nil {
			return EnchantResult{}, err
		}
		if result.CharacterID == "" {
			result = base
		}
		return result, nil
	}

	record, ok, err := o.repo.Load(ctx, characterID)
	if err != nil {
		return EnchantResult{}, err
	}
	if !ok {
		return EnchantResult{}, ErrInventoryNotFound
	}
	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}

	result := base
	items := record.Slots
	beadKey := slotKey(listTypeMain, cmd.BeadSlotIndex)
	bead, ok := items[beadKey]
	if !ok || bead.Count <= 0 {
		return result, nil
	}
	result.BeadItemID = bead.ItemID
	if cmd.TargetListType == cmd.BeadListType && cmd.TargetSlotIndex == cmd.BeadSlotIndex {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}
	targetKey := slotKey(cmd.TargetListType, cmd.TargetSlotIndex)
	var target dnfrepo.ItemStack
	var wornEquipment dnfrepo.EquipmentRecord
	var wornEntry dnfrepo.EquipmentEntry
	wornKey := ""
	targetFound := false
	if wornPetTarget {
		// 穿戴中的宠物不在背包里：目标行从装备表槽 26 读。
		wornEquipment, wornEntry, targetFound, err = o.currentWornPetEquipment(ctx, characterID)
		if err != nil {
			return EnchantResult{}, err
		}
		if targetFound {
			target = stackFromWornPetEntry(wornEntry)
		}
	} else if wornEquipmentTarget {
		if o.equipment == nil {
			return EnchantResult{}, ErrForgingEquipmentOwnerUnavailable
		}
		wornEquipment, targetFound, err = o.equipment.Load(ctx, characterID)
		if err != nil {
			return EnchantResult{}, err
		}
		if targetFound && wornEquipment.CharacterID == characterID {
			wornEquipment = dnfrepo.CloneEquipment(wornEquipment)
			wornKey, wornEntry, targetFound = wornEnchantEntry(wornEquipment, cmd.TargetSlotIndex)
			if targetFound {
				target = forgingStackFromEquipmentEntry(wornEntry)
			}
		} else {
			targetFound = false
		}
	} else {
		target, targetFound = items[targetKey]
		if targetFound && target.Count <= 0 {
			targetFound = false
		}
	}
	if !targetFound || target.ItemID <= 0 {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}
	result.TargetItemID = target.ItemID
	if wornEquipmentTarget && (target.Count != 1 || isEquipmentLocked(target) || (!target.ExpireAt.IsZero() && !time.Now().Before(target.ExpireAt))) {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}

	resolution, err := resolver(bead.ItemID, target.ItemID)
	if err != nil {
		return EnchantResult{}, err
	}
	randomTitle := resolution.RandomTitleEnchantConfigID != 0 || resolution.RandomTitleEnchantRowID != 0
	if randomTitle && (resolution.RandomTitleEnchantConfigID == 0 || resolution.RandomTitleEnchantRowID == 0 || resolution.CardItemID != 0 || cmd.TargetListType != listTypeMain || !strings.EqualFold(strings.TrimSpace(resolution.TargetEquipmentType), "[title name]") || len(resolution.TargetWhitelist) == 0) {
		return result, nil
	}
	if !randomTitle && resolution.CardItemID <= 0 {
		return result, nil
	}
	result.CardItemID = resolution.CardItemID
	if !strings.EqualFold(strings.TrimSpace(resolution.TargetKind), "equipment") {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}
	if len(resolution.TargetWhitelist) > 0 && !int64SliceContains(resolution.TargetWhitelist, target.ItemID) {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}
	// **部位限制**（op272）：宝珠卡片的部位表 [string data] 必须包含目标装备的
	// [equipment type]。运行时 PVF 全量取证：宠物宝珠的卡片部位表只有 `[creature]`
	// （77/1808），装备宝珠是 `[weapon]` / `[amulet] [wrist] [ring]` /
	// `[waist] [shoulder] [shoes]` / `[title name]` …，**没有任何一张卡片同时列出
	// `[creature]` 与装备部位** ⇒ 同一颗宝珠不可能既打宠物又打装备。
	// 任一侧缺部位证据（部位表空 / 目标没有 [equipment type]）一律拒绝，不猜。
	if rejection := currentEnchantPartRejection(resolution); rejection != "" {
		result.ErrorCode = enchantErrorInvalidTarget
		result.PartRejection = rejection
		result.BeadParts = append([]string(nil), resolution.AllowedEquipmentTypes...)
		result.TargetPart = resolution.TargetEquipmentType
		return result, nil
	}
	if wornEquipmentTarget && !wornEnchantSlotMatches(cmd.TargetSlotIndex, resolution.TargetEquipmentType) {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}
	var petRecord dnfrepo.PetRecord
	var petEntryKey string
	var petEntry dnfrepo.PetEntry
	if cmd.TargetListType == listTypePet || wornPetTarget {
		if !wornPetTarget && (cmd.TargetSlotIndex < 0 || cmd.TargetSlotIndex > 139) {
			result.ErrorCode = enchantErrorInvalidTarget
			return result, nil
		}
		if wornPetTarget && (cmd.TargetSlotIndex != currentPetWornEquipmentSlot) {
			result.ErrorCode = enchantErrorInvalidTarget
			return result, nil
		}
		if !strings.EqualFold(strings.Trim(strings.TrimSpace(resolution.TargetEquipmentType), "[]"), "creature") {
			// 宠物坐标里只能打宠物本体；这里给日志一个独立的部位原因，
			// 免得和"部位表不含目标部位"混在一起。
			result.ErrorCode = enchantErrorInvalidTarget
			result.PartRejection = enchantPartRejectionPetLane
			result.BeadParts = append([]string(nil), resolution.AllowedEquipmentTypes...)
			result.TargetPart = resolution.TargetEquipmentType
			return result, nil
		}
		if o.pets == nil {
			return EnchantResult{}, ErrPetInventoryOwnerRequired
		}
		var found bool
		petRecord, found, err = o.pets.Load(ctx, characterID)
		if err != nil {
			return EnchantResult{}, err
		}
		if !found {
			result.ErrorCode = enchantErrorInvalidTarget
			return result, nil
		}
		petRecord = dnfrepo.ClonePet(petRecord)
		petEntryKey, petEntry, found = enchantPetEntryForTargetAt(
			petRecord, target, cmd.TargetListType, cmd.TargetSlotIndex, wornPetTarget)
		if !found {
			result.ErrorCode = enchantErrorInvalidTarget
			return result, nil
		}
	}
	upgradeCount := enchantUpgradeCountOf(bead)
	if len(resolution.UpgradeCounts) > 0 {
		if !int64SliceContains(resolution.UpgradeCounts, int64(upgradeCount)) {
			result.ErrorCode = enchantErrorUnsupported
			return result, nil
		}
	} else if upgradeCount != 0 {
		result.ErrorCode = enchantErrorUnsupported
		return result, nil
	}

	if randomTitle && (target.Count != 1 || isEquipmentLocked(target) || isEquipmentLocked(bead) || (!target.ExpireAt.IsZero() && !time.Now().Before(target.ExpireAt)) || (!bead.ExpireAt.IsZero() && !time.Now().Before(bead.ExpireAt))) {
		result.ErrorCode = enchantErrorInvalidTarget
		return result, nil
	}
	target = cloneStack(target)
	if randomTitle {
		setRandomTitleEnchantFields(&target, resolution.RandomTitleEnchantConfigID, resolution.RandomTitleEnchantRowID)
	} else {
		setEnchantFields(&target, resolution.CardItemID, upgradeCount)
		if cmd.TargetListType == listTypePet {
			// Unequipping a creature copies its pet-specific aliases into the bag
			// row. Equip reads those aliases before the generic fields, so a later
			// bead must replace them too; otherwise A survives a B enchant and
			// re-equipping restores A while the typed PetEntry already contains B.
			target.Extra["pet_enchant_card_item_id"] = strconv.FormatInt(resolution.CardItemID, 10)
			target.Extra["pet_enchant_upgrade_count"] = strconv.Itoa(int(upgradeCount))
		}
	}
	if wornPetTarget {
		// 穿戴中的宠物：更新装备表槽 26 那一行（Extra + raw），并把结果作为
		// "穿戴行刷新"交给上层，客户端不需要重登就能看到宝珠。
		wornEntry = setWornPetEntryEnchantFields(wornEntry, target)
		if wornEquipment.Entries == nil {
			wornEquipment.Entries = make(map[string]dnfrepo.EquipmentEntry, 1)
		}
		wornEquipment.CharacterID = characterID
		wornEquipment.Entries[strconv.Itoa(int(currentPetWornEquipmentSlot))] = wornEntry
		result.WornPetTarget = true
		// setEnchantFields only knows the 0x77 inventory layout. A worn creature
		// uses the 43-byte layout, so its raw row (and raw_entry_hex cache) still
		// contains the previous card after a second replacement. Build the
		// immediate op14 result from the entry that was just written; otherwise
		// an A->B replacement can answer with A while both durable stores contain B.
		result.WornPetUpdatedStack = cloneStack(stackFromWornPetEntry(wornEntry))
	} else if wornEquipmentTarget {
		wornEntry = setWornEquipmentEnchantFields(wornEntry, resolution.CardItemID, upgradeCount)
		wornEquipment.Entries[wornKey] = wornEntry
		result.WornEquipmentTarget = true
		result.TargetUpdatedStack = forgingStackFromEquipmentEntry(wornEntry)
	} else {
		items[targetKey] = target
		result.TargetUpdatedStack = cloneStack(target)
	}
	if cmd.TargetListType == listTypePet || wornPetTarget {
		setPetEntryEnchantFields(&petEntry, resolution.CardItemID, upgradeCount)
		petRecord.Entries[petEntryKey] = petEntry
	}

	bead = cloneStack(bead)
	bead.Count--
	result.BeadRemainingCount = bead.Count
	if bead.Count <= 0 {
		delete(items, beadKey)
		result.BeadRemainingCount = 0
		result.BeadUpdatedStack = dnfrepo.ItemStack{ItemID: -1}
	} else {
		updateStackRawAmount(&bead)
		items[beadKey] = bead
		result.BeadUpdatedStack = cloneStack(bead)
	}

	now := time.Now()
	record.UpdatedAt = now
	if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, dnfrepo.InventoryFieldSlots); err != nil {
		return EnchantResult{}, err
	}
	if cmd.TargetListType == listTypePet || wornPetTarget {
		petRecord.CharacterID = characterID
		petRecord.UpdatedAt = now
		if err := dnfrepo.SavePetFields(ctx, o.pets, petRecord, dnfrepo.PetFieldEntries); err != nil {
			return EnchantResult{}, err
		}
	}
	if wornPetTarget || wornEquipmentTarget {
		if o.equipment == nil {
			return EnchantResult{}, ErrPetInventoryOwnerRequired
		}
		wornEquipment.UpdatedAt = now
		if err := dnfrepo.SaveEquipmentFields(ctx, o.equipment, wornEquipment, dnfrepo.EquipmentFieldEntries); err != nil {
			return EnchantResult{}, err
		}
	}
	result.Success = true
	result.ErrorCode = 0
	if !wornPetTarget && cmd.TargetListType != listTypePet {
		if err := o.recordBattlePassOperation(ctx, characterID, 27, now); err != nil {
			return EnchantResult{}, err
		}
	}
	result.EnchantUpgradeCount = upgradeCount
	result.MainRefresh = cloneItemMap(record.Slots)
	result.Changed = true
	return result, nil
}

// currentWornPetEquipment 读出穿戴中的宠物装备行（槽 26）。
// 宠物被打宝珠时客户端给的坐标是 list 3 / 槽 26，目标行只在装备表里。
func (o *Owner) currentWornPetEquipment(ctx context.Context, characterID string) (dnfrepo.EquipmentRecord, dnfrepo.EquipmentEntry, bool, error) {
	if o == nil || o.equipment == nil {
		return dnfrepo.EquipmentRecord{}, dnfrepo.EquipmentEntry{}, false, nil
	}
	record, found, err := o.equipment.Load(ctx, characterID)
	if err != nil {
		return dnfrepo.EquipmentRecord{}, dnfrepo.EquipmentEntry{}, false, err
	}
	if !found {
		return dnfrepo.EquipmentRecord{}, dnfrepo.EquipmentEntry{}, false, nil
	}
	if entry, ok := record.Entries[strconv.Itoa(int(currentPetWornEquipmentSlot))]; ok && entry.ItemID > 0 {
		return record, entry, true, nil
	}
	for _, entry := range record.Entries {
		if entry.SlotIndex == currentPetWornEquipmentSlot && entry.ItemID > 0 {
			return record, entry, true, nil
		}
	}
	return record, dnfrepo.EquipmentEntry{}, false, nil
}

// stackFromWornPetEntry 把穿戴中的宠物行投影成堆栈：附魔与宠物序列号都在 Extra
// 与 raw 里（raw 0x10:0x14 = 附魔卡 id、0x14 = 强化数），与 equip 包同一布局。
func stackFromWornPetEntry(entry dnfrepo.EquipmentEntry) dnfrepo.ItemStack {
	extra := make(map[string]string, len(entry.Extra)+2)
	for key, value := range entry.Extra {
		extra[key] = value
	}
	extra["equipment_slot"] = strconv.Itoa(int(entry.SlotIndex))
	stack := dnfrepo.ItemStack{
		ItemID:   entry.ItemID,
		Count:    1,
		Bind:     entry.Bind,
		ExpireAt: entry.ExpireAt,
		RawEntry: append([]byte(nil), entry.RawEntry...),
		Extra:    extra,
	}
	// Both the 43-byte worn summary and a current 0x77 row repeat the creature
	// serial at +24. A short/legacy row without that field falls back to Extra.
	serial := int64(0)
	if len(stack.RawEntry) >= 28 {
		serial = int64(binary.LittleEndian.Uint32(stack.RawEntry[24:28]))
	}
	if serial == 0 {
		serial = firstExtraInt(extra, 0,
			"creature_serial_or_handle", "creature_key", "creature_serial", "pet_serial", "serial", "handle")
	}
	if serial > 0 {
		// A list-3 creature row stores its instance/handle at +0x06, not the
		// generic stack count. writeCommonItemListEntry reads that field through
		// amount_or_count; leaving Count==1 makes the same-template op14 look
		// like a different creature and can leave the old enchant in the client
		// object cache. This marker is response-only: setWornPetEntryEnchantFields
		// does not copy it into EquipmentEntry and Count remains 1.
		extra["amount_or_count"] = strconv.FormatInt(serial, 10)
	}
	if len(stack.RawEntry) >= 0x15 {
		if card := binary.LittleEndian.Uint32(stack.RawEntry[0x10:0x14]); card > 0 {
			value := strconv.FormatUint(uint64(card), 10)
			if strings.TrimSpace(extra["enchant_card_id"]) == "" {
				extra["enchant_card_id"] = value
			}
			if strings.TrimSpace(extra["pet_enchant_card_item_id"]) == "" {
				extra["pet_enchant_card_item_id"] = value
			}
			if strings.TrimSpace(extra["value_a"]) == "" {
				extra["value_a"] = value
			}
		}
	}
	return stack
}

// setWornPetEntryEnchantFields 把附魔写进穿戴中的宠物行（Extra 与 raw 同步，
// 含 raw_entry_hex 缓存，避免上行快照读到旧字节）。
func setWornPetEntryEnchantFields(entry dnfrepo.EquipmentEntry, stack dnfrepo.ItemStack) dnfrepo.EquipmentEntry {
	if entry.Extra == nil {
		entry.Extra = make(map[string]string, 8)
	}
	card := firstExtraInt(stack.Extra, 0, "enchant_card_id", "pet_enchant_card_item_id", "value_a")
	upgrade := firstExtraInt(stack.Extra, 0, "enchant_upgrade_count", "pet_enchant_upgrade_count", "byte_12")
	entry.Extra["value_a"] = strconv.FormatInt(card, 10)
	entry.Extra["enchant_card_id"] = strconv.FormatInt(card, 10)
	entry.Extra["pet_enchant_card_item_id"] = strconv.FormatInt(card, 10)
	entry.Extra["enchant_upgrade_count"] = strconv.FormatInt(upgrade, 10)
	entry.Extra["pet_enchant_upgrade_count"] = strconv.FormatInt(upgrade, 10)
	entry.Extra["byte_12"] = strconv.FormatInt(upgrade, 10)
	if len(entry.RawEntry) >= 0x15 {
		raw := append([]byte(nil), entry.RawEntry...)
		binary.LittleEndian.PutUint32(raw[0x10:0x14], uint32(card))
		raw[0x14] = byte(upgrade)
		entry.RawEntry = raw
		entry.Extra["raw_entry_hex"] = hex.EncodeToString(raw)
	}
	return entry
}

// enchantPetEntryForTargetAt 按 (serial, item) 找到宠物条目；优先要坐标一致的那条，
// 找不到再退回"唯一同 serial+item"的那条——穿戴中宠物的 PetEntry 坐标是 (3,26)，
// 而宠物栏里的是 (7,slot)，两侧都要能用。
func enchantPetEntryForTargetAt(
	record dnfrepo.PetRecord,
	target dnfrepo.ItemStack,
	listType byte,
	slot int16,
	wornPetTarget bool,
) (string, dnfrepo.PetEntry, bool) {
	serial := firstExtraInt(target.Extra, 0,
		"creature_serial_or_handle", "creature_key", "creature_serial", "pet_serial", "serial", "handle", "instance_value", "item_uid")
	if serial <= 0 || serial > math.MaxUint32 {
		return "", dnfrepo.PetEntry{}, false
	}
	wantList, wantSlot := listType, slot
	if wornPetTarget {
		wantList, wantSlot = listTypeEquipment, currentPetWornEquipmentSlot
	}
	var fallbackKey string
	var fallbackEntry dnfrepo.PetEntry
	fallbackFound := false
	for key, entry := range record.Entries {
		entrySerial := uint64(entry.CreatureKey)
		if entrySerial == 0 {
			parsed, err := strconv.ParseUint(strings.TrimSpace(entry.PetKey), 0, 32)
			if err != nil || parsed == 0 {
				parsed, err = strconv.ParseUint(strings.TrimSpace(key), 0, 32)
			}
			if err == nil {
				entrySerial = parsed
			}
		}
		if entrySerial != uint64(serial) || entry.ItemID != target.ItemID {
			continue
		}
		if entry.SourceListType == wantList && entry.SourceSlotIndex == wantSlot {
			return key, entry, true
		}
		if !fallbackFound {
			fallbackKey, fallbackEntry, fallbackFound = key, entry, true
		}
	}
	if fallbackFound {
		return fallbackKey, fallbackEntry, true
	}
	return "", dnfrepo.PetEntry{}, false
}

func enchantPetEntryForTarget(record dnfrepo.PetRecord, target dnfrepo.ItemStack, slot int16) (string, dnfrepo.PetEntry, bool) {
	return enchantPetEntryForTargetAt(record, target, listTypePet, slot, false)
}

func setPetEntryEnchantFields(entry *dnfrepo.PetEntry, cardItemID int64, upgradeCount byte) {
	if entry == nil {
		return
	}
	if entry.Extra == nil {
		entry.Extra = make(map[string]string, 6)
	}
	entry.Extra["value_a"] = strconv.FormatInt(cardItemID, 10)
	entry.Extra["enchant_card_id"] = strconv.FormatInt(cardItemID, 10)
	entry.Extra["pet_enchant_card_item_id"] = strconv.FormatInt(cardItemID, 10)
	entry.Extra["byte_12"] = strconv.Itoa(int(upgradeCount))
	entry.Extra["enchant_upgrade_count"] = strconv.Itoa(int(upgradeCount))
	entry.Extra["pet_enchant_upgrade_count"] = strconv.Itoa(int(upgradeCount))
	if len(entry.RawEntry) == currentItemListEntrySize {
		entry.RawEntry = append([]byte(nil), entry.RawEntry...)
		binary.LittleEndian.PutUint32(entry.RawEntry[0x0E:0x12], uint32(cardItemID))
		entry.RawEntry[0x12] = upgradeCount
	}
}

// enchantUpgradeCountOf reads the bead's own dynamic upgrade count, which is
// carried in the same common-entry +0x12 byte that receives it on the target.
func enchantUpgradeCountOf(stack dnfrepo.ItemStack) byte {
	if value := firstExtraInt(stack.Extra, 0, "byte_12", "value_12", "enchant_upgrade_count"); value != 0 {
		return byte(value)
	}
	if len(stack.RawEntry) > 0x12 {
		return stack.RawEntry[0x12]
	}
	return 0
}

// setEnchantFields writes the enchant card id (+0x0E i32) and upgrade count
// (+0x12 u8) through the Extra/RawEntry dual-write contract used by the
// current-EXE 0x77 item entry serializer.
func setEnchantFields(stack *dnfrepo.ItemStack, cardItemID int64, upgradeCount byte) {
	if stack == nil {
		return
	}
	restoreEnchantRawCache(stack)
	if stack.Extra == nil {
		stack.Extra = make(map[string]string, 4)
	}
	delete(stack.Extra, "random_title_enchant_config_id")
	delete(stack.Extra, "random_title_enchant_row_id")
	stack.Extra["value_a"] = strconv.FormatInt(cardItemID, 10)
	stack.Extra["enchant_card_id"] = strconv.FormatInt(cardItemID, 10)
	stack.Extra["byte_12"] = strconv.Itoa(int(upgradeCount))
	stack.Extra["enchant_upgrade_count"] = strconv.Itoa(int(upgradeCount))
	if len(stack.RawEntry) == currentItemListEntrySize {
		stack.RawEntry = append([]byte(nil), stack.RawEntry...)
		value := uint32(cardItemID)
		stack.RawEntry[0x0E] = byte(value)
		stack.RawEntry[0x0F] = byte(value >> 8)
		stack.RawEntry[0x10] = byte(value >> 16)
		stack.RawEntry[0x11] = byte(value >> 24)
		stack.RawEntry[0x12] = upgradeCount
		clear(stack.RawEntry[0x61:0x65])
		stack.Extra["raw_entry_hex"] = hex.EncodeToString(stack.RawEntry)
	}
}

func int64SliceContains(values []int64, needle int64) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func stringSliceContainsFold(values []string, needle string) bool {
	trimmed := strings.TrimSpace(needle)
	if trimmed == "" {
		return false
	}
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), trimmed) {
			return true
		}
	}
	return false
}

// currentEnchantPartRejection 实现 op272 的**部位限制**，返回空串表示放行。
//
// 判据全部来自运行时 PVF 原文（不是本工程的发明）：
//   - 宝珠 = `[stackable type] [enchant waste]` 的堆叠品，通过 `[monster card id]`
//     指向一张怪物卡片；宠物宝珠另外用 `[bead limited usable item]` 限定具体宠物
//     （判据见 Enchant 里的 TargetWhitelist 分支）；
//   - 卡片的 `[string data]` 第一项是图标，其余是**可附魔部位表**；
//   - 目标装备自己的 `[equipment type]` 必须在这张表里。
//
// 缺证据 = 拒绝：部位表为空、目标没有部位、解析器没给出目标部位，一律按
// bead_part_unresolved 拒绝——绝不允许"没有限制就随便打"。
func currentEnchantPartRejection(resolution alignedcmd.EnchantBeadResolution) string {
	if strings.TrimSpace(resolution.TargetEquipmentType) == "" {
		return enchantPartRejectionUnresolved
	}
	if len(resolution.AllowedEquipmentTypes) == 0 {
		return enchantPartRejectionUnresolved
	}
	if !stringSliceContainsFold(resolution.AllowedEquipmentTypes, resolution.TargetEquipmentType) {
		return enchantPartRejectionMismatch
	}
	return ""
}

// UseStackable consumes one repository-backed item through the current op44
// contract. Most items remain PVF-proven [waste]; [random reward item] uses
// the same ACK and refresh path after its runtime-PVF outcome is committed.
// When premiumResolver proves the item is a premiumlist_new.etc contract item
// ([etc] family, never [waste]), the use activates the account-level premium
// contract instead of the waste path, inside one rental-asset transaction
// (item decrement + account premium upsert).
func (o *Owner) UseStackable(ctx context.Context, cmd Command, premiumResolver alignedcmd.PremiumContractResolver, randomRewardResolvers ...alignedcmd.RandomRewardItemResolver) (UseStackableResult, error) {
	if o == nil || o.repo == nil {
		return UseStackableResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return UseStackableResult{}, ErrCharacterRequired
	}
	if err := checkUseStackableListType(cmd.SourceListType); err != nil {
		return UseStackableResult{}, err
	}
	// op251（共享特效道具）的请求体里没有实例值，客户端自己也不带；这条路径靠
	// (list, slot) + itemCode 与库里的源行逐字段核对来保证身份（见 useRandomRewardItem
	// 的 item/count 校验），所以只对 op44 保持"必须有实例值"的既有契约。
	if (cmd.SourceInstanceValue == 0 && cmd.Operation != "use_shared_effect_item") || cmd.ItemTemplateID <= 0 || cmd.ReservedValue != 0 {
		return UseStackableResult{}, fmt.Errorf(
			"%w: instance=0x%08X item=%d reserved=0x%08X",
			ErrUseStackableContractRequired,
			uint32(cmd.SourceInstanceValue),
			cmd.ItemTemplateID,
			cmd.ReservedValue,
		)
	}

	if result, handled, err := o.tryTownPotion002(ctx, cmd); handled {
		return result, err
	}
	if premiumResolver != nil {
		resolution, err := premiumResolver(int64(cmd.ItemTemplateID))
		if err != nil {
			return UseStackableResult{}, fmt.Errorf(
				"%w: item=%d: %v",
				ErrPremiumContractResolveFailed,
				cmd.ItemTemplateID,
				err,
			)
		}
		if resolution.PremiumType > 0 {
			return o.usePremiumContract(ctx, cmd, resolution)
		}
	}
	if len(randomRewardResolvers) > 0 && randomRewardResolvers[0] != nil {
		resolution, err := randomRewardResolvers[0](int64(cmd.ItemTemplateID))
		if err != nil {
			return UseStackableResult{}, fmt.Errorf("%w: item=%d: %v", ErrRandomRewardResolveFailed, cmd.ItemTemplateID, err)
		}
		if resolution.SourceItemID != 0 {
			return o.useRandomRewardItem(ctx, cmd, resolution)
		}
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	if !o.inItemTransaction {
		if cmd.ItemUsageResolver != nil {
			definition, err := cmd.ItemUsageResolver(int64(cmd.ItemTemplateID))
			if err != nil {
				return UseStackableResult{}, err
			}
			cmd.UseItemUsage = definition
		}
		var result UseStackableResult
		wrap := o.withinInventoryTransaction
		// 经验 / 成功率 buff 药水要同时改"背包（扣药水）"与"角色（记 buff）"，
		// 所以这一族走角色资产事务：药水被扣掉与 buff 被记上要么一起成立、
		// 要么一起不成立。其它消耗品保持既有事务口径（逐字节不变）。
		if cmd.UseItemUsage != nil || cmd.UseExperienceBuff != nil || cmd.UseUpgradeBuff != nil {
			wrap = o.withinCharacterAssetTransaction
		}
		err := wrap(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.UseStackable(ctx, cmd, premiumResolver)
			return err
		})
		return result, err
	}

	record, ok, err := o.repo.Load(ctx, characterID)
	if err != nil {
		return UseStackableResult{}, err
	}
	if !ok {
		return UseStackableResult{}, ErrInventoryNotFound
	}
	record = dnfrepo.CloneInventory(record)
	if record.Slots == nil {
		return UseStackableResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	key := slotKey(cmd.SourceListType, cmd.SourceSlotIndex)
	stack, ok := record.Slots[key]
	if !ok || stack.Count <= 0 {
		return UseStackableResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	if stack.ItemID != int64(cmd.ItemTemplateID) {
		return UseStackableResult{}, fmt.Errorf(
			"%w: list=%d slot=%d want=%d got=%d",
			ErrItemMismatch,
			cmd.SourceListType,
			cmd.SourceSlotIndex,
			cmd.ItemTemplateID,
			stack.ItemID,
		)
	}
	provenance, ok := stackableUseProvenanceDetail(stack, cmd.StackableUseProvenanceResolver)
	if !ok {
		return UseStackableResult{}, fmt.Errorf(
			"%w: list=%d slot=%d item=%d",
			ErrUseStackableContractRequired,
			cmd.SourceListType,
			cmd.SourceSlotIndex,
			stack.ItemID,
		)
	}
	pvfPath := provenance.pvfPath
	stackableType := provenance.stackableType
	if err := o.recordItemUse(ctx, cmd, characterID, stack.ItemID); err != nil {
		return UseStackableResult{}, err
	}
	if cmd.UseExperienceBuff != nil {
		if err := o.recordExperiencePotion(ctx, cmd, characterID, stack); err != nil {
			return UseStackableResult{}, err
		}
	}
	reviveCoinConsumable := dnfrevivecoin.IsConsumable(stack)

	// `[unlimited waste]` 族与风振修炼道场战斗消耗品只回与 `[waste]` 同形的成功 ACK，
	// **不扣数、不写库**：随后那条 op14 行刷新读到的仍是原数量。
	unlimitedUse := stackableTypeSkipsSourceConsumption(stackableType)
	trainingRoomPreserved := !unlimitedUse && trainingRoomSkipsSourceConsumption(cmd, stack, provenance, reviveCoinConsumable)
	skipSourceConsumption := unlimitedUse || trainingRoomPreserved
	previousCount := stack.Count
	remaining := stack.Count
	if !skipSourceConsumption {
		remaining = stack.Count - 1
		if remaining == 0 {
			delete(record.Slots, key)
		} else {
			stack = cloneStack(stack)
			stack.Count = remaining
			record.Slots[key] = stack
		}
	}
	var reviveCoinWalletTotal int64
	if reviveCoinConsumable {
		reviveCoinWalletTotal, err = dnfrevivecoin.Grant(
			&record,
			1,
			"current_exe_op44_coin_general",
		)
		if err != nil {
			return UseStackableResult{}, err
		}
	}
	// 没有任何落库内容时不做无意义的写（"用而不耗"这一档就是这种情况）。
	if !skipSourceConsumption || reviveCoinConsumable {
		record.UpdatedAt = time.Now()
		if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, dnfrepo.InventoryFieldSlots); err != nil {
			return UseStackableResult{}, err
		}
	}
	// 成功率 buff 药水：把 buff 记进同一条角色记录的 Stats（同一个事务里落库）。
	// 读不到角色行时**不静默**：整笔失败，药水不会被白扣。见 upgrade_rate_buff.go。
	var buffUntil int64
	var buffBonus int
	if cmd.UseUpgradeBuff != nil {
		if o.characters == nil {
			return UseStackableResult{}, fmt.Errorf(
				"%w: character=%s buff=%s", ErrWalletTxnRequired, characterID, cmd.UseUpgradeBuff.Mode)
		}
		character, found, err := o.characters.Load(ctx, characterID)
		if err != nil {
			return UseStackableResult{}, err
		}
		if !found {
			return UseStackableResult{}, fmt.Errorf("%w: character=%s", ErrWalletTxnRequired, characterID)
		}
		character = dnfrepo.CloneCharacter(character)
		now := cmd.ItemUsageNow
		if now.IsZero() {
			now = time.Now()
		}
		until, bonus, recorded := recordUpgradeRateBuff(&character, *cmd.UseUpgradeBuff, stack.ItemID, now)
		if recorded {
			character.UpdatedAt = time.Now()
			if err := dnfrepo.SaveCharacterFields(ctx, o.characters, character, dnfrepo.CharacterFieldStats); err != nil {
				return UseStackableResult{}, err
			}
			buffUntil, buffBonus = until, bonus
		}
	}
	return UseStackableResult{
		CharacterID:             characterID,
		AccountID:               cmd.AccountID,
		ListType:                cmd.SourceListType,
		SlotIndex:               cmd.SourceSlotIndex,
		InstanceValue:           cmd.SourceInstanceValue,
		ItemID:                  stack.ItemID,
		RemainingCount:          remaining,
		PreviousCount:           previousCount,
		Changed:                 !skipSourceConsumption,
		ItemUsageChanged:        cmd.UseItemUsage != nil,
		ExperienceBuffChanged:   cmd.UseExperienceBuff != nil,
		UnlimitedUse:            unlimitedUse,
		TrainingRoomPreserved:   trainingRoomPreserved,
		PVFPath:                 pvfPath,
		StackableType:           stackableType,
		ReviveCoinWalletUpdated: reviveCoinConsumable,
		ReviveCoinWalletTotal:   reviveCoinWalletTotal,
		UpgradeRateBuffMode:     upgradeRateBuffModeOf(cmd.UseUpgradeBuff),
		UpgradeRateBuffBonus:    buffBonus,
		UpgradeRateBuffUntil:    buffUntil,
		UpgradeRateBuffItemID:   stack.ItemID,
	}, nil
}

// upgradeRateBuffModeOf 返回这次记账的模式（nil = 不是 buff 药水 = 空串）。
func upgradeRateBuffModeOf(resolution *alignedcmd.UpgradeRateBuffResolution) string {
	if resolution == nil {
		return ""
	}
	return resolution.Mode
}

func (o *Owner) useRandomRewardItem(ctx context.Context, cmd Command, resolution alignedcmd.RandomRewardItemResolution) (UseStackableResult, error) {
	if resolution.SourceItemID != int64(cmd.ItemTemplateID) || strings.TrimSpace(resolution.SourcePVFPath) == "" ||
		!strings.EqualFold(strings.Trim(resolution.StackableType, "` []"), "random reward item") || len(resolution.Outcomes) == 0 {
		return UseStackableResult{}, fmt.Errorf("%w: item=%d", ErrRandomRewardContractRequired, cmd.ItemTemplateID)
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	if !o.inItemTransaction {
		var result UseStackableResult
		err := o.withinInventoryTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.useRandomRewardItem(ctx, cmd, resolution)
			return err
		})
		return result, err
	}
	record, ok, err := o.loadInventoryWithContainerState(ctx, characterID)
	if err != nil {
		return UseStackableResult{}, err
	}
	if !ok {
		return UseStackableResult{}, ErrInventoryNotFound
	}
	record = dnfrepo.CloneInventory(record)
	key := slotKey(cmd.SourceListType, cmd.SourceSlotIndex)
	source, ok := record.Slots[key]
	if !ok || source.Count <= 0 {
		return UseStackableResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	if source.ItemID != int64(cmd.ItemTemplateID) {
		return UseStackableResult{}, fmt.Errorf("%w: list=%d slot=%d want=%d got=%d", ErrItemMismatch, cmd.SourceListType, cmd.SourceSlotIndex, cmd.ItemTemplateID, source.ItemID)
	}
	outcome, err := chooseRandomRewardItemOutcome(resolution.Outcomes)
	if err != nil {
		return UseStackableResult{}, err
	}
	remaining := source.Count - 1
	if remaining == 0 {
		delete(record.Slots, key)
	} else {
		source = cloneStack(source)
		source.Count = remaining
		updateStackRawAmount(&source)
		record.Slots[key] = source
	}
	result := UseStackableResult{
		CharacterID:             characterID,
		AccountID:               cmd.AccountID,
		ListType:                cmd.SourceListType,
		SlotIndex:               cmd.SourceSlotIndex,
		InstanceValue:           cmd.SourceInstanceValue,
		ItemID:                  int64(cmd.ItemTemplateID),
		RemainingCount:          remaining,
		PreviousCount:           remaining + 1,
		Changed:                 true,
		PVFPath:                 resolution.SourcePVFPath,
		StackableType:           resolution.StackableType,
		HasRandomRewardEffect:   true,
		RandomRewardEffectIndex: outcome.EffectIndex,
	}
	if outcome.Reward.ItemID > 0 {
		slots, err := grantRandomRewardItem(record.Slots, outcome.Reward, 1, record.ContainerState)
		if err != nil {
			return UseStackableResult{}, err
		}
		result.RandomRewardItemID = outcome.Reward.ItemID
		result.RandomRewardSlots = slots
		result.RandomRewardListType = outcome.Reward.TargetListType
	}
	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, dnfrepo.InventoryFieldSlots); err != nil {
		return UseStackableResult{}, err
	}
	return result, nil
}

func chooseRandomRewardItemOutcome(outcomes []alignedcmd.RandomRewardItemOutcome) (alignedcmd.RandomRewardItemOutcome, error) {
	var total int64
	for _, outcome := range outcomes {
		if outcome.Weight <= 0 {
			continue
		}
		if total > int64(^uint64(0)>>1)-outcome.Weight {
			return alignedcmd.RandomRewardItemOutcome{}, ErrRandomRewardContractRequired
		}
		total += outcome.Weight
	}
	if total <= 0 {
		return alignedcmd.RandomRewardItemOutcome{}, ErrRandomRewardContractRequired
	}
	roll := rand.Int63n(total)
	for _, outcome := range outcomes {
		if outcome.Weight <= 0 {
			continue
		}
		if roll < outcome.Weight {
			return outcome, nil
		}
		roll -= outcome.Weight
	}
	return alignedcmd.RandomRewardItemOutcome{}, ErrRandomRewardContractRequired
}

// grantRandomRewardItem places one random-reward (op44/op251 box) outcome into the
// reward's own container: existing same-identity stacks first, then free slots
// inside the PVF slot range.  Stack limit 0 = unlimited.
//
// 宠物饲料/更名卡这类 [feed]/[creature] 消耗品的 PVF 目标容器是 list 7 的
// 189..238（resolveCurrentMagicBoxRewardItem 按 stackable type 给出）。旧代码
// 硬要求 `reward.TargetListType == listTypeMain`，于是"开出宠物饲料"的盒子整个
// 使用请求以 ErrRandomRewardContractRequired 失败（玩家看到用了没反应）。
func grantRandomRewardItem(items map[string]dnfrepo.ItemStack, reward alignedcmd.MagicBoxRewardItem, count int64, states ...*dnfrepo.CharacterContainerState) ([]int16, error) {
	var state *dnfrepo.CharacterContainerState
	if len(states) > 0 {
		state = states[0]
	}
	if count <= 0 {
		return nil, nil
	}
	targetListType := reward.TargetListType
	if reward.ItemID <= 0 || reward.Kind != "stackable" ||
		(targetListType != listTypeMain && targetListType != listTypePet) ||
		reward.SlotStart < 0 || reward.SlotEnd < reward.SlotStart {
		return nil, fmt.Errorf("%w: item=%d kind=%q target_list=%d slots=%d..%d", ErrRandomRewardContractRequired, reward.ItemID, reward.Kind, reward.TargetListType, reward.SlotStart, reward.SlotEnd)
	}
	remaining := count
	changed := make([]int16, 0, 2)
	markChanged := func(slot int16) {
		for _, previous := range changed {
			if previous == slot {
				return
			}
		}
		changed = append(changed, slot)
	}
	// 这一批奖励的身份投影：只带会改变道具语义的键，交给
	// dnfrepo.CanMergeItemStack 做"缺省即兼容"的比较，发放来源之类的记账键不参与。
	incoming := randomRewardGrantIdentity(reward)
	for slot := reward.SlotStart; slot <= reward.SlotEnd && remaining > 0; slot++ {
		if !dnfplacement.SlotOpen(reward.TargetListType, slot, state) {
			continue
		}
		key := slotKey(targetListType, slot)
		stack, found := items[key]
		if !found || stack.ItemID != reward.ItemID || stack.Count <= 0 || reward.StackLimit == 1 ||
			!randomRewardExpirationMatches(stack, reward.ExpireAt) || !dnfrepo.CanMergeItemStack(stack, incoming) {
			continue
		}
		capacity := remaining
		if reward.StackLimit > 0 {
			capacity = reward.StackLimit - stack.Count
		}
		if capacity <= 0 {
			continue
		}
		add := remaining
		if add > capacity {
			add = capacity
		}
		stack = cloneStack(stack)
		stack.Count += add
		updateStackRawAmount(&stack)
		items[key] = stack
		remaining -= add
		markChanged(slot)
	}
	for slot := reward.SlotStart; slot <= reward.SlotEnd && remaining > 0; slot++ {
		if !dnfplacement.SlotOpen(reward.TargetListType, slot, state) {
			continue
		}
		key := slotKey(targetListType, slot)
		if _, occupied := items[key]; occupied {
			continue
		}
		insert := remaining
		if reward.StackLimit > 0 && insert > reward.StackLimit {
			insert = reward.StackLimit
		}
		stack := dnfrepo.ItemStack{
			ItemID:   reward.ItemID,
			Count:    insert,
			ExpireAt: reward.ExpireAt,
			Extra: map[string]string{
				"item_kind": "stackable",
				"pvf_path":  reward.PVFPath,
			},
		}
		if !reward.ExpireAt.IsZero() && reward.ExpireAt.Unix() > 0 {
			expire := strconv.FormatInt(reward.ExpireAt.Unix(), 10)
			stack.Extra["expire_time"] = expire
			stack.Extra["expire_unix"] = expire
		}
		if reward.UsablePeriodDays > 0 {
			stack.Extra["usable_period_days"] = strconv.FormatInt(reward.UsablePeriodDays, 10)
			stack.Extra["expiration_source"] = "runtime_pvf_usable_period_grant"
		}
		updateStackRawAmount(&stack)
		items[key] = stack
		remaining -= insert
		markChanged(slot)
	}
	if remaining > 0 {
		return nil, fmt.Errorf("%w: item=%d list=%d remaining=%d", ErrRandomRewardInventoryFull, reward.ItemID, targetListType, remaining)
	}
	return changed, nil
}

// randomRewardGrantIdentity 是随机奖励这一批发放的身份投影（item_kind / pvf_path /
// expire_time），用途与 currentPetConsumableGrantIdentity 相同：让合并判定只看身份。
func randomRewardGrantIdentity(reward alignedcmd.MagicBoxRewardItem) dnfrepo.ItemStack {
	extra := map[string]string{"item_kind": "stackable"}
	if pvfPath := strings.TrimSpace(reward.PVFPath); pvfPath != "" {
		extra["pvf_path"] = pvfPath
	}
	if !reward.ExpireAt.IsZero() && reward.ExpireAt.Unix() > 0 {
		expire := strconv.FormatInt(reward.ExpireAt.Unix(), 10)
		extra["expire_time"] = expire
		extra["expire_unix"] = expire
	}
	return dnfrepo.ItemStack{ItemID: reward.ItemID, ExpireAt: reward.ExpireAt, Extra: extra}
}

func randomRewardExpirationMatches(stack dnfrepo.ItemStack, expiration time.Time) bool {
	want := int64(0)
	if !expiration.IsZero() && expiration.Unix() > 0 {
		want = expiration.Unix()
	}
	got := int64(0)
	for _, key := range []string{"expire_time", "expire_unix"} {
		value, err := strconv.ParseInt(strings.TrimSpace(stack.Extra[key]), 10, 64)
		if err == nil && value > 0 {
			got = value
			break
		}
	}
	if got == 0 && !stack.ExpireAt.IsZero() && stack.ExpireAt.Unix() > 0 {
		got = stack.ExpireAt.Unix()
	}
	return got == want
}

// usePremiumContract activates one premiumlist_new.etc contract item: consume
// exactly one stack item and upsert the account-level premium expiry in the
// same rental-asset transaction, so a failure can never lose the item without
// the contract or grant the contract without the item. The resolver output is
// the only authority for type/duration; request and inventory-Extra metadata
// are never trusted.
func (o *Owner) usePremiumContract(ctx context.Context, cmd Command, resolution alignedcmd.PremiumContractResolution) (UseStackableResult, error) {
	if o.rentalAssets == nil {
		return UseStackableResult{}, ErrOwnerUnavailable
	}
	accountID := strings.TrimSpace(cmd.AccountID)
	if accountID == "" {
		return UseStackableResult{}, ErrAccountRequired
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	var result UseStackableResult
	err := o.rentalAssets.WithinRentalAssets(ctx, accountID, characterID, func(accounts dnfrepo.AccountRepository, _ dnfrepo.CharacterRepository, inventoryRepo dnfrepo.InventoryRepository, _ dnfrepo.EquipmentRepository) error {
		record, ok, err := inventoryRepo.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInventoryNotFound
		}
		record = dnfrepo.CloneInventory(record)
		if record.Slots == nil {
			return fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
		}
		key := slotKey(cmd.SourceListType, cmd.SourceSlotIndex)
		stack, ok := record.Slots[key]
		if !ok || stack.Count <= 0 {
			return fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
		}
		if stack.ItemID != int64(cmd.ItemTemplateID) {
			return fmt.Errorf(
				"%w: list=%d slot=%d want=%d got=%d",
				ErrItemMismatch,
				cmd.SourceListType,
				cmd.SourceSlotIndex,
				cmd.ItemTemplateID,
				stack.ItemID,
			)
		}

		account, found, err := accounts.Load(ctx, accountID)
		if err != nil {
			return err
		}
		if !found {
			return ErrAccountNotFound
		}
		account = dnfrepo.CloneAccount(account)

		remaining := stack.Count - 1
		if remaining == 0 {
			delete(record.Slots, key)
		} else {
			stack = cloneStack(stack)
			stack.Count = remaining
			record.Slots[key] = stack
		}
		now := time.Now()
		record.UpdatedAt = now
		if err := dnfrepo.SaveInventoryFields(ctx, inventoryRepo, record, dnfrepo.InventoryFieldSlots); err != nil {
			return err
		}

		premium.Upsert(&account, resolution.PremiumType, resolution.DurationSeconds, 1, now)
		account.UpdatedAt = now
		if err := accounts.Save(ctx, account); err != nil {
			return err
		}

		result = UseStackableResult{
			CharacterID:             characterID,
			AccountID:               accountID,
			ListType:                cmd.SourceListType,
			SlotIndex:               cmd.SourceSlotIndex,
			InstanceValue:           cmd.SourceInstanceValue,
			ItemID:                  stack.ItemID,
			RemainingCount:          remaining,
			PreviousCount:           remaining + 1,
			Changed:                 true,
			PremiumActivated:        true,
			PremiumType:             resolution.PremiumType,
			PremiumRemainingSeconds: premium.ExpireAt(account, resolution.PremiumType) - now.Unix(),
		}
		return nil
	})
	return result, err
}

func newUpgradeResult(cmd Command, errorCode byte) UpgradeResult {
	return UpgradeResult{
		Mode:                    cmd.Mode,
		ErrorCode:               errorCode,
		TargetSlotIndex:         cmd.TargetSlotIndex,
		TargetItemTemplateID:    cmd.TargetItemTemplateID,
		MaterialSlotIndex:       cmd.MaterialSlotIndex,
		OptionalTicketSlotIndex: cmd.OptionalTicketSlot,
	}
}

func isUpgradeableEquipmentStack(stack dnfrepo.ItemStack) bool {
	if stack.ItemID <= 0 || stack.Count <= 0 {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(stack.Extra["item_kind"]))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(stack.Extra["kind"]))
	}
	switch kind {
	case "equipment":
		return true
	case "", "unknown":
		return stack.Count == 1
	default:
		return false
	}
}

func upgradeDurabilityOK(stack dnfrepo.ItemStack) bool {
	if stack.Extra == nil {
		return true
	}
	maxRaw := strings.TrimSpace(stack.Extra["max_durability"])
	if maxRaw == "" {
		return true
	}
	maxValue, err := strconv.ParseInt(maxRaw, 0, 64)
	if err != nil || maxValue < 0 {
		return false
	}
	currentRaw := strings.TrimSpace(stack.Extra["durability"])
	if currentRaw == "" {
		return maxValue == 0
	}
	current, err := strconv.ParseInt(currentRaw, 0, 64)
	if err != nil || current < 0 {
		return false
	}
	return current == maxValue
}

func upgradeCommandRequiresAccountMaterial(cmd Command) bool {
	itemID, _, ok := upgradeMaterialRequirement(cmd)
	if !ok {
		return dnfrepo.IsAccountSharedInventorySlot(listTypeMain, cmd.MaterialSlotIndex)
	}
	_, accountOwned := upgradeAccountSharedMaterialSlot(itemID)
	return accountOwned
}

func upgradeMaterialRequirement(cmd Command) (int64, int64, bool) {
	itemID := int64(cmd.UpgradeMaterialItemID)
	count := int64(cmd.UpgradeMaterialCount)
	if itemID <= 0 || count <= 0 {
		return 0, 0, false
	}
	return itemID, count, true
}

func upgradeAccountSharedMaterialSlot(itemID int64) (int16, bool) {
	switch itemID {
	case 3033:
		return 354, true
	case 3034:
		return 355, true
	case 3035:
		return 356, true
	case 3036:
		return 357, true
	case 3037:
		return 358, true
	case 3262:
		return 359, true
	case 10100115:
		return 360, true
	case 10100116:
		return 361, true
	case 10099773:
		return 362, true
	case 10099774:
		return 363, true
	case 10099775:
		return 364, true
	case 10158124:
		return 365, true
	default:
		return 0, false
	}
}

// firstEmptyUpgradeSlot finds the first empty main-inventory slot for destroy
// bonus item placement (searches quickbar 60..69 first, then general 9..59).
func firstEmptyUpgradeSlot(items map[string]dnfrepo.ItemStack) int16 {
	for slot := int16(60); slot <= 69; slot++ {
		if _, ok := items[slotKey(listTypeMain, slot)]; !ok {
			return slot
		}
	}
	for slot := int16(9); slot <= 59; slot++ {
		if _, ok := items[slotKey(listTypeMain, slot)]; !ok {
			return slot
		}
	}
	return -1
}

func upgradeGoldCostOf(stack dnfrepo.ItemStack, mode string, oldLevel byte) int64 {
	mode = strings.ToLower(strings.TrimSpace(mode))
	levelKey := fmt.Sprintf("%s_upgrade_gold_%d", mode, oldLevel)
	return firstExtraInt(
		stack.Extra,
		0,
		levelKey,
		mode+"_upgrade_gold",
		mode+"_gold_cost",
		"upgrade_gold_"+strconv.Itoa(int(oldLevel)),
		"upgrade_gold",
		"upgrade_gold_cost",
		"gold_cost",
	)
}

// UpgradeLevelOfStack 返回道具堆叠当前的强化/增幅等级（0..31），供外部只读投影复用。
func UpgradeLevelOfStack(stack dnfrepo.ItemStack) byte {
	return upgradeLevelOf(stack)
}

func upgradeLevelOf(stack dnfrepo.ItemStack) byte {
	packed := packedUpgradeAttrOf(stack)
	if packed != 0 {
		return packed & 0x1F
	}
	if value := firstExtraInt(stack.Extra, 0, "reinforce", "upgrade_level", "enchant_upgrade", "enchant_upgrade_count"); value != 0 {
		return byte(value) & 0x1F
	}
	if len(stack.RawEntry) > 0x0A {
		return stack.RawEntry[0x0A] & 0x1F
	}
	return 0
}

func packedUpgradeAttrOf(stack dnfrepo.ItemStack) byte {
	if stack.Extra != nil {
		if value := firstExtraInt(stack.Extra, 0, "ext_data0", "ext0", "packed_flag_byte", "packed_flag", "packed"); value != 0 {
			return byte(value)
		}
	}
	if len(stack.RawEntry) > 0x0A {
		return stack.RawEntry[0x0A]
	}
	return 0
}

func setUpgradeLevel(stack *dnfrepo.ItemStack, level byte) {
	if stack == nil {
		return
	}
	if stack.Extra == nil {
		stack.Extra = make(map[string]string, 4)
	}
	packed := (packedUpgradeAttrOf(*stack) & 0xE0) | (level & 0x1F)
	stack.Extra["ext_data0"] = strconv.Itoa(int(packed))
	stack.Extra["packed_flag_byte"] = strconv.Itoa(int(packed))
	stack.Extra["reinforce"] = strconv.Itoa(int(level))
	stack.Extra["upgrade_level"] = strconv.Itoa(int(level))
	if len(stack.RawEntry) == currentItemListEntrySize {
		stack.RawEntry = append([]byte(nil), stack.RawEntry...)
		stack.RawEntry[0x0A] = packed
	}
}

func updateStackRawAmount(stack *dnfrepo.ItemStack) {
	if stack == nil {
		return
	}
	value := uint32(clampInt32(stack.Count))
	if len(stack.RawEntry) == currentItemListEntrySize {
		stack.RawEntry = append([]byte(nil), stack.RawEntry...)
		binary.LittleEndian.PutUint32(stack.RawEntry[0x06:0x0A], value)
	}
	if len(stack.Extra) == 0 {
		return
	}
	extra := make(map[string]string, len(stack.Extra))
	for key, raw := range stack.Extra {
		extra[key] = raw
	}
	changed := false
	for _, key := range []string{"amount_or_count", "amount", "count", "stack", "quantity"} {
		if _, exists := extra[key]; !exists {
			continue
		}
		extra[key] = strconv.FormatUint(uint64(value), 10)
		changed = true
	}
	if changed {
		stack.Extra = extra
	}
}

// AmplifyTypeOfStack uses the same instance aliases and wire fallbacks as upgrades.
func AmplifyTypeOfStack(stack dnfrepo.ItemStack) byte {
	kind, _ := upgradeAmplifyState(stack)
	return kind
}

func upgradeAmplifyState(stack dnfrepo.ItemStack) (byte, int64) {
	ampType := byte(firstExtraInt(stack.Extra, 0, "amplify_type", "amplification_type", "amplify_attr", "amplification_attr", "byte_13", "value_13", "value_c"))
	ampValue := firstExtraInt(stack.Extra, 0, "amplify_value", "amplification_value", "amplify_bonus", "amplification_bonus", "marker_16", "marker16", "value_d")
	if ampType == 0 && len(stack.RawEntry) > 0x13 {
		ampType = stack.RawEntry[0x13]
	}
	if ampValue == 0 && len(stack.RawEntry) > 0x15 {
		ampValue = int64(stack.RawEntry[0x14]) | int64(stack.RawEntry[0x15])<<8
	}
	prefix := fixedExtraBytes(stack.Extra, 8, "prefix_data_0e", "prefix0e", "raw_data_0e")
	if ampType == 0 && len(prefix) >= 6 {
		ampType = prefix[5]
	}
	if ampValue == 0 && len(prefix) >= 8 {
		ampValue = int64(prefix[6]) | int64(prefix[7])<<8
	}
	return ampType, ampValue
}

func pvfProvenWasteStack(stack dnfrepo.ItemStack) (string, string, bool) {
	if stack.Extra == nil || !strings.EqualFold(strings.TrimSpace(stack.Extra["item_kind"]), "stackable") {
		return "", "", false
	}
	pvfPath := strings.TrimSpace(stack.Extra["pvf_path"])
	stackableType := strings.TrimSpace(strings.ReplaceAll(stack.Extra["stackable_type"], "`", ""))
	if pvfPath == "" || !stackableTypeIsPVFProvenUseConsumable(stackableType) {
		return "", "", false
	}
	return pvfPath, stackableType, true
}

type deleteMutation struct {
	listType  byte
	slotIndex int16
	itemID    int32
	count     int64
}

func deleteMutations(cmd Command) []deleteMutation {
	if len(cmd.DeleteEntries) == 0 {
		return []deleteMutation{{
			listType:  cmd.SourceListType,
			slotIndex: cmd.SourceSlotIndex,
			itemID:    cmd.ItemTemplateID,
			count:     int64(cmd.Count),
		}}
	}
	out := make([]deleteMutation, 0, len(cmd.DeleteEntries))
	for _, entry := range cmd.DeleteEntries {
		out = append(out, deleteMutation{
			listType:  cmd.SourceListType,
			slotIndex: entry.SlotIndex,
			itemID:    entry.ItemID,
			count:     int64(entry.DeleteCount),
		})
	}
	return out
}

func checkDeleteListType(listType byte) error {
	if listType == listTypeEquipment {
		return fmt.Errorf("%w: %d", ErrDeleteRequiresEquipmentOwner, listType)
	}
	if listType == listTypePet {
		return nil
	}
	return checkInventoryRemovalListType(listType)
}

func checkInventoryRemovalListType(listType byte) error {
	switch listType {
	case listTypePet:
		return fmt.Errorf("%w: %d", ErrPetInventoryOwnerRequired, listType)
	case listTypeMain, listTypePersonalCargo, listTypeAvatar:
		return nil
	default:
		return fmt.Errorf("%w: %d", ErrUnsupportedList, listType)
	}
}

func checkMoveListType(listType byte) error {
	switch listType {
	case listTypeEquipment:
		return fmt.Errorf("%w: %d", ErrMoveRequiresEquipmentOwner, listType)
	case listTypeMain, listTypePersonalCargo, listTypeAvatar, listTypePet, listTypeGuildMedal:
		// list 38（公会勋章容器）在 wire 上与主背包/装扮栏一样是**普通物品容器**
		// （同一角色记录里的 (list, slot) 行），不是穿戴端点：勋章的穿戴端点是
		// list 3 的 actor 槽 32，走装备 owner。此前这里不接受 38，于是
		// 「把背包里的勋章/守护珠拖进勋章栏」被直接判成 ErrUnsupportedList，
		// 客户端表现就是"拖拽无反应"（现场报障 2026-09-26）。
		//
		// 槽位合法性由 guildMedalInventorySlotContains 单独判定（见 Move），
		// 因为 38 是 0..48 勋章页 + 49..97 守护珠页拼成的 98 格容器。
		return nil
	default:
		return fmt.Errorf("%w: %d", ErrUnsupportedList, listType)
	}
}

// guildMedalContainerSlotStart/End 是 wire list 38 的物理格范围：0..48 是勋章页、
// 49..97 是守护珠页（当前 NoPack sub_E9AC00/sub_E9AC30 把它拆成两个 49 格页，
// A21 `ItemSlotBoundService.GetGuildMedalOpenRange` 同样是 0..97）。
const (
	guildMedalContainerSlotStart int16 = 0
	guildMedalContainerSlotEnd   int16 = 97
)

func guildMedalContainerSlotContains(slot int16) bool {
	return slot >= guildMedalContainerSlotStart && slot <= guildMedalContainerSlotEnd
}

func isMainItemQuickSlot(listType byte, slot int16) bool {
	return listType == listTypeMain && slot >= 3 && slot <= 8
}

func checkSortListType(listType byte) error {
	switch listType {
	case listTypeEquipment:
		return fmt.Errorf("%w: %d", ErrSortRequiresEquipmentOwner, listType)
	case listTypeAccountCargo:
		return fmt.Errorf("%w: %d", ErrSortAccountCargoUnsupported, listType)
	case listTypePet:
		return fmt.Errorf("%w: %d", ErrPetInventoryOwnerRequired, listType)
	case listTypeMain, listTypePersonalCargo, listTypeAvatar:
		return nil
	default:
		return fmt.Errorf("%w: %d", ErrUnsupportedList, listType)
	}
}

func checkRepairListType(listType byte) error {
	switch listType {
	case listTypeEquipment:
		return fmt.Errorf("%w: %d", ErrRepairRequiresEquipmentOwner, listType)
	case listTypeMain, listTypePersonalCargo:
		return nil
	default:
		return fmt.Errorf("%w: %d", ErrUnsupportedList, listType)
	}
}

func checkUseStackableListType(listType byte) error {
	if listType == listTypeMain {
		return nil
	}
	return fmt.Errorf("%w: %d", ErrUnsupportedList, listType)
}

func sortSegment(listType byte, category byte) (int16, int16, bool) {
	switch listType {
	case listTypeMain:
		switch category {
		case 1:
			return 9, 64, true
		case 2:
			return 65, 120, true
		case 3:
			return 121, 176, true
		case 4:
			return 177, 232, true
		case 10:
			return 233, 288, true
		default:
			return 0, 0, false
		}
	case listTypePet:
		switch category {
		case 5:
			return 0, 139, true
		case 6:
			return 140, 188, true
		case 7:
			// Current NoPack sub_232A9F0 accepts list-7 pet-consumable
			// slots 189 through 238 inclusive.
			return 189, 238, true
		default:
			return 0, 0, false
		}
	case listTypeAvatar:
		if category == 8 {
			return 0, 209, true
		}
	case listTypePersonalCargo:
		if category == 11 {
			return 0, 151, true
		}
	}
	return 0, 0, false
}

type sortCandidate struct {
	slot  int16
	kind  string
	stack dnfrepo.ItemStack
}

// sortCandidates 收集可参与整理的物品，并把被位置锁占用的槽位单独返回。
// DOC-067：锁定物品留在原槽（不是候选），它的槽位也不能被别的物品占用；
// 这两条合起来就是 A21 InventorySortService 的 lockedSlots / targetSlots 行为。
func sortCandidates(items map[string]dnfrepo.ItemStack, listType byte, start int16, end int16) ([]sortCandidate, map[int16]bool) {
	out := make([]sortCandidate, 0)
	locked := make(map[int16]bool)
	for key, stack := range items {
		keyListType, slot, ok := parseSlotKey(key)
		if !ok || keyListType != listType || slot < start || slot > end {
			continue
		}
		if IsSortLocked(stack) && SortLockCanApply(listType, slot) {
			locked[slot] = true
			continue
		}
		out = append(out, sortCandidate{
			slot:  slot,
			kind:  sortItemKind(stack),
			stack: stack,
		})
	}
	return out, locked
}

// sortTargetSlots 返回 [start,end] 里未被位置锁占用的槽位（升序）。
func sortTargetSlots(start, end int16, locked map[int16]bool) []int16 {
	targets := make([]int16, 0, int(end-start)+1)
	for slot := start; slot <= end; slot++ {
		if locked[slot] {
			continue
		}
		targets = append(targets, slot)
	}
	return targets
}

func parseSlotKey(key string) (byte, int16, bool) {
	listRaw, slotRaw, ok := strings.Cut(key, ":")
	if !ok {
		return 0, 0, false
	}
	listValue, err := strconv.ParseInt(strings.TrimSpace(listRaw), 10, 16)
	if err != nil || listValue < 0 || listValue > 255 {
		return 0, 0, false
	}
	slotValue, err := strconv.ParseInt(strings.TrimSpace(slotRaw), 10, 16)
	if err != nil {
		return 0, 0, false
	}
	return byte(listValue), int16(slotValue), true
}

func sortItemKind(stack dnfrepo.ItemStack) string {
	if stack.Extra == nil {
		return "unknown"
	}
	raw := strings.TrimSpace(stack.Extra["item_kind"])
	if raw == "" {
		raw = strings.TrimSpace(stack.Extra["kind"])
	}
	if raw == "" {
		return "unknown"
	}
	return strings.ToLower(raw)
}

func itemMapForList(record *dnfrepo.InventoryRecord, listType byte) (map[string]dnfrepo.ItemStack, dnfrepo.InventoryField) {
	if listType == listTypePersonalCargo {
		return record.Warehouse, dnfrepo.InventoryFieldWarehouse
	}
	return record.Slots, dnfrepo.InventoryFieldSlots
}

func slotKey(listType byte, slotIndex int16) string {
	return fmt.Sprintf("%d:%d", listType, slotIndex)
}

func normalizeDeleteCount(stackCount int64, requested int64) int64 {
	if stackCount <= 0 {
		return 0
	}
	if requested <= 0 || requested >= stackCount {
		return stackCount
	}
	return requested
}

func normalizeMoveCount(stack dnfrepo.ItemStack, requested int64) int64 {
	if stack.Count <= 0 {
		return 0
	}
	if !isStackable(stack) {
		return stack.Count
	}
	if requested <= 0 || requested >= stack.Count {
		return stack.Count
	}
	return requested
}

func canSplitStack(stack dnfrepo.ItemStack, moveCount int64) bool {
	return isStackable(stack) && moveCount > 0 && moveCount < stack.Count
}

func canStack(source dnfrepo.ItemStack, destination dnfrepo.ItemStack, moveCount int64) bool {
	if !dnfrepo.MonsterCardUpgradeIdentityCompatible(source, destination) {
		return false
	}
	if !dnfrepo.ItemStackRestrictionIdentityCompatible(source, destination) {
		return false
	}
	if moveCount <= 0 || source.Count < moveCount || destination.Count <= 0 {
		return false
	}
	if source.ItemID != destination.ItemID || source.Bind != destination.Bind || !source.ExpireAt.Equal(destination.ExpireAt) {
		return false
	}
	// P61/P68：仓库层已经在 repository.ItemStackIdentityExtraKeys 里声明了堆叠品身份键，
	// 但本判据历史上只比 item/bind/实例到期，外加下方的 StackContract（规范化 pvf_path +
	// item_kind + [stack limit]），从未比较 stackable_type / expire_time / expire_unix。
	// 账号金库因此会把同 item、身份却不同的两行并成一行。这里复用仓库层同一份"两边都写
	// 且不同才拒绝、缺省即兼容"的判据，不另立第二套口径；pvf_path / item_kind 跳过，因为
	// StackContract 已按规范化形式比较过（避免大小写与分隔符差异被当成身份冲突）。
	for _, key := range dnfrepo.ItemStackIdentityExtraKeys {
		if key == "pvf_path" || key == "item_kind" {
			continue
		}
		if !dnfrepo.ItemStackIdentityExtraCompatible(source.Extra, destination.Extra, key) {
			return false
		}
	}
	sourcePath, sourceLimit, sourceOK := pvfStackContract(source)
	destinationPath, destinationLimit, destinationOK := pvfStackContract(destination)
	if !sourceOK || !destinationOK || sourcePath != destinationPath {
		return false
	}
	// P61/P68: a sibling row whose writer never recorded [stack limit] is still
	// the same PVF contract as a row that did - the limit belongs to the item
	// document, and the bridge's projection already repairs the missing key from
	// the runtime PVF. Adopt the one recorded value instead of refusing to merge,
	// so depositing the same item into the account vault stacks. Two explicitly
	// recorded values that differ (including an explicit 0) still refuse.
	limit := sourceLimit
	switch {
	case !stackLimitRecorded(source) && stackLimitRecorded(destination):
		limit = destinationLimit
	case stackLimitRecorded(source) && !stackLimitRecorded(destination):
		limit = sourceLimit
	case sourceLimit != destinationLimit:
		return false
	}
	if limit == 0 {
		// Runtime PVF uses an omitted [stack limit] as an uncapped stackable,
		// not as evidence that the item cannot stack. The current client and
		// the 86JP reference keep these counts in a signed 32-bit value.
		return moveCount <= math.MaxInt32 && destination.Count <= math.MaxInt32-moveCount
	}
	return destination.Count <= limit-moveCount
}

// stackLimitRecorded reports whether the row itself carries a [stack limit]
// key. An absent key means the writer did not record it; an explicit "0" is a
// real uncapped record and is never reconciled with a different explicit value.
func stackLimitRecorded(stack dnfrepo.ItemStack) bool {
	return stack.Extra != nil && strings.TrimSpace(stack.Extra["stack_limit"]) != ""
}

// preserveMergedStackLimit retains the contract already accepted by canStack.
// Otherwise a missing-key destination loses an adopted cap after this merge,
// and the next missing-key sibling can treat the destination as uncapped.
// Copy Extra before writing: the original source/destination snapshots must
// remain unchanged for transaction rollback and caller-owned records.
func preserveMergedStackLimit(destination *dnfrepo.ItemStack, source dnfrepo.ItemStack) {
	if stackLimitRecorded(*destination) || !stackLimitRecorded(source) {
		return
	}
	extra := make(map[string]string, len(destination.Extra)+1)
	for key, value := range destination.Extra {
		extra[key] = value
	}
	extra["stack_limit"] = source.Extra["stack_limit"]
	destination.Extra = extra
}

func isStackable(stack dnfrepo.ItemStack) bool {
	_, _, ok := pvfStackContract(stack)
	return ok
}

// pvfStackContract 是仓库层唯一实现 dnfrepo.StackContract 的薄包装：
// 判据本体在 repository/item_stack_contract.go（交易收下道具也用同一份），
// 这里保留旧名以免动到 op19 三态判定的调用点。
func pvfStackContract(stack dnfrepo.ItemStack) (string, int64, bool) {
	return dnfrepo.StackContract(stack)
}

func findCompatibleStackSlot(
	items map[string]dnfrepo.ItemStack,
	listType byte,
	moving dnfrepo.ItemStack,
	moveCount int64,
	excludedSlots ...int16,
) (int16, dnfrepo.ItemStack, bool) {
	// Account cargo uses the same compatible-stack search as personal cargo.
	if listType != listTypeMain && listType != listTypeAvatar && listType != listTypePersonalCargo && listType != listTypeAccountCargo {
		return 0, dnfrepo.ItemStack{}, false
	}
	excluded := make(map[int16]struct{}, len(excludedSlots))
	for _, slot := range excludedSlots {
		excluded[slot] = struct{}{}
	}
	var selectedSlot int16
	var selected dnfrepo.ItemStack
	found := false
	for key, candidate := range items {
		keyListType, slot, ok := parseSlotKey(key)
		if !ok || keyListType != listType {
			continue
		}
		if _, skip := excluded[slot]; skip || dnfrepo.IsAccountSharedInventorySlot(listType, slot) {
			continue
		}
		if !canStack(moving, candidate, moveCount) {
			continue
		}
		if !found || slot < selectedSlot {
			selectedSlot = slot
			selected = candidate
			found = true
		}
	}
	return selectedSlot, selected, found
}

func (o *Owner) withMoveRefresh(
	ctx context.Context,
	cmd Command,
	result MoveResult,
	record *dnfrepo.InventoryRecord,
	listTypes ...byte,
) (MoveResult, error) {
	if record == nil {
		return result, nil
	}
	if result.Refresh == nil {
		result.Refresh = make(map[byte]map[string]dnfrepo.ItemStack, len(listTypes))
	}
	for _, listType := range listTypes {
		if listType != listTypeMain && listType != listTypeAvatar && listType != listTypePersonalCargo {
			continue
		}
		if _, exists := result.Refresh[listType]; exists {
			continue
		}
		items, _ := itemMapForList(record, listType)
		snapshot := cloneItemMap(items)
		if listType == listTypeMain {
			if o == nil || o.accountRepo == nil {
				return MoveResult{}, ErrAccountSharedOwnerUnavailable
			}
			accountID := strings.TrimSpace(cmd.AccountID)
			if accountID == "" {
				return MoveResult{}, ErrAccountRequired
			}
			account, _, err := o.accountRepo.Load(ctx, accountID)
			if err != nil {
				return MoveResult{}, err
			}
			merged := dnfrepo.MergeAccountSharedInventory(dnfrepo.InventoryRecord{Slots: snapshot}, account)
			snapshot = merged.Slots
		}
		result.Refresh[listType] = snapshot
		result.RefreshListTypes = append(result.RefreshListTypes, listType)
	}
	return result, nil
}

func isEquipmentLocked(stack dnfrepo.ItemStack) bool {
	return dnfitemlock.IsLocked(stack)
}

func cloneStack(stack dnfrepo.ItemStack) dnfrepo.ItemStack {
	stack.RawEntry = append([]byte(nil), stack.RawEntry...)
	if len(stack.Extra) == 0 {
		return stack
	}
	extra := make(map[string]string, len(stack.Extra))
	for key, value := range stack.Extra {
		extra[key] = value
	}
	stack.Extra = extra
	return stack
}

func cloneItemMap(items map[string]dnfrepo.ItemStack) map[string]dnfrepo.ItemStack {
	if len(items) == 0 {
		return map[string]dnfrepo.ItemStack{}
	}
	out := make(map[string]dnfrepo.ItemStack, len(items))
	for key, stack := range items {
		out[key] = cloneStack(stack)
	}
	return out
}

// saveMoveResult 是背包内移动（op19 的非穿戴端点分支）**唯一**的落库出口。
//
// keys 是本次移动真正改动的槽（见 move_write_keys.go）：srcField/dstField 决定要写哪些
// collection，keys 决定每个 collection 里写哪几格。落库口径由仓库层共用实现决定：
//
//	DNFBRIDGE_INVENTORY_SAVE_SCOPE=collection（默认）⇒ 今天的整容器重写，逐字节不变
//	DNFBRIDGE_INVENTORY_SAVE_SCOPE=slot ⇒ 只写 keys 里那 1-2 格；跨容器移动（主背包 ↔
//	                                      仓库）对 slots 与 warehouse **各写一次**
//
// keys 给不出来（nil 或某个 collection 没有 key）时由共用口径**回退整容器写并记一条
// 回退事件**，绝不静默不写；空 key 在仓储最底层是硬错误，所以"一条 SQL 都不发"
// 在结构上不可达。
func saveMoveResult(
	ctx context.Context,
	repo dnfrepo.InventoryRepository,
	record dnfrepo.InventoryRecord,
	srcField dnfrepo.InventoryField,
	dstField dnfrepo.InventoryField,
	keys *bagMoveWriteKeys,
	result MoveResult,
) (MoveResult, error) {
	fields := []dnfrepo.InventoryField{srcField}
	if dstField != srcField {
		fields = append(fields, dstField)
	}
	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveInventoryFieldsScoped(ctx, repo, record, fields, keys.deltaKeys()); err != nil {
		return MoveResult{}, err
	}
	result.Changed = true
	if keys != nil {
		for _, listKeys := range keys.keys {
			for _, key := range listKeys {
				list, slot, ok := parseSlotKey(key)
				if ok {
					result.ItemSlotRefreshes = append(result.ItemSlotRefreshes, alignedcmd.ItemSlotRefresh{ListType: list, SlotIndex: slot})
				}
			}
		}
		sort.Slice(result.ItemSlotRefreshes, func(i, j int) bool {
			left, right := result.ItemSlotRefreshes[i], result.ItemSlotRefreshes[j]
			if left.ListType != right.ListType {
				return left.ListType < right.ListType
			}
			return left.SlotIndex < right.SlotIndex
		})
	}
	return result, nil
}

func sellGoldOf(stack dnfrepo.ItemStack) (int64, error) {
	if stack.Extra == nil {
		return 0, ErrSellPriceMissing
	}
	raw, ok := stack.Extra["sell_gold"]
	if !ok {
		return 0, ErrSellPriceMissing
	}
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%w: %q", ErrSellPriceInvalid, raw)
	}
	return value, nil
}

func repairDurabilityOf(stack dnfrepo.ItemStack) (int64, int64, error) {
	if stack.Extra == nil {
		return 0, 0, ErrRepairDurabilityMissing
	}
	currentRaw := strings.TrimSpace(stack.Extra["durability"])
	maxRaw := strings.TrimSpace(stack.Extra["max_durability"])
	if currentRaw == "" || maxRaw == "" {
		return 0, 0, ErrRepairDurabilityMissing
	}
	current, err := strconv.ParseInt(currentRaw, 10, 64)
	if err != nil || current < 0 {
		return 0, 0, fmt.Errorf("%w: durability=%q", ErrRepairDurabilityInvalid, currentRaw)
	}
	maxValue, err := strconv.ParseInt(maxRaw, 10, 64)
	if err != nil || maxValue <= 0 || current > maxValue {
		return 0, 0, fmt.Errorf("%w: max_durability=%q durability=%q", ErrRepairDurabilityInvalid, maxRaw, currentRaw)
	}
	return current, maxValue, nil
}

// Upgrade-ticket (op50 ticket scene) client-visible error codes, matching the
// 86JP ItemUpgradeResult contract: 4 invalid target, 7 durability, 19
// forbidden/unsupported, 22 invalid material, 23 wrong mode, 95 max level,
// 174 amplify not identified, 213 item locked.
const (
	upgradeTicketErrorInvalidTarget        byte = 4
	upgradeTicketErrorDurability           byte = 7
	upgradeTicketErrorForbidden            byte = 19
	upgradeTicketErrorInvalidMaterial      byte = 22
	upgradeTicketErrorWrongMode            byte = 23
	upgradeTicketErrorMaxLevel             byte = 95
	upgradeTicketErrorAmplifyNotIdentified byte = 174
	upgradeTicketErrorLocked               byte = 213
	upgradeTicketResultCodeSuccess         byte = 0
	upgradeTicketResultCodeFailureRetain   byte = 1
)

// UpgradeTicketResult describes one op50 ticket-scene attempt. Success=true
// means the operation completed and the success-layout op50 ACK must be sent
// (ResultCode carries the roll outcome); TicketResolved=false means the
// material is not an upgrade ticket and the request stays on the pending
// normal-reinforcement path.
type UpgradeTicketResult struct {
	CharacterID                 string
	Success                     bool
	TicketResolved              bool
	ErrorCode                   byte
	Mode                        string
	TargetSlotIndex             int16
	MaterialSlotIndex           int16
	TicketItemID                int64
	OldLevel                    byte
	NewLevel                    byte
	ResultCode                  byte
	UpgradeSucceeded            bool
	MaterialRemainingStackCount int64
	MainRefresh                 map[string]dnfrepo.ItemStack
	TargetUpdatedStack          dnfrepo.ItemStack
	MaterialUpdated             bool
	MaterialUpdatedStack        dnfrepo.ItemStack
	Changed                     bool
	// Portable 非空表示材料槽里是便携强化/增幅消耗品（TicketResolved 此时为 false，
	// 本次不写任何库）：handler 把它挂到 cmd.UpgradePortable 上，请求继续走
	// Upgrade 的 portable 档。见 upgrade_portable_consumable.go。
	Portable *alignedcmd.UpgradePortableConsumable
}

// UpgradeTicket applies one equipment reinforcement/amplify ticket (op50 with
// the ticket in the material slot) to one main-inventory equipment entry,
// following the 86JP InventoryItemUpgradeStore ticket scene: on a successful
// roll the level jumps directly to the ticket's target level, on failure the
// level is retained without penalty; exactly one ticket is consumed either
// way. The request's optional ticket slot is ignored, mirroring the
// reference. Random tickets draw from their PVF candidate weights, with the
// same single-ticket transaction; the handler owns committed 0x0056 notices. Protect tickets are
// (the normal NPC path owns them, see upgrade_protect_ticket.go). A portable
// consumable (一次性增幅器 / 凯丽的强化器) resolves through this entry but is
// **not** consumed here: it only carries its identity back so the request
// continues on Upgrade's portable branch.
func (o *Owner) UpgradeTicket(ctx context.Context, cmd Command, resolver alignedcmd.UpgradeTicketResolver) (UpgradeTicketResult, error) {
	base := UpgradeTicketResult{
		TicketResolved:    true,
		ErrorCode:         upgradeTicketErrorInvalidTarget,
		Mode:              cmd.Mode,
		TargetSlotIndex:   cmd.TargetSlotIndex,
		MaterialSlotIndex: cmd.MaterialSlotIndex,
	}
	if o == nil || o.repo == nil {
		return UpgradeTicketResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return UpgradeTicketResult{}, ErrCharacterRequired
	}
	if resolver == nil {
		return UpgradeTicketResult{}, ErrUpgradeTicketResolverRequired
	}
	if cmd.Mode != "reinforce" && cmd.Mode != "amplify" {
		base.ErrorCode = upgradeTicketErrorWrongMode
		return base, nil
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	base.CharacterID = characterID
	if !o.inItemTransaction {
		var result UpgradeTicketResult
		err := o.withinInventoryTransaction(ctx, characterID, func(txOwner *Owner) error {
			var err error
			result, err = txOwner.UpgradeTicket(ctx, cmd, resolver)
			return err
		})
		if err != nil {
			return UpgradeTicketResult{}, err
		}
		if result.CharacterID == "" {
			result = base
		}
		return result, nil
	}

	record, ok, err := o.repo.Load(ctx, characterID)
	if err != nil {
		return UpgradeTicketResult{}, err
	}
	if !ok {
		return UpgradeTicketResult{}, ErrInventoryNotFound
	}
	record = dnfrepo.CloneInventory(record)
	record.CharacterID = characterID
	if record.Slots == nil {
		record.Slots = make(map[string]dnfrepo.ItemStack)
	}

	result := base
	items := record.Slots
	targetKey := slotKey(listTypeMain, cmd.TargetSlotIndex)
	target, ok := items[targetKey]
	if !ok || target.Count <= 0 || target.ItemID != int64(cmd.TargetItemTemplateID) {
		return result, nil
	}
	result.OldLevel = upgradeLevelOf(target)
	result.NewLevel = result.OldLevel
	if isEquipmentLocked(target) {
		result.ErrorCode = upgradeTicketErrorLocked
		return result, nil
	}
	if !upgradeDurabilityOK(target) {
		result.ErrorCode = upgradeTicketErrorDurability
		return result, nil
	}
	if result.OldLevel > 30 {
		result.ErrorCode = upgradeTicketErrorMaxLevel
		return result, nil
	}
	if cmd.MaterialSlotIndex < 0 || cmd.MaterialSlotIndex == cmd.TargetSlotIndex {
		result.ErrorCode = upgradeTicketErrorInvalidMaterial
		return result, nil
	}
	materialKey := slotKey(listTypeMain, cmd.MaterialSlotIndex)
	material, ok := items[materialKey]
	if !ok || material.Count <= 0 {
		result.ErrorCode = upgradeTicketErrorInvalidMaterial
		return result, nil
	}
	result.TicketItemID = material.ItemID

	resolution, err := resolver(material.ItemID, target.ItemID)
	if err != nil {
		return UpgradeTicketResult{}, err
	}
	// 便携强化/增幅消耗品（一次性增幅器 / 凯丽的强化器）：**不是券**，不能在这里
	// 消耗掉，也不该按券档"跳到目标等级、失败不摧毁"的语义处理。这里只把身份交回
	// 给 handler，由它挂到 cmd 上、落进 Upgrade 的 portable 档（表材料/金币被替代、
	// 失败可摧毁、保护券生效）。见 upgrade_portable_consumable.go。
	if resolution.PortableMode != "" {
		result.TicketResolved = false
		result.Portable = &alignedcmd.UpgradePortableConsumable{
			ItemID:             material.ItemID,
			Mode:               resolution.PortableMode,
			LevelMin:           resolution.PortableLevelMin,
			LevelMax:           resolution.PortableLevelMax,
			SuccessBonus:       resolution.PortableSuccessBonus,
			PVFPath:            resolution.TicketPVFPath,
			UsableItemLevelSet: resolution.MaterialUsableItemLevelSet,
			UsableItemLevelMin: resolution.MaterialUsableItemLevelMin,
			UsableItemLevelMax: resolution.MaterialUsableItemLevelMax,
			TargetMinimumLevel: resolution.TargetMinimumLevel,
		}
		return result, nil
	}
	if resolution.TicketMode == "" {
		result.TicketResolved = false
		return result, nil
	}
	result.TicketResolved = true
	// A growth coupon remains equipment while being trained by an ordinary
	// fixed/random upgrade coupon. Keep its binding, attribute and instance
	// validity; all ordinary coupon restrictions and transaction rules follow.
	if _, _, growth := GrowthTicketType(target.ItemID); growth && !GrowthTicketUsable(target, time.Now()) {
		result.ErrorCode = upgradeTicketErrorForbidden
		return result, nil
	}
	if !strings.EqualFold(strings.TrimSpace(resolution.TargetKind), "equipment") {
		result.ErrorCode = upgradeTicketErrorInvalidTarget
		return result, nil
	}
	if !upgradeTicketAllowsTarget(resolution, target) {
		result.ErrorCode = upgradeTicketErrorForbidden
		return result, nil
	}
	if resolution.TargetUpgradeForbidden {
		result.ErrorCode = upgradeTicketErrorForbidden
		return result, nil
	}
	if !strings.EqualFold(strings.TrimSpace(resolution.TicketMode), cmd.Mode) {
		result.ErrorCode = upgradeTicketErrorWrongMode
		return result, nil
	}
	amplifyType, amplifyValue := upgradeAmplifyState(target)
	switch cmd.Mode {
	case "reinforce":
		if amplifyType != 0 {
			result.ErrorCode = upgradeTicketErrorWrongMode
			return result, nil
		}
	case "amplify":
		if amplifyType == 0 {
			result.ErrorCode = upgradeTicketErrorWrongMode
			return result, nil
		}
		if amplifyValue <= 0 || (amplifyType&0x80) != 0 {
			result.ErrorCode = upgradeTicketErrorAmplifyNotIdentified
			return result, nil
		}
	}

	weight := resolution.SuccessWeight
	if weight < 0 {
		weight = 0
	}
	if weight > 100000 {
		weight = 100000
	}
	roll := int64(rand.Intn(100000))
	newLevel, succeeded := resolution.TargetLevel, roll < weight
	if resolution.TicketRandom {
		newLevel, succeeded = rollUpgradeRandomTicket(resolution.RandomTicket, roll)
	}
	if succeeded {
		if newLevel < 0 {
			newLevel = 0
		}
		if newLevel > 31 {
			newLevel = 31
		}
		target = cloneStack(target)
		setUpgradeLevel(&target, byte(newLevel))
		items[targetKey] = target
		result.NewLevel = byte(newLevel)
		result.UpgradeSucceeded = true
		result.ResultCode = upgradeTicketResultCodeSuccess
	} else {
		result.ResultCode = upgradeTicketResultCodeFailureRetain
	}

	material = cloneStack(material)
	material.Count--
	result.MaterialRemainingStackCount = material.Count
	result.MaterialUpdated = true
	if material.Count <= 0 {
		delete(items, materialKey)
		result.MaterialRemainingStackCount = 0
		result.MaterialUpdatedStack = dnfrepo.ItemStack{}
	} else {
		updateStackRawAmount(&material)
		items[materialKey] = material
		result.MaterialUpdatedStack = material
	}

	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveInventoryFields(ctx, o.repo, record, dnfrepo.InventoryFieldSlots); err != nil {
		return UpgradeTicketResult{}, err
	}
	result.Success = true
	result.ErrorCode = 0
	if updatedTarget, ok := items[targetKey]; ok {
		result.TargetUpdatedStack = updatedTarget
	} else {
		result.TargetUpdatedStack = dnfrepo.ItemStack{}
	}
	result.MainRefresh = cloneItemMap(record.Slots)
	result.Changed = true
	return result, nil
}

func setRandomTitleEnchantFields(stack *dnfrepo.ItemStack, configID, rowID uint16) {
	if stack == nil || configID == 0 || rowID == 0 {
		return
	}
	restoreEnchantRawCache(stack)
	if stack.Extra == nil {
		stack.Extra = make(map[string]string, 8)
	}
	stack.Extra["value_a"] = "0"
	stack.Extra["enchant_card_id"] = "0"
	stack.Extra["byte_12"] = "0"
	stack.Extra["enchant_upgrade_count"] = "0"
	stack.Extra["random_title_enchant_config_id"] = strconv.FormatUint(uint64(configID), 10)
	stack.Extra["random_title_enchant_row_id"] = strconv.FormatUint(uint64(rowID), 10)
	if len(stack.RawEntry) == currentItemListEntrySize {
		stack.RawEntry = append([]byte(nil), stack.RawEntry...)
		for index := 0; index < 4; index++ {
			stack.RawEntry[0x0E+index] = 0
		}
		stack.RawEntry[0x12] = 0
		binary.LittleEndian.PutUint16(stack.RawEntry[0x61:0x63], configID)
		binary.LittleEndian.PutUint16(stack.RawEntry[0x63:0x65], rowID)
		stack.Extra["raw_entry_hex"] = hex.EncodeToString(stack.RawEntry)
	}
}
