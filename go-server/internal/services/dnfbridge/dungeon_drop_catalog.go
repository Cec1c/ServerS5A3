package dnfbridge

import (
	"errors"
	"fmt"
	"math"
	"path"
	"strings"
	"sync"
	"time"

	aiken "longheng.io/server/internal/modules/dnf/aikenupgrade"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	dnfequipmentcompound "longheng.io/server/internal/modules/dnf/equipmentcompound"
	"longheng.io/server/internal/modules/dnf/inventory"
	"longheng.io/server/internal/modules/dnf/itemexpiration"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

const (
	dungeonDropStackableList           = "stackable/stackable.lst"
	dungeonDropEquipmentList           = "equipment/equipment.lst"
	dungeonDropEquipmentDictionaryPath = "Etc/ItemDictionary/ItemDictionary.etc"
	currentPVFExpirationDateLayout     = "2006-01-02 15:04:05"
)

var currentPVFExpirationDateLocation = time.FixedZone("CST", 8*60*60)

var (
	errDungeonDropSourceRequired = errors.New("dnf dungeon drop PVF source is required")
	errDungeonDropItemUnresolved = errors.New("dnf dungeon drop item is not present in a supported PVF item list")
)

type dungeonDropItemKind string

const (
	dungeonDropItemStackable dungeonDropItemKind = "stackable"
	dungeonDropItemEquipment dungeonDropItemKind = "equipment"
)

// dungeonMonsterDropPoolEntry is one exact (item id, weight) pair from a
// monster document's [item] section. Weight selects an item within the pool;
// it is not treated as a drop probability.
type dungeonMonsterDropPoolEntry struct {
	ItemID uint32
	Weight uint32
}

type dungeonDropItemDefinition struct {
	// Static rules are shared; rolled instance state is copied only into a ground
	// drop or new grant, never back into itemCache.
	AikenInitial             *aiken.InitialCatalog
	AikenInitialState        [5]byte
	DropAmplifyType          byte
	AmplifyForbidden         bool
	CeraOnly, TokenCeraOnly  bool
	AuctionUsableJobs        []string
	AuctionRecipeOutputID    uint32
	AuctionRecipeOutput      *dungeonDropItemDefinition
	AuctionExpertJobs        []byte
	AuctionExtractor         bool
	Name                     string
	AuctionRuleFound         bool
	AuctionAllowed           bool
	ItemID                   uint32
	Kind                     dungeonDropItemKind
	PVFPath                  string
	AttachType               string
	ImpossibleContents       []string
	EquipmentType            string
	Grade                    int64
	MinimumLevel             int64
	Rarity                   int64
	StackableType            string
	EquipmentEffectID        uint16
	StackLimit               int64
	SlotStart                int16
	SlotEnd                  int16
	Durability               uint16
	ExpirationDate           time.Time
	GiftBoxExpirationHistory []uint32
	UsablePeriodDays         int64
	// Presence is retained conservatively: its native post-expiry semantics
	// must be resolved before a generic relative-period owner may delete it.
	UsableExpiredItem bool
	// ExpirationFromUsablePeriod distinguishes a resolved per-instance deadline
	// from an absolute date declared in PVF. It is set only by grant resolution.
	ExpirationFromUsablePeriod bool
	DailyDeleteItem            bool
	Price                      int64
	PriceFound                 bool
	ActionType                 string
	GuildMileageItem           *inventory.GuildMileageItemDefinition
	MileageItem                *inventory.MileageItemDefinition
	// UsableEquipTypes is the stackable's PVF [usable equip type] whitelist
	// (品级调整箱按武器/防具/首饰/特殊装备分箱就靠它；缺段/空表 = 不限部位).
	UsableEquipTypes []string
	// AvatarOptionChangeGrades 是 stackable 的 PVF `[avatar select ability change]`
	// 每行第一列（厂商 PvfLib `AvatarSelectAbilityChangeEntry.AvatarGrade`）。
	// 非空即厂商的 `HasAvatarSelectAbilityChange`；装扮属性调整箱只按它比对目标
	// 装扮的 `[grade]`（见 modules/dnf/avataroptionchange）。
	AvatarOptionChangeGrades  []int64
	DamageFontIndex           uint16
	DamageFontExpirationMode  alignedcmd.DamageFontExpirationMode
	DamageFontPeriodDays      int64
	DamageFontFixedExpiration time.Time
	// NeedMaterials is the raw PVF `[need material]` integer vector. The
	// consuming feature selects its canonical positive id/count pair.
	NeedMaterials []int64
}

type dungeonDropItemReference struct {
	kind dungeonDropItemKind
	path string
}

// dungeonDropGradeRarityKey mirrors the C# domain pool key.  It is not a
// protocol value: grade and rarity are read from the runtime PVF and only
// select a real item definition before the existing op38 item wire is built.
type dungeonDropGradeRarityKey struct {
	Grade  int64
	Rarity int64
}

type dungeonDropWeightedItem struct {
	ItemID uint32
	Weight uint32
	// MinimumLevel 是该装备 `.equ` 的 `[minimum level]`。目前只有深渊 `.equ` 池
	// （`loadHellPartyRewardEquipmentPool`）填它；其它装载器留 0 = 未知。
	// 0 在 `abyssItemLevelBand.permitsEquipmentLevel` 里是"不过滤"（见文件头）。
	MinimumLevel int64
}

// pvfDungeonDropCatalog owns only static PVF mapping. It deliberately does
// not decide how often a monster drops, allocate a scene slot, or mutate the
// player's inventory. Those are separate runtime/asset transactions.
type pvfDungeonDropCatalog struct {
	amplifyDropOnce   sync.Once
	amplifyDropRules  dungeonAmplifyDropRules
	aikenInitial      *aiken.InitialCatalog
	despairPoolLoaded bool
	despairPools      [2]map[dungeonDropGradeRarityKey][]dungeonDropWeightedItem
	despairPoolErr    error
	chronicleCatalogCache

	mu sync.Mutex

	source         dnfpvf.Source
	monsterPaths   map[int64]string
	itemRefs       map[uint32]dungeonDropItemReference
	stackableIDs   []uint32
	giftBoxHistory map[string]currentGiftBoxHistoryRow
	poolCache      map[int64][]dungeonMonsterDropPoolEntry
	itemCache      map[uint32]dungeonDropItemDefinition
	// 与当前PVF目录同生命周期，只缓存成功解析的静态分解规则。
	disjointConfig     *currentDisjointPVFConfig
	disjointEpicPieces *currentEpicPieceCatalog

	// 装备合成目录与本份PVF生命周期一致，独立于掉落概率和物品投影缓存。
	equipmentCompoundCatalog *dnfequipmentcompound.Catalog

	// The generic pools deliberately stay separate from itemCache.  Loading
	// every eligible runtime PVF item only happens once, on the first actual
	// generic drop roll, and has no effect on packet layout or persistence.
	clearCardEquipmentLoaded bool
	clearCardEquipmentErr    error
	clearCardEquipment       map[dungeonDropGradeRarityKey][]dungeonDropWeightedItem
	genericLoaded            bool
	genericErr               error
	genericStackables        map[dungeonDropGradeRarityKey][]uint32
	genericEquipment         map[dungeonDropGradeRarityKey][]dungeonDropWeightedItem

	// hellPartyRewardPool 是**厂商口径**的深渊装备池（`equipment/equipment.lst`
	// + `equipment/<path>` 的 `.equ`，键 `grade*10+rarity`）。与 genericEquipment
	// 是两张独立的池子：前者按 `EquipmentDropPoolProvider` 建、后者是
	// `ItemDictionary.etc`（普通怪表口径）。装载/缓存/预热见
	// dungeon_hell_party_reward_pool.go。
	hellPartyRewardPoolLoaded bool
	hellPartyRewardPool       *hellPartyRewardEquipmentPool
	hellPartyRewardPoolErr    error

	// hellPartyRewardDropInfo 是 `etc/itemdropinfo_monster_hell.etc` 的三段解析
	// （1.9 KB，读一次）。同样见 dungeon_hell_party_reward_pool.go。
	hellPartyRewardDropInfoLoaded bool
	hellPartyRewardDropInfoValue  hellPartyRewardDropInfo
	hellPartyRewardDropInfoErr    error
}

func newPVFDungeonDropCatalog(source dnfpvf.Source) (*pvfDungeonDropCatalog, error) {
	if source == nil {
		return nil, errDungeonDropSourceRequired
	}
	monsterPaths, _, err := loadDungeonDropList(source, "monster/monster.lst")
	if err != nil {
		return nil, fmt.Errorf("load dungeon drop monster list: %w", err)
	}
	stackablePaths, stackableIDs, err := loadDungeonDropList(source, dungeonDropStackableList)
	if err != nil {
		return nil, fmt.Errorf("load dungeon drop stackable list: %w", err)
	}
	equipmentPaths, _, err := loadDungeonDropList(source, dungeonDropEquipmentList)
	if err != nil {
		return nil, fmt.Errorf("load dungeon drop equipment list: %w", err)
	}
	itemRefs := make(map[uint32]dungeonDropItemReference, len(stackablePaths)+len(equipmentPaths))
	for itemID, itemPath := range stackablePaths {
		if itemID <= 0 || itemID > math.MaxUint32 {
			continue
		}
		itemRefs[uint32(itemID)] = dungeonDropItemReference{kind: dungeonDropItemStackable, path: itemPath}
	}
	for itemID, itemPath := range equipmentPaths {
		if itemID <= 0 || itemID > math.MaxUint32 {
			continue
		}
		if _, exists := itemRefs[uint32(itemID)]; !exists {
			itemRefs[uint32(itemID)] = dungeonDropItemReference{kind: dungeonDropItemEquipment, path: itemPath}
		}
	}
	history, err := loadCurrentGiftBoxExpirationHistory(source)
	if err != nil {
		return nil, err
	}
	return &pvfDungeonDropCatalog{
		source:         source,
		monsterPaths:   monsterPaths,
		itemRefs:       itemRefs,
		stackableIDs:   append([]uint32(nil), stackableIDs...),
		giftBoxHistory: history,
		poolCache:      make(map[int64][]dungeonMonsterDropPoolEntry),
		itemCache:      make(map[uint32]dungeonDropItemDefinition),
	}, nil
}

func loadDungeonDropList(source dnfpvf.Source, listPath string) (map[int64]string, []uint32, error) {
	text, err := source.ReadText(listPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", listPath, err)
	}
	document, err := dnfpvf.Parse(listPath, text)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", listPath, err)
	}
	entries := dnfpvf.ParseList(document)
	out := make(map[int64]string, len(entries))
	order := make([]uint32, 0, len(entries))
	for _, entry := range entries {
		clean := cleanDungeonDropPath(entry.Path)
		if entry.ID <= 0 || entry.ID > math.MaxUint32 || clean == "" {
			continue
		}
		if _, exists := out[entry.ID]; !exists {
			out[entry.ID] = clean
			order = append(order, uint32(entry.ID))
		}
	}
	return out, order, nil
}

