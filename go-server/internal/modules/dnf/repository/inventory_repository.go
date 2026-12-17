// 本文件定义 DNF 背包仓储接口、记录和字段保存入口。
package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"longheng.io/server/internal/platform/db"
)

// InventoryRepository 保存角色背包和仓库状态。
type InventoryRepository interface {
	db.Store[InventoryRecord]
}

// InventorySlotPrefixReader is a read-only projection, never a complete bag
// before-image. Callers cannot pass its result directly to SaveInventoryFields.
type InventorySlotPrefixReader interface {
	LoadInventorySlotPrefix(context.Context, string, string) (map[string]ItemStack, error)
}

// InventorySlotItemPrefixReader narrows a read-only slot projection to one
// item type. Like InventorySlotPrefixReader, it is never an asset before-image.
type InventorySlotItemPrefixReader interface {
	LoadInventorySlotItemPrefix(context.Context, string, string, int64) (map[string]ItemStack, error)
}

// InventorySlotItemPrefixFoundReader narrows a read-only slot projection to one
// item type while distinguishing an absent inventory row from zero matching items.
type InventorySlotItemPrefixFoundReader interface {
	LoadInventorySlotItemPrefixFound(context.Context, string, string, int64) (map[string]ItemStack, bool, error)
}

// InventorySlotsReader is a read-only projection of only InventoryRecord.Slots
// (skipping Warehouse). Callers must never pass its result to Save.
type InventorySlotsReader interface {
	LoadInventorySlots(context.Context, string) (InventoryRecord, bool, error)
}

// LoadInventorySlotItemPrefixFound loads matching slot stacks for one prefix
// (or all slot keys when prefix is empty) and item ID while preserving whether
// the inventory row exists.
func LoadInventorySlotItemPrefixFound(
	ctx context.Context,
	repo InventoryRepository,
	characterID, prefix string,
	itemID int64,
) (map[string]ItemStack, bool, error) {
	if characterID == "" || itemID <= 0 {
		return nil, false, fmt.Errorf("inventory item projection requires owner and positive item ID")
	}
	if reader, ok := repo.(InventorySlotItemPrefixFoundReader); ok {
		return reader.LoadInventorySlotItemPrefixFound(ctx, characterID, prefix, itemID)
	}
	record, found, err := repo.Load(ctx, characterID)
	if err != nil || !found {
		return nil, found, err
	}
	if record.CharacterID != characterID {
		return nil, false, nil
	}
	var matched map[string]ItemStack
	for key, stack := range record.Slots {
		if !strings.HasPrefix(key, prefix) || stack.ItemID != itemID {
			continue
		}
		if matched == nil {
			matched = make(map[string]ItemStack)
		}
		matched[key] = stack
	}
	return matched, true, nil
}

// LoadInventorySlots reads only the character's Slots collection when the
// backing repository supports narrow slot reads, falling back to full Load.
func LoadInventorySlots(
	ctx context.Context,
	repo InventoryRepository,
	characterID string,
) (InventoryRecord, bool, error) {
	if reader, ok := repo.(InventorySlotsReader); ok {
		return reader.LoadInventorySlots(ctx, characterID)
	}
	return repo.Load(ctx, characterID)
}

// InventoryRecord 是角色背包仓储记录。
type InventoryRecord struct {
	CharacterID string               `json:"character_id"`
	Slots       map[string]ItemStack `json:"slots,omitempty"`
	Warehouse   map[string]ItemStack `json:"warehouse,omitempty"`
	UpdatedAt   time.Time            `json:"updated_at,omitempty"`
	// ContainerState 是本次发放读取的容量快照，不写入背包表或物品元数据。
	ContainerState *CharacterContainerState `json:"-"`
}

// ItemStack 是背包或仓库中的一组物品。
type ItemStack struct {
	ItemID   int64             `json:"item_id"`
	Count    int64             `json:"count"`
	Bind     bool              `json:"bind,omitempty"`
	ExpireAt time.Time         `json:"expire_at,omitempty"`
	RawEntry []byte            `json:"raw_entry,omitempty"`
	Extra    map[string]string `json:"extra,omitempty"`
}

