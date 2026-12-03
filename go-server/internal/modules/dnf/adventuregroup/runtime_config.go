package adventuregroup

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

const (
	ShopPointBrave = iota
	ShopPointGlory
	ShopPointPure
	ShopPointTypeCount
)

type ShopProduct struct {
	ItemID               uint32
	RequiredManageLevel  int
	Cost                 uint32
	MonthlyPurchaseLimit uint32
	ResetType            int
}

type ShopCategory struct {
	Index              byte
	MaxPoint           uint32
	ResetPointMonthly  bool
	ExperiencePerPoint uint64
	PointPerExperience uint32
	Products           []ShopProduct
}

type CapsuleConfig struct {
	MinimumExperience uint64
	MaximumExperience uint64
	MaximumCount      uint32
	MinimumLevel      int
	MaximumLevel      int
	GrantedExperience uint32
	UpdateAt          time.Time
}

// MaximumExperience是单个胶囊的容量，MaximumCount才是可累计的胶囊数。
func CapsuleTotalCapacity(config CapsuleConfig) uint64 {
	count := max(uint64(config.MaximumCount), 1)
	if config.MaximumExperience > math.MaxUint64/count {
		return math.MaxUint64
	}
	return config.MaximumExperience * count
}

// 一次最多领取一颗；不足一颗时领取全部完整档位，保留不足一档的余数。
// 预览与扣除使用同一个计划，奖励无法以协议 u32 表示时不消耗库存。
func CapsuleClaimExperience(config CapsuleConfig, accumulated uint64) uint32 {
	_, granted := capsuleClaim(config, accumulated)
	return granted
}

func capsuleClaim(config CapsuleConfig, accumulated uint64) (uint64, uint32) {
	if config.MinimumExperience == 0 || config.MaximumExperience < config.MinimumExperience || config.GrantedExperience == 0 {
		return 0, 0
	}
	steps := min(accumulated, config.MaximumExperience) / config.MinimumExperience
	if steps == 0 || steps > math.MaxUint32/uint64(config.GrantedExperience) {
		return 0, 0
	}
	return steps * config.MinimumExperience, uint32(steps * uint64(config.GrantedExperience))
}

type ExpeditionArea struct {
	Index               byte
	RequiredManageLevel int
	RewardRates         map[uint32]float64
	DesignatedGroups    []string
}

type RuntimeConfig struct {
	Experience                 ExperienceConfig
	CollectionGroups           []CollectionGroup
	ShopCategories             []ShopCategory
	Capsule                    CapsuleConfig
	ExpeditionAreas            []ExpeditionArea
	AttributeIDs               map[string]byte
	AttributeAliases           map[byte][]byte
	AttributeGroups            map[string][]string
	CharacterAttributes        map[[2]byte][]string
	AttributeRewardRates       []float64
	PartyMemberRewardRates     []float64
	ExpeditionExtraRate        float64
	RotationDays               int
	DayDungeonCharacterBonuses map[int]int64
}

