package dnfbridge

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	"longheng.io/server/internal/modules/dnf/progression"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

const currentGoldenGrowthCapsuleAction = 190

// The public capsule declares [levelUpByTable] 1 10 85. Read the absolute
// target and eligibility from the same STK the client uses.
func currentGoldenGrowthDefinition(id int64, doc *dnfpvf.Document) (inventory.LevelUpTicketDefinition, time.Time, error) {
	d := inventory.LevelUpTicketDefinition{ItemID: id, MaximumGain: 1}
	reject := inventory.ErrLevelUpTicket
	if id != inventory.GoldenGrowthCapsuleItemID || doc == nil {
		return d, time.Time{}, reject
	}
	d.PVFPath = doc.Path
	seen := make(map[string]bool)
	for _, section := range doc.Sections {
		name := strings.ToLower(strings.TrimSpace(section.Name))
		if strings.HasPrefix(name, "/") {
			continue
		}
		switch name {
		case "stackable type", "attach type", "action type", "increase status type", "maximum level", "minimum level", "usable job", "action usable place", "expiration date":
			if seen[name] {
				return d, time.Time{}, fmt.Errorf("黄金成长胶囊的 PVF 段重复：%s", name)
			}
			seen[name] = true
		case "name", "name2", "explain", "flavor text", "grade", "rarity", "icon", "icon mark", "item group name",
			"item category", "move wav", "use wav", "weight", "display exp up result level", "display new area ui",
			"need material", "price", "daily purchase limit", "reset daily purchase item", "npc gift disallowance", "stack limit":
			// Item metadata and shop restrictions do not charge materials again at use.
		default:
			return d, time.Time{}, fmt.Errorf("黄金成长胶囊尚未核验的 PVF 段：%s", name)
		}
	}
	kind, _ := doc.Section("stackable type")
	if len(kind) == 0 || len(kind) > 2 || kind[0].Value != "[etc]" ||
		(len(kind) == 2 && (kind[1].Kind != dnfpvf.TokenInt || kind[1].Int != 0)) {
		return d, time.Time{}, reject
	}
	for field, value := range map[string]string{
		"attach type": "[account]", "action type": "[jumping lv]", "action usable place": "[seria room]",
	} {
		tokens, _ := doc.Section(field)
		if len(tokens) != 1 || tokens[0].Value != value {
			return d, time.Time{}, reject
		}
	}
	increase, _ := doc.Section("increase status type")
	if len(increase) != 4 || increase[0].Value != "[levelUpByTable]" {
		return d, time.Time{}, reject
	}
	for _, token := range increase[1:] {
		if token.Kind != dnfpvf.TokenInt || token.Int < 1 || token.Int > currentAdventureCharacterLevelCap {
			return d, time.Time{}, reject
		}
	}
	d.MinimumLevel, d.MaximumLevel, d.TargetLevel = int(increase[1].Int), int(increase[2].Int), int(increase[3].Int)
	if d.MinimumLevel > d.MaximumLevel || d.MaximumLevel >= d.TargetLevel {
		return d, time.Time{}, reject
	}
	for field, level := range map[string]int{"minimum level": d.MinimumLevel, "maximum level": d.MaximumLevel} {
		tokens, found := doc.Section(field)
		if !found && field == "minimum level" {
			continue
		}
		if len(tokens) != 1 || tokens[0].Kind != dnfpvf.TokenInt || tokens[0].Int != int64(level) {
			return d, time.Time{}, reject
		}
	}
	d.Jobs = doc.Texts("usable job")
	jobs, _ := doc.Section("usable job")
	if len(d.Jobs) == 0 || len(d.Jobs) != len(jobs) {
		return d, time.Time{}, reject
	}
	d.Places = []string{"[seria room]"}
	deadline, err := parseCurrentPVFExpirationDate(doc)
	if expires, found := doc.Section("expiration date"); found && (len(expires) != 1 || deadline.IsZero()) {
		return d, time.Time{}, reject
	}
	return d, deadline, err
}