func (c *pvfDungeonDropCatalog) MonsterPool(monsterID int64) ([]dungeonMonsterDropPoolEntry, error) {
	if c == nil || c.source == nil {
		return nil, errDungeonDropSourceRequired
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.poolCache[monsterID]; ok {
		return cloneDungeonMonsterDropPool(cached), nil
	}
	listedPath, ok := c.monsterPaths[monsterID]
	if !ok {
		return nil, nil
	}
	docPath, text, err := readDungeonDropText(c.source, "monster", listedPath)
	if err != nil {
		return nil, fmt.Errorf("read drop pool monster=%d path=%s: %w", monsterID, listedPath, err)
	}
	document, err := dnfpvf.Parse(docPath, text)
	if err != nil {
		return nil, fmt.Errorf("parse drop pool monster=%d path=%s: %w", monsterID, docPath, err)
	}
	pool := parseDungeonMonsterDropPool(document)
	c.poolCache[monsterID] = cloneDungeonMonsterDropPool(pool)
	return cloneDungeonMonsterDropPool(pool), nil
}

func (c *pvfDungeonDropCatalog) ResolveItem(itemID uint32) (dungeonDropItemDefinition, error) {
	if c == nil || c.source == nil {
		return dungeonDropItemDefinition{}, errDungeonDropSourceRequired
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.itemCache[itemID]; ok {
		return cached, nil
	}
	reference, ok := c.itemRefs[itemID]
	if !ok {
		return dungeonDropItemDefinition{}, fmt.Errorf("%w: item_id=%d", errDungeonDropItemUnresolved, itemID)
	}
	root := string(reference.kind)
	docPath, text, err := readDungeonDropText(c.source, root, reference.path)
	if err != nil {
		return dungeonDropItemDefinition{}, fmt.Errorf("read drop item=%d path=%s: %w", itemID, reference.path, err)
	}
	document, err := dnfpvf.Parse(docPath, text)
	if err != nil {
		return dungeonDropItemDefinition{}, fmt.Errorf("parse drop item=%d path=%s: %w", itemID, docPath, err)
	}
	definition := dungeonDropItemDefinition{ItemID: itemID, Kind: reference.kind, PVFPath: docPath}
	definition.AuctionUsableJobs = document.Texts("usable job")
	if output := document.Ints("output item"); len(output) >= 2 && output[0] > 0 && output[0] <= math.MaxUint32 && output[1] > 0 {
		definition.AuctionRecipeOutputID = uint32(output[0])
	}
	_, definition.CeraOnly = document.Section("buy only cash")
	_, definition.TokenCeraOnly = document.Section("buy only cera point")
	definition.AttachType, _ = document.Text("attach type")
	definition.ImpossibleContents = document.Texts("impossible contents")
	if price, found := document.Int("price"); found && price >= 0 {
		definition.Price = price
		definition.PriceFound = true
	}
	if n, ok := document.Text("name"); ok {
		definition.Name = n
	}
	if n, ok := document.Int("available auction"); ok {
		definition.AuctionRuleFound = true
		definition.AuctionAllowed = n != 0
	}

	expirationDate, err := parseCurrentPVFExpirationDate(document)
	if err != nil {
		return dungeonDropItemDefinition{}, fmt.Errorf("parse drop item=%d path=%s expiration date: %w", itemID, docPath, err)
	}
	definition.ExpirationDate = expirationDate
	_, definition.UsableExpiredItem = document.Section("usable expired item")
	flag, found := document.Int("daily delete item")
	definition.DailyDeleteItem = found && flag == 1
	// Do not choose precedence for an equipment template with conflicting clocks.
	if reference.kind == dungeonDropItemEquipment {
		period, _ := document.Int("usable period")
		definition.DailyDeleteItem = definition.DailyDeleteItem && expirationDate.IsZero() && period <= 0
	}
	if usablePeriod, found := document.Int("usable period"); found && usablePeriod > 0 {
		definition.UsablePeriodDays = usablePeriod
	}
	definition.MinimumLevel, _ = document.Int("minimum level")
	definition.Rarity, _ = document.Int("rarity")
	if reference.kind == dungeonDropItemEquipment {
		definition.SlotStart, definition.SlotEnd = 9, 64
		if aikenString(document, "custom ability type", "warriors dungeon") {
			if !aikenInt(document, "custom ability count", 2) {
				return dungeonDropItemDefinition{}, aiken.ErrInvalid
			}
			if c.aikenInitial == nil {
				c.aikenInitial, err = aiken.NewInitialCatalog(c.source)
				if err != nil {
					return dungeonDropItemDefinition{}, err
				}
			}
			definition.AikenInitial = c.aikenInitial
		}
		definition.EquipmentType, _ = document.Text("equipment type")
		definition.Grade, _ = document.Int("grade")
		definition.AmplifyForbidden = pvfDocumentHasImpossibleContent(document, "amplify upgrade", "upgrade")
		for _, name := range []string{"durability", "maximum durability", "max durability"} {
			value, found := document.Int(name)
			if !found || value <= 0 {
				continue
			}
			if value > math.MaxUint16 {
				value = math.MaxUint16
			}
			definition.Durability = uint16(value)
			break
		}
	} else {
		definition.StackableType, _ = document.Text("stackable type")
		definition.NeedMaterials = append([]int64(nil), document.Ints("need material")...)
		// 品级调整箱族的能力白名单：`[usable equip type]` 里的部位表。
		// 现场（2026-09-25）耳环报障的判据就是它——见
		// modules/dnf/itemgrade.AllowsTargetEquipmentType。
		if usable := document.Texts("usable equip type"); len(usable) > 0 {
			definition.UsableEquipTypes = append([]string(nil), usable...)
		}
		definition.AvatarOptionChangeGrades = parseAvatarSelectAbilityChangeGrades(document)
		if effectID, found := document.Int("int data"); found && effectID > 0 && effectID <= math.MaxUint16 {
			definition.EquipmentEffectID = uint16(effectID)
		}
		if limit, found := document.Int("stack limit"); found && limit > 0 {
			definition.StackLimit = limit
		}
		definition.SlotStart, definition.SlotEnd = dungeonDropStackableSlotRange(definition.StackableType)
		if err := parseCurrentDamageFontDefinition(document, &definition); err != nil {
			return dungeonDropItemDefinition{}, fmt.Errorf("parse drop item=%d path=%s damage font: %w", itemID, docPath, err)
		}
		if err := parseCurrentGuildMileageItem(document, &definition); err != nil {
			return dungeonDropItemDefinition{}, fmt.Errorf("parse drop item=%d path=%s guild mileage: %w", itemID, docPath, err)
		}
		if err := parseCurrentMileageItem(document, &definition); err != nil {
			return dungeonDropItemDefinition{}, fmt.Errorf("parse drop item=%d path=%s mileage: %w", itemID, docPath, err)
		}
	}
	if row, found := c.giftBoxHistory[strings.ToLower(docPath)]; found {
		if definition.Kind != dungeonDropItemStackable || definition.StackableType != row.kind || definition.DailyDeleteItem || definition.UsablePeriodDays > 0 || currentPVFExpirationUnix(definition.ExpirationDate) != itemexpiration.GiftBoxHistoryDeadline {
			return dungeonDropItemDefinition{}, fmt.Errorf("item=%d giftbox provenance does not match current definition", itemID)
		}
		definition.GiftBoxExpirationHistory = append([]uint32(nil), row.history...)
	}
	c.itemCache[itemID] = definition
	return definition, nil
}

func pvfDocumentHasImpossibleContent(doc *dnfpvf.Document, targets ...string) bool {
	if doc == nil || len(targets) == 0 {
		return false
	}
	for _, section := range []string{"impossible contents", "impossible content"} {
		for _, text := range doc.Texts(section) {
			normalized := strings.ToLower(strings.Trim(strings.TrimSpace(text), "` []"))
			if normalized == "" {
				continue
			}
			for _, target := range targets {
				if normalized == target {
					return true
				}
			}
		}
	}
	return false
}

func parseCurrentDamageFontDefinition(document *dnfpvf.Document, definition *dungeonDropItemDefinition) error {
	if document == nil || definition == nil {
		return nil
	}
	actionType, found := document.Text("action type")
	if !found {
		return nil
	}
	definition.ActionType = strings.TrimSpace(actionType)
	if !strings.EqualFold(definition.ActionType, "[add damage font skin]") {
		return nil
	}
	fontIndex, found := document.Int("index")
	if !found || fontIndex <= 0 || fontIndex > math.MaxUint16 {
		return fmt.Errorf("font index %d invalid", fontIndex)
	}
	definition.DamageFontIndex = uint16(fontIndex)

	texts := document.Texts("expiration info")
	ints := document.Ints("expiration info")
	for index, token := range texts {
		switch {
		case strings.EqualFold(strings.TrimSpace(token), "[period]"):
			if len(ints) == 0 || ints[0] <= 0 {
				return fmt.Errorf("period expiration missing positive days")
			}
			definition.DamageFontExpirationMode = alignedcmd.DamageFontExpirationPeriod
			definition.DamageFontPeriodDays = ints[0]
			return nil
		case strings.EqualFold(strings.TrimSpace(token), "[date]"):
			if index+1 >= len(texts) {
				return fmt.Errorf("fixed expiration missing date")
			}
			expiresAt, err := time.ParseInLocation(currentPVFExpirationDateLayout, strings.TrimSpace(texts[index+1]), currentPVFExpirationDateLocation)
			if err != nil {
				return fmt.Errorf("fixed expiration %q: %w", texts[index+1], err)
			}
			if expiresAt.Unix() <= 0 || expiresAt.Unix() > math.MaxUint32 {
				return fmt.Errorf("fixed expiration unix %d exceeds current u32 wire", expiresAt.Unix())
			}
			definition.DamageFontExpirationMode = alignedcmd.DamageFontExpirationFixed
			definition.DamageFontFixedExpiration = expiresAt.UTC()
			return nil
		case strings.EqualFold(strings.TrimSpace(token), "[unlimit]"):
			definition.DamageFontExpirationMode = alignedcmd.DamageFontExpirationUnlimited
			return nil
		}
	}
	return fmt.Errorf("expiration info is missing a supported period/date/unlimit mode")
}

func parseCurrentPVFExpirationDate(document *dnfpvf.Document) (time.Time, error) {
	if document == nil {
		return time.Time{}, nil
	}
	raw, found := document.Text("expiration date")
	raw = strings.TrimSpace(raw)
	if !found || raw == "" {
		return time.Time{}, nil
	}
	expirationDate, err := time.ParseInLocation(currentPVFExpirationDateLayout, raw, currentPVFExpirationDateLocation)
	if err != nil {
		return time.Time{}, fmt.Errorf("value=%q layout=%q: %w", raw, currentPVFExpirationDateLayout, err)
	}
	unix := expirationDate.Unix()
	if unix <= 0 || unix > math.MaxUint32 {
		return time.Time{}, fmt.Errorf("value=%q unix=%d exceeds current u32 item wire", raw, unix)
	}
	return expirationDate.UTC(), nil
}

// SelectGenericStackable applies the C# MonsterDropConfig candidate rule to
// the active PVF: candidates are uniform within (grade, rarity), then fall
// back to rarity zero exactly as the reference implementation does.  It does
// not create a scene object or write an inventory row.
func (c *pvfDungeonDropCatalog) SelectGenericStackable(
	rng *currentDungeonDropLCG,
	monsterLevel int,
	gradeDown int64,
	gradeUp int64,
	rarity int64,
) (uint32, bool, error) {
	if rng == nil {
		return 0, false, errDungeonDropSourceRequired
	}
	if err := c.ensureGenericPools(); err != nil {
		return 0, false, err
	}
	candidates := c.genericStackableCandidates(monsterLevel, gradeDown, gradeUp, rarity)
	if len(candidates) == 0 && rarity > 0 {
		candidates = c.genericStackableCandidates(monsterLevel, gradeDown, gradeUp, 0)
	}
	if len(candidates) == 0 {
		return 0, false, nil
	}
	return candidates[rng.Next(len(candidates))], true, nil
}

// SelectGenericEquipment is the weighted counterpart of
// SelectGenericStackable.  ItemDictionary's generation rate is a domain
// weight only; it is never serialized into the current EXE item wire.
func (c *pvfDungeonDropCatalog) SelectGenericEquipment(
	rng *currentDungeonDropLCG,
	monsterLevel int,
	gradeDown int64,
	gradeUp int64,
	rarity int64,
) (uint32, bool, error) {
	if rng == nil {
		return 0, false, errDungeonDropSourceRequired
	}
	if err := c.ensureGenericPools(); err != nil {
		return 0, false, err
	}
	candidates := c.genericEquipmentCandidates(monsterLevel, gradeDown, gradeUp, rarity)
	if len(candidates) == 0 && rarity > 0 {
		candidates = c.genericEquipmentCandidates(monsterLevel, gradeDown, gradeUp, 0)
	}
	if len(candidates) == 0 {
		return 0, false, nil
	}
	var total uint64
	for _, candidate := range candidates {
		if candidate.ItemID == 0 || candidate.Weight == 0 || math.MaxUint64-total < uint64(candidate.Weight) {
			continue
		}
		total += uint64(candidate.Weight)
	}
	if total == 0 {
		return 0, false, nil
	}
	want := uint64(rng.NextUint32()) % total
	var cumulative uint64
	for _, candidate := range candidates {
		if candidate.ItemID == 0 || candidate.Weight == 0 || math.MaxUint64-cumulative < uint64(candidate.Weight) {
			continue
		}
		cumulative += uint64(candidate.Weight)
		if want < cumulative {
			return candidate.ItemID, true, nil
		}
	}
	return 0, false, nil
}

func (c *pvfDungeonDropCatalog) genericStackableCandidates(
	monsterLevel int,
	gradeDown int64,
	gradeUp int64,
	rarity int64,
) []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.collectGenericStackablesLocked(monsterLevel, gradeDown, gradeUp, rarity)
}

func (c *pvfDungeonDropCatalog) genericEquipmentCandidates(
	monsterLevel int,
	gradeDown int64,
	gradeUp int64,
	rarity int64,
) []dungeonDropWeightedItem {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.collectGenericEquipmentLocked(monsterLevel, gradeDown, gradeUp, rarity)
}

func (c *pvfDungeonDropCatalog) collectGenericStackablesLocked(
	monsterLevel int,
	gradeDown int64,
	gradeUp int64,
	rarity int64,
) []uint32 {
	if c == nil || gradeDown < 0 || gradeUp <= 0 {
		return nil
	}
	result := make([]uint32, 0)
	for offset := -gradeDown; offset < gradeUp; offset++ {
		grade := int64(monsterLevel) + offset
		if grade < 1 || grade > 200 {
			continue
		}
		result = append(result, c.genericStackables[dungeonDropGradeRarityKey{Grade: grade, Rarity: rarity}]...)
	}
	return result
}

func (c *pvfDungeonDropCatalog) collectGenericEquipmentLocked(
	monsterLevel int,
	gradeDown int64,
	gradeUp int64,
	rarity int64,
) []dungeonDropWeightedItem {
	if c == nil || gradeDown < 0 || gradeUp <= 0 {
		return nil
	}
	result := make([]dungeonDropWeightedItem, 0)
	for offset := -gradeDown; offset < gradeUp; offset++ {
		grade := int64(monsterLevel) + offset
		if grade < 1 || grade > 200 {
			continue
		}
		result = append(result, c.genericEquipment[dungeonDropGradeRarityKey{Grade: grade, Rarity: rarity}]...)
	}
	return result
}

func (c *pvfDungeonDropCatalog) ensureGenericPools() error {
	if c == nil || c.source == nil {
		return errDungeonDropSourceRequired
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.genericLoaded {
		return c.genericErr
	}
	c.genericLoaded = true
	c.genericStackables = make(map[dungeonDropGradeRarityKey][]uint32)
	c.genericEquipment = make(map[dungeonDropGradeRarityKey][]dungeonDropWeightedItem)
	if err := c.loadGenericStackablesLocked(); err != nil {
		c.genericErr = err
		return err
	}
	if err := c.loadGenericEquipmentLocked(); err != nil {
		c.genericErr = err
		return err
	}
	return nil
}

func (c *pvfDungeonDropCatalog) loadGenericStackablesLocked() error {
	type loaded struct {
		key   dungeonDropGradeRarityKey
		valid bool
	}
	results := make([]loaded, len(c.stackableIDs))
	parse := func(i int, docPath, text string) {
		document, err := dnfpvf.Parse(docPath, text)
		if err != nil {
			return
		}
		rate, found := document.Int("creation rate")
		if !found || rate <= 0 {
			return
		}
		grade, found := document.Int("grade")
		if !found || grade <= 0 || grade > 200 {
			return
		}
		rarity, found := document.Int("rarity")
		if !found {
			rarity = 0
		}
		if rarity < 0 || rarity > 6 {
			return
		}
		results[i] = loaded{key: dungeonDropGradeRarityKey{Grade: grade, Rarity: rarity}, valid: true}
	}
	type groupedSource interface {
		FindFileIndex(string) int
		VisitTextsGrouped([]string, func(int, string, error))
	}
	if source, ok := c.source.(groupedSource); ok {
		paths := make([]string, 0, len(c.stackableIDs))
		indices := make([]int, 0, len(c.stackableIDs))
		for i, id := range c.stackableIDs {
			ref, found := c.itemRefs[id]
			if !found || ref.kind != dungeonDropItemStackable || dungeonDropExcludedStackablePath(ref.path) {
				continue
			}
			for _, candidate := range dungeonDropTextCandidates(string(dungeonDropItemStackable), ref.path) {
				if source.FindFileIndex(candidate) >= 0 {
					paths = append(paths, candidate)
					indices = append(indices, i)
					break
				}
			}
		}
		source.VisitTextsGrouped(paths, func(n int, text string, err error) {
			i := indices[n]
			if err != nil {
				ref := c.itemRefs[c.stackableIDs[i]]
				p, fallback, readErr := readDungeonDropText(c.source, string(dungeonDropItemStackable), ref.path)
				if readErr == nil {
					parse(i, p, fallback)
				}
				return
			}
			parse(i, paths[n], text)
		})
	} else {
		for i, id := range c.stackableIDs {
			ref, found := c.itemRefs[id]
			if !found || ref.kind != dungeonDropItemStackable || dungeonDropExcludedStackablePath(ref.path) {
				continue
			}
			p, text, err := readDungeonDropText(c.source, string(dungeonDropItemStackable), ref.path)
			if err == nil {
				parse(i, p, text)
			}
		}
	}
	// Keep the list's original order: it is part of the existing RNG mapping.
	for i, r := range results {
		if r.valid {
			c.genericStackables[r.key] = append(c.genericStackables[r.key], c.stackableIDs[i])
		}
	}
	return nil
}

func (c *pvfDungeonDropCatalog) loadGenericEquipmentLocked() error {
	text, err := c.source.ReadText(dungeonDropEquipmentDictionaryPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", dungeonDropEquipmentDictionaryPath, err)
	}
	document, err := dnfpvf.Parse(dungeonDropEquipmentDictionaryPath, text)
	if err != nil {
		return fmt.Errorf("parse %s: %w", dungeonDropEquipmentDictionaryPath, err)
	}
	numbers := make([]int64, 0, 16)
	flush := func() {
		if len(numbers) < 6 {
			numbers = numbers[:0]
			return
		}
		itemID, rarity, grade := numbers[0], numbers[1], numbers[2]
		equipmentCategory, generationRate := numbers[4], numbers[5]
		numbers = numbers[:0]
		if itemID <= 0 || itemID > math.MaxUint32 || rarity < 0 || rarity > 5 || grade <= 0 || grade > 200 || generationRate <= 0 || generationRate > math.MaxUint32 {
			return
		}
		if equipmentCategory/1000 < 10 || equipmentCategory/1000 > 12 {
			return
		}
		reference, found := c.itemRefs[uint32(itemID)]
		if !found || reference.kind != dungeonDropItemEquipment {
			return
		}
		key := dungeonDropGradeRarityKey{Grade: grade, Rarity: rarity}
		c.genericEquipment[key] = append(c.genericEquipment[key], dungeonDropWeightedItem{
			ItemID: uint32(itemID), Weight: uint32(generationRate),
		})
	}
	for _, token := range document.Tokens {
		switch token.Kind {
		case dnfpvf.TokenInt:
			numbers = append(numbers, token.Int)
		case dnfpvf.TokenString:
			flush()
		}
	}
	// ItemDictionary rows are name-terminated.  A missing final name is not a
	// valid row and intentionally remains ignored, matching the C# parser.
	return nil
}

func dungeonDropExcludedStackablePath(value string) bool {
	value = strings.ToLower(cleanDungeonDropPath(value))
	for _, prefix := range []string{
		"cash/", "quest/", "recipe/", "temp/", "event/", "emblem/", "monstercard/",
	} {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

// dungeonDropStackableSlotRange 返回 stackable 家族在**主背包(list 0)**里的分段。
// 判定本体在 currentPVFItemTargetContainer / currentPVFMainStackableSegment（唯一真源）；
// 这里只保留旧签名给 `ResolveItem` 用。宠物消耗品家族（[feed]/[creature]）的真正容器是
// list 7 189..238，由 currentPVFItemTargetContainer 决定，本函数给的是"误当主背包时"的兜底段。
func dungeonDropStackableSlotRange(stackableType string) (int16, int16) {
	return currentPVFMainStackableSegment(normalizeDungeonDropStackableType(stackableType))
}

func dungeonDropStackablePrefersItemQuickSlots(stackableType string) bool {
	normalized := normalizeDungeonDropStackableType(stackableType)
	if normalized == "" {
		return false
	}
	policy := currentPVFItemPlacementPolicy(dungeonDropItemDefinition{
		Kind: dungeonDropItemStackable, StackableType: normalized,
	})
	return policy.PreferQuickSlots
}

func normalizeDungeonDropStackableType(stackableType string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(stackableType, "`", "")))
}

// DropCatalog lazily derives the item/drop catalog from the same authoritative
// PVF source as the monster catalog. Synthetic tests that do not provide item
// lists therefore keep the existing zero-drop death path until a drop is
// actually requested.
func (c *pvfDungeonMonsterCatalog) DropCatalog() (*pvfDungeonDropCatalog, error) {
	if c == nil || c.source == nil {
		return nil, errDungeonDropSourceRequired
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dropCatalogLoaded {
		c.dropCatalog, c.dropCatalogErr = newPVFDungeonDropCatalog(c.source)
		c.dropCatalogLoaded = true
	}
	return c.dropCatalog, c.dropCatalogErr
}

func parseDungeonMonsterDropPool(document *dnfpvf.Document) []dungeonMonsterDropPoolEntry {
	tokens, ok := document.Section("item")
	if !ok || len(tokens) == 0 {
		return nil
	}
	values := make([]int64, 0, len(tokens))
	for _, token := range tokens {
		if token.Kind == dnfpvf.TokenInt {
			values = append(values, token.Int)
		}
	}
	out := make([]dungeonMonsterDropPoolEntry, 0, len(values)/2)
	for index := 0; index+1 < len(values); index += 2 {
		itemID, weight := values[index], values[index+1]
		if itemID <= 0 || itemID > math.MaxUint32 || weight <= 0 || weight > math.MaxUint32 {
			continue
		}
		out = append(out, dungeonMonsterDropPoolEntry{ItemID: uint32(itemID), Weight: uint32(weight)})
	}
	return out
}

func selectDungeonMonsterDrop(pool []dungeonMonsterDropPoolEntry, roll uint64) (dungeonMonsterDropPoolEntry, bool) {
	var total uint64
	for _, entry := range pool {
		if entry.ItemID == 0 || entry.Weight == 0 || math.MaxUint64-total < uint64(entry.Weight) {
			continue
		}
		total += uint64(entry.Weight)
	}
	if total == 0 {
		return dungeonMonsterDropPoolEntry{}, false
	}
	want := roll % total
	var cumulative uint64
	for _, entry := range pool {
		if entry.ItemID == 0 || entry.Weight == 0 || math.MaxUint64-cumulative < uint64(entry.Weight) {
			continue
		}
		cumulative += uint64(entry.Weight)
		if want < cumulative {
			return entry, true
		}
	}
	return dungeonMonsterDropPoolEntry{}, false
}

func dungeonDropTextCandidates(root, listedPath string) []string {
	clean := cleanDungeonDropPath(listedPath)
	candidates := []string{clean}
	root = cleanDungeonDropPath(root)
	if root != "" && !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(root)+"/") {
		candidates = append(candidates, path.Join(root, clean))
	}
	// The 90 PVF marks revised files with a "(r)" basename prefix while list
	// indexes keep naming the original file; fall back to the revised name
	// only when the original is absent.
	for _, candidate := range append([]string(nil), candidates...) {
		dir, base := path.Split(candidate)
		if base == "" || strings.HasPrefix(strings.ToLower(base), "(r)") {
			continue
		}
		candidates = append(candidates, dir+"(r)"+base)
	}
	return candidates
}

func readDungeonDropText(source dnfpvf.Source, root, listedPath string) (string, string, error) {
	candidates := dungeonDropTextCandidates(root, listedPath)
	var lastErr error
	for _, candidate := range candidates {
		text, err := source.ReadText(candidate)
		if err == nil {
			return candidate, text, nil
		}
		lastErr = err
	}
	return "", "", lastErr
}

func cleanDungeonDropPath(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	value = strings.TrimPrefix(value, "./")
	return strings.TrimPrefix(value, "/")
}

func cloneDungeonMonsterDropPool(values []dungeonMonsterDropPoolEntry) []dungeonMonsterDropPoolEntry {
	return append([]dungeonMonsterDropPoolEntry(nil), values...)
}