func (c RuntimeConfig) Clone() RuntimeConfig {
	out := c
	out.Experience.Costs = append([]uint64(nil), c.Experience.Costs...)
	out.DayDungeonCharacterBonuses = make(map[int]int64, len(c.DayDungeonCharacterBonuses))
	for level, bonus := range c.DayDungeonCharacterBonuses {
		out.DayDungeonCharacterBonuses[level] = bonus
	}
	out.CollectionGroups = make([]CollectionGroup, len(c.CollectionGroups))
	for i, group := range c.CollectionGroups {
		out.CollectionGroups[i] = group
		out.CollectionGroups[i].Transfers = append([][2]byte(nil), group.Transfers...)
	}
	out.ShopCategories = make([]ShopCategory, len(c.ShopCategories))
	for i, category := range c.ShopCategories {
		out.ShopCategories[i] = category
		out.ShopCategories[i].Products = append([]ShopProduct(nil), category.Products...)
	}
	out.ExpeditionAreas = make([]ExpeditionArea, len(c.ExpeditionAreas))
	for i, area := range c.ExpeditionAreas {
		out.ExpeditionAreas[i] = area
		out.ExpeditionAreas[i].RewardRates = make(map[uint32]float64, len(area.RewardRates))
		for duration, rate := range area.RewardRates {
			out.ExpeditionAreas[i].RewardRates[duration] = rate
		}
		out.ExpeditionAreas[i].DesignatedGroups = append([]string(nil), area.DesignatedGroups...)
	}
	out.AttributeIDs = make(map[string]byte, len(c.AttributeIDs))
	for key, value := range c.AttributeIDs {
		out.AttributeIDs[key] = value
	}
	out.AttributeGroups = make(map[string][]string, len(c.AttributeGroups))
	out.AttributeAliases = make(map[byte][]byte, len(c.AttributeAliases))
	for key, values := range c.AttributeAliases {
		out.AttributeAliases[key] = append([]byte(nil), values...)
	}
	for key, values := range c.AttributeGroups {
		out.AttributeGroups[key] = append([]string(nil), values...)
	}
	out.CharacterAttributes = make(map[[2]byte][]string, len(c.CharacterAttributes))
	for key, values := range c.CharacterAttributes {
		out.CharacterAttributes[key] = append([]string(nil), values...)
	}
	out.AttributeRewardRates = append([]float64(nil), c.AttributeRewardRates...)
	out.PartyMemberRewardRates = append([]float64(nil), c.PartyMemberRewardRates...)
	return out
}

func (c RuntimeConfig) Shop(index byte) (ShopCategory, bool) {
	for _, category := range c.ShopCategories {
		if category.Index == index {
			copy := category
			copy.Products = append([]ShopProduct(nil), category.Products...)
			return copy, true
		}
	}
	return ShopCategory{}, false
}

func (c RuntimeConfig) Area(index byte) (ExpeditionArea, bool) {
	for _, area := range c.ExpeditionAreas {
		if area.Index == index {
			copy := area
			copy.DesignatedGroups = append([]string(nil), area.DesignatedGroups...)
			copy.RewardRates = make(map[uint32]float64, len(area.RewardRates))
			for duration, rate := range area.RewardRates {
				copy.RewardRates[duration] = rate
			}
			return copy, true
		}
	}
	return ExpeditionArea{}, false
}