func (s *Service) handleCurrentGoldenGrowthCapsuleUse(p *gameSession, body []byte) (bool, error) {
	if len(body) != 19 || binary.LittleEndian.Uint32(body[7:11]) != currentGoldenGrowthCapsuleAction {
		return false, nil
	}
	if p == nil || p.selectedCharacterID == 0 {
		return true, nil
	}
	op := uint16(dnfenum.CmdPacketUseStackableAction)
	slot, list := int16(binary.LittleEndian.Uint16(body)), body[2]
	branch := binary.LittleEndian.Uint32(body[11:15])
	reject := func(reason any) (bool, error) {
		s.logGameEvent(p, "game-golden-growth-capsule-rejected", "slot", slot, "branch", branch, "reason", reason)
		return true, s.sendGameUpperRawClass(p, op, inventory.BuildStackableActionFailure(slot, list, currentGoldenGrowthCapsuleAction, 1), 1)
	}
	if slot < 0 || list != repo.MainInventoryListType || branch > 15 ||
		binary.LittleEndian.Uint32(body[3:7]) != 0 || binary.LittleEndian.Uint32(body[15:19]) != 0 {
		return reject("请求参数无效")
	}
	identity, bound := s.boundGameSessionCharacterSnapshot(p)
	if !bound || identity.generation == 0 {
		return reject("角色未绑定")
	}
	g, ok := s.repositoryGroup()
	if !ok || g.CharacterSettlement == nil || g.Inventory == nil {
		return reject("角色仓储不可用")
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	release, err := s.reserveCurrentGuildParticipants(ctx, []boundGameSessionCharacter{identity})
	if err != nil {
		return reject(err)
	}
	defer release()
	id := strconv.Itoa(int(identity.character))
	bag, found, err := g.Inventory.Load(ctx, id)
	if err != nil || !found || bag.CharacterID != id {
		return reject("来源背包不可用")
	}
	stack := bag.Slots[currentCeraShopInventorySlotKey(list, slot)]
	if stack.ItemID != inventory.GoldenGrowthCapsuleItemID || stack.Count <= 0 {
		return reject("槽位没有黄金成长胶囊")
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil || items == nil || items.source == nil {
		return reject("当前 PVF 不可用")
	}
	item, err := items.ResolveItem(uint32(stack.ItemID))
	if err != nil || item.Kind != dungeonDropItemStackable {
		return reject("当前 PVF 缺少胶囊")
	}
	doc, err := parseDungeonCardPVFDocument(items.source, item.PVFPath)
	if err != nil {
		return reject(err)
	}
	definition, deadline, err := currentGoldenGrowthDefinition(stack.ItemID, doc)
	if err != nil {
		return reject(err)
	}
	options := inventory.GoldenGrowthCapsuleOptions{Branch: byte(branch)}
	if branch != 0 {
		options.Profiles, options.Skills, err = s.currentProfessionResources(ctx)
		if err != nil {
			return reject(err)
		}
	}
	tables, err := progression.Load(ctx, items.source)
	if err != nil {
		return reject(err)
	}
	if !p.townMu.TryLock() {
		return reject("城镇场景正在变更")
	}
	if !p.dungeon.mu.TryLock() {
		p.townMu.Unlock()
		return reject("场景正在变更")
	}
	if !s.pvpMu.TryLock() {
		p.dungeon.mu.Unlock()
		p.townMu.Unlock()
		return reject("决斗场状态正在变更")
	}
	result, err := func() (inventory.LevelUpTicketResult, error) {
		defer s.pvpMu.Unlock()
		defer p.dungeon.mu.Unlock()
		defer p.townMu.Unlock()
		if p.pvpRoom != nil {
			return inventory.LevelUpTicketResult{}, fmt.Errorf("决斗房间内不能使用胶囊")
		}
		for _, queued := range s.pvpMatching {
			if queued != nil && queued.member != nil && queued.member.session == p {
				return inventory.LevelUpTicketResult{}, fmt.Errorf("决斗匹配期间不能使用胶囊")
			}
		}
		area, known := s.townArea(int64(p.townPositionSnapshot.TownID), int64(p.townPositionSnapshot.AreaID))
		if p.dungeon.runtime != nil || p.townSceneReadyCharacterID != identity.character ||
			!p.townPositionSnapshot.PositionValid || !known || !townMapPathLooksLikeSeria(area.MapPath) {
			return inventory.LevelUpTicketResult{}, fmt.Errorf("黄金成长胶囊仅可在赛丽亚房间使用")
		}
		now := s.gameplayNow()
		options.SourceUsable = func(held repo.ItemStack) bool {
			return (deadline.IsZero() || now.Before(deadline)) && !currentDungeonDiscardStackExpired(held, now)
		}
		req := inventory.LevelUpTicketRequest{
			AccountID: s.accountIDForSession(p), CharacterID: id, SlotIndex: slot,
			LevelCap: currentAdventureCharacterLevelCap, Definition: definition,
			Revalidate: func() bool { return s.boundGameSessionCharacterCurrent(identity) && p.dungeon.runtime == nil },
		}
		return inventory.ApplyGoldenGrowthCapsule(ctx, g, tables, req, options, now)
	}()
	if err != nil {
		return reject(err)
	}
	s.logGameEvent(p, "game-golden-growth-capsule-committed", "character_id", id, "level", result.Character.Level,
		"grow_type", result.Character.Stats["grow_type"], "remaining", result.Remaining)
	if err := s.sendGameUpperRawClass(p, op, inventory.BuildStackableActionAck(slot, list, currentGoldenGrowthCapsuleAction), 1); err != nil {
		return true, err
	}
	if err := s.sendSelectedIncrementalItemSlotRefreshes(p, "golden_growth_capsule", []alignedcmd.ItemSlotRefresh{{ListType: list, SlotIndex: slot}}); err != nil {
		return true, err
	}
	if err := s.sendCurrentLevelUpTicketActorRefresh(ctx, p, identity, result); err != nil {
		return true, err
	}
	if err := s.sendGameUpperRawClass(p, currentDungeonCharacterStateMsgID, buildCurrentFinishLoadingCharacterStateBody(result.Character, result.Skill.Points), 0); err != nil {
		return true, err
	}
	if !s.boundGameSessionCharacterCurrent(identity) {
		return true, fmt.Errorf("胶囊提交后的角色绑定已变化")
	}
	return true, s.sendCommittedDarkKnightSkillRefresh(p, result.Character, result.Skill, "golden_growth_capsule")
}