// SortLockExtraKey 是物品栈上「物品栏位置锁定」（DOC-067）的持久化键。
// 值为 "1" 表示锁定；键不存在表示未锁。放在 repository 侧是因为
// 背包 owner 与穿戴 owner 都要读写它，而 equip 不能反向 import inventory。
const (
	SortLockExtraKey  = "sort_lock"
	SortLockRowOffset = 0x60
)

// IsSortLocked 报告物品栈是否带位置锁（蓝锁）。
func IsSortLocked(stack ItemStack) bool {
	if stack.Extra == nil {
		return false
	}
	return strings.TrimSpace(stack.Extra[SortLockExtraKey]) == "1"
}

// ClearSortLock 清除物品栈的位置锁（蓝锁）Extra 键与 RawEntry[0x60] 字节。
// 跨归属（拍卖行、邮件、交易、跨界）或跨容器（账号/公会金库、穿戴栏）时统一调用，
// 避免卖家或原槽位的蓝锁泄漏给新归属或新容器；始终拷贝被修改的 map/slice，不污染调用方输入。
func ClearSortLock(stack ItemStack) ItemStack {
	hasExtraLock := stack.Extra != nil && stack.Extra[SortLockExtraKey] != ""
	hasRawLock := len(stack.RawEntry) > SortLockRowOffset &&
		(stack.RawEntry[SortLockRowOffset] == 1 || (hasExtraLock && stack.RawEntry[SortLockRowOffset] != 0))
	if !hasRawLock && !hasExtraLock {
		return stack
	}
	if hasRawLock {
		raw := append([]byte(nil), stack.RawEntry...)
		raw[SortLockRowOffset] = 0
		stack.RawEntry = raw
	}
	if hasExtraLock {
		next := make(map[string]string, len(stack.Extra))
		for key, value := range stack.Extra {
			if key == SortLockExtraKey {
				continue
			}
			next[key] = value
		}
		if len(next) == 0 {
			stack.Extra = nil
		} else {
			stack.Extra = next
		}
	}
	return stack
}

// InventoryField 表示背包记录可局部保存的字段。
type InventoryField string

const (
	InventoryFieldSlots     InventoryField = "slots"
	InventoryFieldWarehouse InventoryField = "warehouse"
)

// SaveInventoryFields 保存背包指定字段；底层不支持局部保存时退化为整条保存。
func SaveInventoryFields(ctx context.Context, repo InventoryRepository, record InventoryRecord, fields ...InventoryField) error {
	record.ContainerState = nil
	return db.SaveFields(ctx, repo, record, InventoryFields.Normalize, fields...)
}

// CloneInventory 拷贝背包记录，避免物品 Extra map 和 slot map 与调用方共享。
func CloneInventory(record InventoryRecord) InventoryRecord {
	record.Slots = cloneItemMap(record.Slots)
	record.Warehouse = cloneItemMap(record.Warehouse)
	if record.ContainerState != nil {
		state := *record.ContainerState
		record.ContainerState = &state
	}
	return record
}

// BindInventoryContainerState 读取真实扩容记录；未有扩容记录时保持基础容量，
// 不创建设置行、不自动全开，也不隐藏已有越界物品。
func BindInventoryContainerState(ctx context.Context, settings SettingsRepository, record *InventoryRecord) error {
	if record == nil {
		return ErrCharacterContainerStateInvalid
	}
	if settings == nil {
		return nil
	}
	state, found, err := LoadCharacterContainerState(ctx, settings, record.CharacterID)
	if err != nil {
		return err
	}
	record.ContainerState = nil
	if found {
		record.ContainerState = &state
	}
	return nil
}

func InventoryKey(record InventoryRecord) string {
	return strings.TrimSpace(record.CharacterID)
}