// AreaAttributes resolves the PVF rotation deterministically from the UTC+8
// calendar day. Group order comes from the PVF, and duplicate attributes are
// skipped just like the client's uniqueness presentation.
func (c RuntimeConfig) AreaAttributes(index byte, now time.Time) []byte {
	area, ok := c.Area(index)
	if !ok {
		return nil
	}
	rotationDays := c.RotationDays
	if rotationDays <= 0 {
		rotationDays = 1
	}
	local := now.In(adventureGroupCalendarLocation)
	day := int(local.Unix() / int64(24*time.Hour) / int64(rotationDays))
	out := make([]byte, 0, len(area.DesignatedGroups))
	seen := make(map[byte]struct{}, len(area.DesignatedGroups))
	for offset, groupName := range area.DesignatedGroups {
		if id, exists := c.AttributeIDs[normalizedPVFName(groupName)]; exists {
			if _, duplicate := seen[id]; !duplicate {
				seen[id] = struct{}{}
				out = append(out, id)
			}
			continue
		}
		group := c.AttributeGroups[normalizedPVFName(groupName)]
		if len(group) == 0 {
			if id, exists := c.AttributeIDs[normalizedPVFName(groupName)]; exists {
				group = []string{groupName}
				_ = id
			}
		}
		if len(group) == 0 {
			continue
		}
		for attempt := 0; attempt < len(group); attempt++ {
			name := group[(day+int(index)+offset+attempt)%len(group)]
			id, exists := c.AttributeIDs[normalizedPVFName(name)]
			if !exists {
				continue
			}
			if _, duplicate := seen[id]; duplicate {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
			break
		}
	}
	return out
}

func (c RuntimeConfig) ExpeditionReward(areaIndex byte, durationSeconds uint32, members []ExpeditionMemberInput, now time.Time) (uint32, bool) {
	area, ok := c.Area(areaIndex)
	if !ok || len(members) == 0 || len(members) >= len(c.PartyMemberRewardRates) || len(c.AttributeRewardRates) == 0 || c.ExpeditionExtraRate <= 0 {
		return 0, false
	}
	rate, ok := area.RewardRates[durationSeconds]
	if !ok || rate <= 0 {
		return 0, false
	}
	designated := c.AreaAttributes(areaIndex, now)
	partyAttributes := make(map[byte]struct{})
	for _, member := range members {
		if member.Level <= 0 {
			return 0, false
		}
		attributes := c.CharacterAttributes[[2]byte{member.Job, member.GrowType}]
		for _, name := range attributes {
			if id, exists := c.AttributeIDs[normalizedPVFName(name)]; exists {
				partyAttributes[id] = struct{}{}
			}
		}
	}
	matched := 0
	for _, wanted := range designated {
		_, found := partyAttributes[wanted]
		for _, alias := range c.AttributeAliases[wanted] {
			if _, present := partyAttributes[alias]; present {
				found = true
				break
			}
		}
		if found {
			matched++
		}
	}
	if matched >= len(c.AttributeRewardRates) {
		matched = len(c.AttributeRewardRates) - 1
	}
	// Current-client 0x03BF3500 uses SSE single precision, rounds the product
	// before applying extra rate, then truncates again. Character level does
	// not participate in the amount; it remains an eligibility check above.
	product := float32(rate) * float32(c.PartyMemberRewardRates[len(members)])
	product = product * float32(c.AttributeRewardRates[matched])
	rounded := math.Trunc(float64(product + float32(0.5)))
	value := math.Trunc(float64(float32(rounded) * float32(c.ExpeditionExtraRate)))
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	if value > math.MaxUint32 {
		return math.MaxUint32, true
	}
	return uint32(value), true
}

type ExpeditionMemberInput struct {
	Level    int
	Job      byte
	GrowType byte
}

func loadRuntimeConfig(ctx context.Context, source dnfpvf.Source) (RuntimeConfig, error) {
	systemText, err := source.ReadText(AdventureSystem2018Path)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("read dnf adventure-group PVF %q: %w", AdventureSystem2018Path, err)
	}
	systemDoc, err := dnfpvf.Parse(AdventureSystem2018Path, systemText)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("parse dnf adventure-group PVF %q: %w", AdventureSystem2018Path, err)
	}
	expeditionText, err := source.ReadText(ExpeditionSystemPath)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("read dnf adventure-group PVF %q: %w", ExpeditionSystemPath, err)
	}
	expeditionDoc, err := dnfpvf.Parse(ExpeditionSystemPath, expeditionText)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("parse dnf adventure-group PVF %q: %w", ExpeditionSystemPath, err)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return RuntimeConfig{}, err
		}
	}
	shops, err := parseShopCategories(systemDoc)
	if err != nil {
		return RuntimeConfig{}, err
	}
	capsule, err := parseCapsule(systemDoc)
	if err != nil {
		return RuntimeConfig{}, err
	}
	areas, err := parseExpeditionAreas(expeditionDoc)
	if err != nil {
		return RuntimeConfig{}, err
	}
	dayDungeonBonuses, err := parseDayDungeonCharacterBonuses(systemDoc)
	if err != nil {
		return RuntimeConfig{}, err
	}
	experience, err := parseExperienceConfig(systemDoc)
	if err != nil {
		return RuntimeConfig{}, err
	}
	config := RuntimeConfig{
		Experience:                 experience,
		DayDungeonCharacterBonuses: dayDungeonBonuses,
		CollectionGroups:           parseCollectionGroups(systemDoc),
		ShopCategories:             shops,
		Capsule:                    capsule,
		ExpeditionAreas:            areas,
		AttributeIDs:               parseAttributeIDs(expeditionDoc),
		AttributeAliases:           parseAttributeAliases(expeditionDoc),
		AttributeGroups:            parseAttributeGroups(expeditionDoc),
		CharacterAttributes:        parseCharacterAttributes(expeditionDoc),
		RotationDays:               int(firstSectionInt(expeditionDoc, "area attribute rotation period")),
	}
	config.AttributeRewardRates, err = sectionFloats(expeditionDoc, "attribute achieve rate")
	if err != nil || len(config.AttributeRewardRates) == 0 {
		return RuntimeConfig{}, fmt.Errorf("%w: %s [attribute achieve rate]", ErrTableMalformed, ExpeditionSystemPath)
	}
	config.PartyMemberRewardRates, err = sectionFloats(expeditionDoc, "party member rate")
	if err != nil || len(config.PartyMemberRewardRates) < 5 {
		return RuntimeConfig{}, fmt.Errorf("%w: %s [party member rate]", ErrTableMalformed, ExpeditionSystemPath)
	}
	extraRates, err := sectionFloats(expeditionDoc, "extra rate")
	if err != nil || len(extraRates) != 1 {
		return RuntimeConfig{}, fmt.Errorf("%w: %s [extra rate]", ErrTableMalformed, ExpeditionSystemPath)
	}
	config.ExpeditionExtraRate = extraRates[0]
	if len(config.AttributeIDs) == 0 || len(config.AttributeGroups) == 0 || len(config.CharacterAttributes) == 0 {
		return RuntimeConfig{}, fmt.Errorf("%w: %s attribute configuration", ErrTableMalformed, ExpeditionSystemPath)
	}
	return config, nil
}

func parseShopCategories(doc *dnfpvf.Document) ([]ShopCategory, error) {
	var categories []ShopCategory
	for index := 0; index < len(doc.Sections); index++ {
		if !strings.EqualFold(strings.TrimSpace(doc.Sections[index].Name), "shop") {
			continue
		}
		end := index + 1
		for end < len(doc.Sections) && !strings.EqualFold(strings.TrimSpace(doc.Sections[end].Name), "/shop") {
			end++
		}
		category := ShopCategory{}
		for cursor := index + 1; cursor < end; cursor++ {
			section := doc.Sections[cursor]
			tokens := sectionTokens(doc, section)
			switch normalizedPVFName(section.Name) {
			case "index":
				category.Index = byte(firstInt(tokens))
			case "max shop point":
				category.MaxPoint = uint32(firstInt(tokens))
			case "reset point":
				category.ResetPointMonthly = true
			case "exp to get shop point":
				values := ints(tokens)
				if len(values) == 2 && values[0] > 0 && values[1] > 0 {
					category.ExperiencePerPoint = uint64(values[0])
					category.PointPerExperience = uint32(values[1])
				}
			case "adventurer shop purchase info":
				values := ints(tokens)
				if len(values)%5 != 0 {
					return nil, fmt.Errorf("%w: %s shop=%d purchase integers=%d", ErrTableMalformed, AdventureSystem2018Path, category.Index, len(values))
				}
				for offset := 0; offset < len(values); offset += 5 {
					if values[offset] <= 0 || values[offset+1] < 0 || values[offset+2] <= 0 || values[offset+3] <= 0 {
						return nil, fmt.Errorf("%w: %s shop=%d purchase row=%d", ErrTableMalformed, AdventureSystem2018Path, category.Index, offset/5)
					}
					category.Products = append(category.Products, ShopProduct{
						ItemID:               uint32(values[offset]),
						RequiredManageLevel:  int(values[offset+1]),
						Cost:                 uint32(values[offset+2]),
						MonthlyPurchaseLimit: uint32(values[offset+3]),
						ResetType:            int(values[offset+4]),
					})
				}
			}
		}
		if len(category.Products) > 0 {
			categories = append(categories, category)
		}
		index = end
	}
	sort.Slice(categories, func(i, j int) bool { return categories[i].Index < categories[j].Index })
	if len(categories) < ShopPointTypeCount {
		return nil, fmt.Errorf("%w: %s shop categories=%d", ErrTableEmpty, AdventureSystem2018Path, len(categories))
	}
	return categories, nil
}

func parseCapsule(doc *dnfpvf.Document) (CapsuleConfig, error) {
	config := CapsuleConfig{
		MinimumExperience: uint64(firstSectionInt(doc, "capsule need minimum exp")),
		MaximumExperience: uint64(firstSectionInt(doc, "capsule max exp")),
		MaximumCount:      uint32(firstSectionInt(doc, "capsule max count")),
		MinimumLevel:      int(firstSectionInt(doc, "capsule limit level min")),
		MaximumLevel:      int(firstSectionInt(doc, "capsule limit level max")),
		GrantedExperience: uint32(firstSectionInt(doc, "capsule give exp")),
	}
	tokens, _ := doc.Section("capsule update date")
	if len(tokens) == 1 && tokens[0].Kind == dnfpvf.TokenString {
		config.UpdateAt, _ = time.ParseInLocation("2006-01-02 15:04:05", tokens[0].Value, adventureGroupCalendarLocation)
	}
	if config.MinimumExperience == 0 || config.MaximumExperience < config.MinimumExperience ||
		config.MaximumCount == 0 || config.MinimumLevel <= 0 || config.MaximumLevel < config.MinimumLevel ||
		config.GrantedExperience == 0 {
		return CapsuleConfig{}, fmt.Errorf("%w: %s capsule configuration", ErrTableMalformed, AdventureSystem2018Path)
	}
	return config, nil
}

func parseExpeditionAreas(doc *dnfpvf.Document) ([]ExpeditionArea, error) {
	var areas []ExpeditionArea
	for index := 0; index < len(doc.Sections); index++ {
		if normalizedPVFName(doc.Sections[index].Name) != "area" {
			continue
		}
		end := index + 1
		for end < len(doc.Sections) && normalizedPVFName(doc.Sections[end].Name) != "/area" {
			end++
		}
		area := ExpeditionArea{RewardRates: make(map[uint32]float64)}
		for cursor := index + 1; cursor < end; cursor++ {
			section := doc.Sections[cursor]
			tokens := sectionTokens(doc, section)
			switch normalizedPVFName(section.Name) {
			case "index":
				area.Index = byte(firstInt(tokens))
			case "required level":
				area.RequiredManageLevel = int(firstInt(tokens))
			case "designated attribute":
				for _, token := range tokens {
					if token.Kind == dnfpvf.TokenString {
						area.DesignatedGroups = append(area.DesignatedGroups, token.Value)
					}
				}
			case "reward info":
				if len(tokens)%2 != 0 {
					return nil, fmt.Errorf("%w: %s area=%d reward tokens=%d", ErrTableMalformed, ExpeditionSystemPath, area.Index, len(tokens))
				}
				for offset := 0; offset < len(tokens); offset += 2 {
					hours, rate := tokenNumber(tokens[offset]), tokenNumber(tokens[offset+1])
					if hours <= 0 || rate <= 0 {
						return nil, fmt.Errorf("%w: %s area=%d reward row=%d", ErrTableMalformed, ExpeditionSystemPath, area.Index, offset/2)
					}
					area.RewardRates[uint32(hours*3600)] = rate
				}
			}
		}
		if area.Index > 0 && area.RequiredManageLevel > 0 && len(area.RewardRates) > 0 {
			areas = append(areas, area)
		}
		index = end
	}
	sort.Slice(areas, func(i, j int) bool { return areas[i].Index < areas[j].Index })
	if len(areas) == 0 {
		return nil, fmt.Errorf("%w: %s expedition areas", ErrTableEmpty, ExpeditionSystemPath)
	}
	return areas, nil
}

func parseAttributeIDs(doc *dnfpvf.Document) map[string]byte {
	out := make(map[string]byte)
	tokens, _ := doc.Section("attribute data")
	for index := 0; index+1 < len(tokens); {
		if tokens[index].Kind != dnfpvf.TokenInt || tokens[index+1].Kind != dnfpvf.TokenString {
			index++
			continue
		}
		id := tokens[index].Int
		name := normalizedPVFName(tokens[index+1].Value)
		if id > 0 && id <= math.MaxUint8 {
			out[name] = byte(id)
		}
		index += 2
		for index < len(tokens) && tokens[index].Kind != dnfpvf.TokenInt {
			index++
		}
		if index < len(tokens) {
			index++
		}
	}
	return out
}

// Attribute descriptors can name an allowed group (PVF ID255 GROUP C ALLOW).
// Keep that descriptor as one wire rule and resolve its members for rewards.
func parseAttributeAliases(doc *dnfpvf.Document) map[byte][]byte {
	out := make(map[byte][]byte)
	ids, groups := parseAttributeIDs(doc), parseAttributeGroups(doc)
	tokens, _ := doc.Section("attribute data")
	for index := 0; index+3 < len(tokens); index += 4 {
		if tokens[index].Kind != dnfpvf.TokenInt || tokens[index+2].Kind != dnfpvf.TokenString {
			continue
		}
		id := tokens[index].Int
		if id <= 0 || id > math.MaxUint8 {
			continue
		}
		for _, name := range groups[normalizedPVFName(tokens[index+2].Value)] {
			if alias, found := ids[normalizedPVFName(name)]; found {
				out[byte(id)] = append(out[byte(id)], alias)
			}
		}
	}
	return out
}

func parseAttributeGroups(doc *dnfpvf.Document) map[string][]string {
	out := make(map[string][]string)
	for _, section := range doc.Sections {
		if normalizedPVFName(section.Name) != "group" {
			continue
		}
		tokens := sectionTokens(doc, section)
		if len(tokens) < 2 || tokens[0].Kind != dnfpvf.TokenString {
			continue
		}
		key := normalizedPVFName(tokens[0].Value)
		for _, token := range tokens[1:] {
			if token.Kind == dnfpvf.TokenString {
				out[key] = append(out[key], token.Value)
			}
		}
	}
	return out
}

func parseCharacterAttributes(doc *dnfpvf.Document) map[[2]byte][]string {
	out := make(map[[2]byte][]string)
	tokens, _ := doc.Section("character attribute")
	for index := 0; index+5 < len(tokens); index += 6 {
		if tokens[index].Kind != dnfpvf.TokenInt || tokens[index+1].Kind != dnfpvf.TokenInt {
			continue
		}
		key := [2]byte{byte(tokens[index].Int), byte(tokens[index+1].Int)}
		for _, token := range tokens[index+3 : index+6] {
			if token.Kind == dnfpvf.TokenString {
				out[key] = append(out[key], token.Value)
			}
		}
	}
	return out
}

func sectionTokens(doc *dnfpvf.Document, section dnfpvf.Section) []dnfpvf.Token {
	if doc == nil || section.Start < 0 || section.End > len(doc.Tokens) || section.Start > section.End {
		return nil
	}
	return doc.Tokens[section.Start:section.End]
}

func firstSectionInt(doc *dnfpvf.Document, name string) int64 {
	tokens, _ := doc.Section(name)
	return firstInt(tokens)
}

func firstInt(tokens []dnfpvf.Token) int64 {
	for _, token := range tokens {
		if token.Kind == dnfpvf.TokenInt {
			return token.Int
		}
	}
	return 0
}

func ints(tokens []dnfpvf.Token) []int64 {
	values := make([]int64, 0, len(tokens))
	for _, token := range tokens {
		if token.Kind == dnfpvf.TokenInt {
			values = append(values, token.Int)
		}
	}
	return values
}

func sectionFloats(doc *dnfpvf.Document, name string) ([]float64, error) {
	tokens, ok := doc.Section(name)
	if !ok {
		return nil, ErrTableEmpty
	}
	values := make([]float64, 0, len(tokens))
	for _, token := range tokens {
		value := tokenNumber(token)
		if value <= 0 {
			return nil, ErrTableMalformed
		}
		values = append(values, value)
	}
	return values, nil
}

func tokenNumber(token dnfpvf.Token) float64 {
	switch token.Kind {
	case dnfpvf.TokenInt:
		return float64(token.Int)
	case dnfpvf.TokenFloat:
		return token.Float
	default:
		return 0
	}
}

func normalizedPVFName(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
