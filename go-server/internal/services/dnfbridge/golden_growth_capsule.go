package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	"longheng.io/server/internal/modules/dnf/itemexpiration"
	"longheng.io/server/internal/modules/dnf/progression"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// 黄金成长胶囊（宇尤的黄金成长胶囊，490702738）用 class1/op515
// （CmdPacketUseStackableAction）的专用动作号 190。普通升级券的 op418 不是这个入口。
//
// 请求体固定 19 字节：
//
//	+0  i16  来源背包槽位
//	+2  u8   来源列表，只接受主背包 0
//	+3  u32  保留值，必须 0
//	+7  u32  动作号 190
//	+11 u32  职业分支选择（不是目标等级），先按完整 u32 检查 0..15 再转 byte
//	+15 u32  保留值，必须 0
//
// 成功应答沿用 [1:u8][slot:u16][list:u8][action:u32]，即
// inventory.BuildStackableActionAck(slot, list, 190)。失败用同一形状的动作失败包，
// 不借用其它升级券的成功包——客户端把成功应答当成「已消耗一枚」。
const (
	currentGoldenGrowthCapsuleActionIndex   uint32 = 190
	currentGoldenGrowthCapsuleBodySize             = 19
	currentGoldenGrowthCapsuleFailureCode   byte   = 1
	currentGoldenGrowthCapsuleMaximumBranch uint32 = 15
	currentGoldenGrowthCapsuleActionType           = "[jumping lv]"
	currentGoldenGrowthCapsuleIncreaseTag          = "[levelUpByTable]"
)

type currentGoldenGrowthCapsuleRequest struct {
	SourceSlotIndex int16
	ListType        byte
	ActionIndex     uint32
	Branch          uint32
	ReservedValid   bool
}

// decodeGoldenGrowthCapsuleFrame 只核这条 19 字节动作帧的形状，不限定动作号。
//
// 客户端发送端的动作号取自道具定义的 +0x444（PVF 加载期由 token 决定），发送点没有常量，
// 所以服务端不能把某一个数字当成唯一事实。动作号由调用方决定怎么用：
// 登记号走 decodeCurrentGoldenGrowthCapsuleRequest，未登记号走 PVF 反查后的兜底。
func decodeGoldenGrowthCapsuleFrame(body []byte) (currentGoldenGrowthCapsuleRequest, bool) {
	if len(body) != currentGoldenGrowthCapsuleBodySize {
		return currentGoldenGrowthCapsuleRequest{}, false
	}
	r := currentGoldenGrowthCapsuleRequest{
		SourceSlotIndex: int16(binary.LittleEndian.Uint16(body[0:2])),
		ListType:        body[2],
		ActionIndex:     binary.LittleEndian.Uint32(body[7:11]),
		Branch:          binary.LittleEndian.Uint32(body[11:15]),
	}
	if r.ActionIndex == 0 {
		return currentGoldenGrowthCapsuleRequest{}, false
	}
	// 保留位先于动作号一律核完；分支值按完整 u32 检查，避免 257 被截断成 1。
	r.ReservedValid = binary.LittleEndian.Uint32(body[3:7]) == 0 &&
		binary.LittleEndian.Uint32(body[15:19]) == 0 &&
		r.Branch <= currentGoldenGrowthCapsuleMaximumBranch
	return r, true
}

func decodeCurrentGoldenGrowthCapsuleRequest(body []byte) (currentGoldenGrowthCapsuleRequest, bool) {
	r, ok := decodeGoldenGrowthCapsuleFrame(body)
	if !ok || r.ActionIndex != currentGoldenGrowthCapsuleActionIndex {
		return currentGoldenGrowthCapsuleRequest{}, false
	}
	return r, true
}

// currentGoldenGrowthCapsuleSections 是这枚胶囊已核实的段白名单。
// 出现白名单外的段说明 PVF 多了尚未核验的使用条件，必须明确拒绝并记录原因，
// 不能忽略后照常升级。
var currentGoldenGrowthCapsuleSections = map[string]struct{}{
	"name": {}, "name2": {}, "explain": {}, "flavor text": {},
	"grade": {}, "rarity": {}, "usable job": {}, "impossible jobs": {},
	"attach type": {}, "icon": {}, "icon mark": {}, "stackable type": {},
	"item group name": {}, "item category": {}, "move wav": {}, "use wav": {},
	"weight": {}, "maximum level": {}, "minimum level": {},
	"expiration date": {}, "usable expired item": {},
	"action type": {}, "increase status type": {}, "action usable place": {},
	"display exp up result level": {}, "display new area ui": {},
	// 顶层 [need material] 与 [price]/[daily purchase limit] 都是商店侧数值：
	// 使用胶囊时不再二次扣材料，也不改金币。
	"need material": {}, "price": {}, "daily purchase limit": {}, "reset daily purchase item": {},
	"npc gift disallowance": {}, "stack limit": {},
	// 本服私有扩展，与 op418 升级券的 [private level target] 同一惯例：
	// 出现时覆盖 [levelUpByTable] 的第三个数（绝对目标等级）。
	"private level target": {},
}

// currentGoldenGrowthCapsuleTargetPolicy 是本服的运营目标等级覆盖表。
//
// 它只对「已核实、且运营决定把目标拉高到本服等级上限」的道具生效，不改写任何其它字段：
// 覆盖值必须高于 PVF 的使用区间上限且不超过等级上限，否则整件道具直接拒绝（不静默回落）。
// PVF 自身写了 `[private level target]` 时以 PVF 为准，本表不覆盖。
//
// 规范做法仍是把 PVF 的 `[levelUpByTable]` 与 `[explain]` 一起改掉（见
// 01-说明文档\宇尤黄金成长胶囊-修复实施-20261119.md 的 PVF 补丁段）；本表是来不及改
// PVF 时的服务端兜底，代价是客户端道具说明里的「Lv85」文案不会跟着变。
var currentGoldenGrowthCapsuleTargetPolicy = map[int64]int{
	// 宇尤的黄金成长胶囊：PVF 原文是 1 10 85，本服运营要求升到 90。
	490702738: 90,
}

// currentGoldenGrowthDefinition 只接受已核实的 `[etc]`、`[jumping lv]` 和四个 token 的
// `[levelUpByTable]` 结构。目标必须高于使用区间上限且不超过本服等级上限；
// 必须声明职业适用范围与赛丽亚房间。
func currentGoldenGrowthDefinition(id int64, path string, doc *dnfpvf.Document, levelCap int) (inventory.GoldenGrowthCapsuleDefinition, error) {
	d := inventory.GoldenGrowthCapsuleDefinition{ItemID: id, PVFPath: path}
	if doc == nil {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	for _, section := range doc.Sections {
		name := strings.ToLower(strings.TrimSpace(section.Name))
		name = strings.TrimSpace(strings.TrimPrefix(name, "/"))
		if _, allowed := currentGoldenGrowthCapsuleSections[name]; !allowed {
			return d, fmt.Errorf("黄金成长胶囊尚未核验的PVF段：%s", section.Name)
		}
	}
	kind, found := doc.Section("stackable type")
	if !found || len(kind) < 1 || len(kind) > 2 || !strings.EqualFold(strings.TrimSpace(kind[0].Value), "[etc]") {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	if len(kind) == 2 && (kind[1].Kind != dnfpvf.TokenInt || (kind[1].Int != 0 && kind[1].Int != 1)) {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	action, found := doc.Section("action type")
	if !found || len(action) != 1 || !strings.EqualFold(strings.TrimSpace(action[0].Value), currentGoldenGrowthCapsuleActionType) {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	increase, found := doc.Section("increase status type")
	if !found || len(increase) != 4 || !strings.EqualFold(strings.TrimSpace(increase[0].Value), currentGoldenGrowthCapsuleIncreaseTag) {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	values := make([]int, 0, 3)
	for _, token := range increase[1:] {
		if token.Kind != dnfpvf.TokenInt || token.Int < 1 || token.Int > int64(levelCap) {
			return d, inventory.ErrGoldenGrowthCapsule
		}
		values = append(values, int(token.Int))
	}
	d.MinimumLevel, d.MaximumLevel, d.TargetLevel = values[0], values[1], values[2]
	// [maximum level] 必须与使用区间上限一致，否则客户端按钮与服务端判定会分叉。
	maximum, found := doc.Int("maximum level")
	if !found || int(maximum) != d.MaximumLevel {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	// 私有扩展 [private level target] 优先于 [levelUpByTable] 的第三个数。
	d.TargetSource = "pvf_table"
	if tokens, found := doc.Section("private level target"); found {
		if len(tokens) != 1 || tokens[0].Kind != dnfpvf.TokenInt {
			return d, fmt.Errorf("黄金成长胶囊的[private level target]必须是一个整数")
		}
		d.TargetLevel = int(tokens[0].Int)
		d.TargetSource = "pvf_private"
	} else if policy, ok := currentGoldenGrowthCapsuleTargetPolicy[id]; ok {
		// 运营覆盖只抬高目标，不做「回落」：PVF 已经更高时以 PVF 为准。
		if policy > d.TargetLevel {
			d.TargetLevel = policy
			d.TargetSource = "server_policy"
		}
	}
	if _, found := doc.Section("usable period"); found {
		return d, fmt.Errorf("黄金成长胶囊按天计时的[usable period]尚未核验")
	}
	for _, place := range doc.Texts("action usable place") {
		if place != "[village]" && place != "[seria room]" {
			return d, fmt.Errorf("黄金成长胶囊可用场所尚未核验：%s", place)
		}
		d.Places = append(d.Places, place)
	}
	if !slices.Contains(d.Places, "[seria room]") {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	d.Jobs = doc.Texts("usable job")
	if len(d.Jobs) == 0 {
		return d, inventory.ErrGoldenGrowthCapsule
	}
	if err := d.Validate(levelCap); err != nil {
		return d, err
	}
	return d, nil
}

func buildCurrentGoldenGrowthCapsuleResult(r currentGoldenGrowthCapsuleRequest, success bool) []byte {
	if success {
		return inventory.BuildStackableActionAck(r.SourceSlotIndex, r.ListType, r.ActionIndex)
	}
	return inventory.BuildStackableActionFailure(r.SourceSlotIndex, r.ListType, byte(r.ActionIndex), currentGoldenGrowthCapsuleFailureCode)
}

// currentKnownStackableActionIndexes 是 op515 上已经登记分流规则的动作号。
// 190 是这枚胶囊登记的动作号；不在集合里的动作号才走 PVF 反查兜底。
var currentKnownStackableActionIndexes = map[uint32]struct{}{
	58: {}, 77: {}, 88: {}, 98: {}, 99: {}, 118: {}, 121: {}, 129: {},
	145: {}, 148: {}, 156: {}, 164: {}, 169: {}, 179: {}, 180: {}, 190: {}, 194: {},
}

// observeUnknownStackableAction 只观测「用了没反应」这一类问题：记录未被任何 handler
// 认领的动作号与包长。它不改状态、不发包、不做节流之外的副作用。
func (s *Service) observeUnknownStackableAction(session *gameSession, body []byte) {
	if session == nil || len(body) < 11 {
		return
	}
	action := binary.LittleEndian.Uint32(body[7:11])
	if action == 0 {
		return
	}
	if _, known := currentKnownStackableActionIndexes[action]; known {
		return
	}
	s.logGameEvent(session, "game-stackable-action-unhandled",
		"conn_id", sessionConnID(session),
		"character_id", sessionSelectedCharacterID(session),
		"action_index", action,
		"raw_body_len", len(body),
		"source_slot", int16(binary.LittleEndian.Uint16(body[0:2])),
		"list_type", body[2],
		"note", "这是未被任何 op515 handler 认领的动作号；若正是黄金成长胶囊，说明客户端动作号与本服登记的不一致")
}

// handleCurrentGoldenGrowthCapsuleUse 是 op515 登记号 190 的专用入口。
// 返回 (false, nil) 表示这个包不属于本胶囊，交给同 opcode 的其它动作处理。
func (s *Service) handleCurrentGoldenGrowthCapsuleUse(session *gameSession, body []byte) (bool, error) {
	r, matched := decodeCurrentGoldenGrowthCapsuleRequest(body)
	if !matched {
		// 「用了没反应」最难查的是客户端到底发了哪个动作号。这里只观测、不改变分流：
		// 记录未登记的动作号与包长，方便按日志核对客户端实际行为。
		s.observeUnknownStackableAction(session, body)
		return false, nil
	}
	return s.useGoldenGrowthCapsule(session, r)
}

// handleCurrentGoldenGrowthCapsuleFallback 兜底认领「动作号与本服登记号不一致」的胶囊包。
//
// 客户端动作号是道具定义里的数据，不能靠猜。这里的判据不是数字而是 PVF：
// 槽位上的实物必须 `[action type] [jumping lv]`，且动作号不在任何已登记动作里。
// 放在 op515 链尾，既不抢既有动作，也不依赖那个未获静态证实的数字。
func (s *Service) handleCurrentGoldenGrowthCapsuleFallback(session *gameSession, body []byte) (bool, error) {
	r, ok := decodeGoldenGrowthCapsuleFrame(body)
	if !ok || !r.ReservedValid || r.ListType != dnfrepo.MainInventoryListType || r.SourceSlotIndex < 0 {
		return false, nil
	}
	if _, known := currentKnownStackableActionIndexes[r.ActionIndex]; known {
		return false, nil
	}
	if !s.stackIsGoldenGrowthCapsule(session, r) {
		return false, nil
	}
	s.logGameEvent(session, "game-golden-growth-capsule-unregistered-action",
		"character_id", sessionSelectedCharacterID(session), "action_index", r.ActionIndex,
		"source_slot", r.SourceSlotIndex, "branch", r.Branch,
		"note", "客户端的[jumping lv]动作号与本服登记的 190 不一致，已按运行时PVF的动作类型认领")
	return s.useGoldenGrowthCapsule(session, r)
}

// stackIsGoldenGrowthCapsule 只读核对槽位实物是不是这枚胶囊（PVF action type）。
func (s *Service) stackIsGoldenGrowthCapsule(session *gameSession, r currentGoldenGrowthCapsuleRequest) bool {
	if session == nil || session.selectedCharacterID == 0 {
		return false
	}
	repositories, ok := s.repositoryGroup()
	if !ok || repositories.Inventory == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	characterID := strconv.Itoa(int(session.selectedCharacterID))
	bag, found, err := repositories.Inventory.Load(ctx, characterID)
	if err != nil || !found {
		return false
	}
	stack, found := bag.Slots[currentCeraShopInventorySlotKey(r.ListType, r.SourceSlotIndex)]
	if !found || stack.ItemID <= 0 || stack.ItemID > int64(^uint32(0)) {
		return false
	}
	catalog, err := s.currentPVFItemCatalog()
	if err != nil || catalog == nil || catalog.source == nil {
		return false
	}
	item, err := catalog.ResolveItem(uint32(stack.ItemID))
	if err != nil || item.Kind != dungeonDropItemStackable {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(item.ActionType), currentGoldenGrowthCapsuleActionType)
}

func (s *Service) useGoldenGrowthCapsule(session *gameSession, r currentGoldenGrowthCapsuleRequest) (bool, error) {
	if session == nil || session.selectedCharacterID == 0 {
		return true, nil
	}
	reject := func(reason string, err error) (bool, error) {
		s.logGameEvent(session, "game-golden-growth-capsule-blocked", "character_id", session.selectedCharacterID,
			"source_slot", r.SourceSlotIndex, "list_type", r.ListType, "action_index", r.ActionIndex,
			"branch", r.Branch, "reason", reason, "error", err)
		return true, s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUseStackableAction), buildCurrentGoldenGrowthCapsuleResult(r, false), dnfproto.DefaultChannelClassification)
	}
	if !r.ReservedValid || r.ListType != dnfrepo.MainInventoryListType || r.SourceSlotIndex < 0 {
		return reject("request_invalid", nil)
	}
	identity, bound := s.boundGameSessionCharacterSnapshot(session)
	if !bound || identity.generation == 0 {
		return reject("character_not_bound", nil)
	}
	repositories, ok := s.repositoryGroup()
	if !ok || repositories.CharacterSettlement == nil || repositories.Character == nil || repositories.Inventory == nil || repositories.Skill == nil || repositories.Quest == nil {
		return reject("repository_unavailable", nil)
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	release, err := s.reserveCurrentGuildParticipants(ctx, []boundGameSessionCharacter{identity})
	if err != nil {
		return reject("guild_participant_unavailable", err)
	}
	defer release()
	catalog, err := s.currentPVFItemCatalog()
	if err != nil || catalog == nil || catalog.source == nil {
		return reject("pvf_unavailable", err)
	}
	characterID := strconv.Itoa(int(identity.character))
	bag, found, err := repositories.Inventory.Load(ctx, characterID)
	if err != nil || !found || bag.CharacterID != characterID {
		return reject("inventory_unavailable", err)
	}
	stack, found := bag.Slots[currentCeraShopInventorySlotKey(r.ListType, r.SourceSlotIndex)]
	if !found || stack.Count <= 0 || stack.ItemID <= 0 || stack.ItemID > int64(^uint32(0)) {
		return reject("source_missing", nil)
	}
	item, err := catalog.ResolveItem(uint32(stack.ItemID))
	if err != nil || item.Kind != dungeonDropItemStackable {
		return reject("item_definition_missing", err)
	}
	doc, err := parseDungeonCardPVFDocument(catalog.source, item.PVFPath)
	if err != nil {
		return reject("pvf_document_unreadable", err)
	}
	definition, err := currentGoldenGrowthDefinition(stack.ItemID, item.PVFPath, doc, currentAdventureCharacterLevelCap)
	if err != nil {
		return reject("definition_rejected", err)
	}
	profiles, skillTable, err := s.currentProfessionResources(ctx)
	if err != nil {
		return reject("profession_unavailable", err)
	}
	tables, err := progression.Load(ctx, catalog.source)
	if err != nil {
		return reject("progression_unavailable", err)
	}
	quests, err := s.loadQuestCatalog(ctx)
	if err != nil {
		return reject("quest_catalog_unavailable", err)
	}
	if !session.townMu.TryLock() {
		return reject("town_scene_changing", nil)
	}
	if !session.dungeon.mu.TryLock() {
		session.townMu.Unlock()
		return reject("dungeon_scene_changing", nil)
	}
	if !s.pvpMu.TryLock() {
		session.dungeon.mu.Unlock()
		session.townMu.Unlock()
		return reject("pvp_state_changing", nil)
	}
	var result inventory.GoldenGrowthCapsuleResult
	now := s.gameplayNow()
	result, err = func() (inventory.GoldenGrowthCapsuleResult, error) {
		defer s.pvpMu.Unlock()
		defer session.dungeon.mu.Unlock()
		defer session.townMu.Unlock()
		if session.pvpRoom != nil {
			return inventory.GoldenGrowthCapsuleResult{}, fmt.Errorf("黄金成长胶囊不能在决斗房间内使用")
		}
		for _, queued := range s.pvpMatching {
			if queued != nil && queued.member != nil && queued.member.session == session {
				return inventory.GoldenGrowthCapsuleResult{}, fmt.Errorf("黄金成长胶囊不能在决斗匹配期间使用")
			}
		}
		area, known := s.townArea(int64(session.townPositionSnapshot.TownID), int64(session.townPositionSnapshot.AreaID))
		if session.dungeon.runtime != nil || session.townSceneReadyCharacterID != identity.character || !session.townPositionSnapshot.PositionValid || !known || area.MapPath == "" {
			return inventory.GoldenGrowthCapsuleResult{}, fmt.Errorf("黄金成长胶囊需要先返回城镇")
		}
		place := "[village]"
		if townMapPathLooksLikeSeria(area.MapPath) {
			place = "[seria room]"
		}
		if !slices.Contains(definition.Places, place) {
			return inventory.GoldenGrowthCapsuleResult{}, fmt.Errorf("黄金成长胶囊不允许在当前城镇区域使用")
		}
		return inventory.ApplyGoldenGrowthCapsule(ctx, repositories, inventory.GoldenGrowthCapsuleRequest{
			AccountID: s.accountIDForSession(session), CharacterID: characterID,
			SlotIndex: r.SourceSlotIndex, Branch: byte(r.Branch), LevelCap: currentAdventureCharacterLevelCap,
			Definition: definition, Profiles: profiles, Skills: skillTable, Quests: quests, Tables: tables,
			Now: now,
			ProjectSource: func(held dnfrepo.ItemStack) (dnfrepo.ItemStack, error) {
				if item.DailyDeleteItem {
					_, _, expired, err := itemexpiration.ReconcileDailyDelete(held, now)
					if err != nil {
						return held, err
					}
					if expired {
						return held, inventory.ErrGoldenGrowthCapsule
					}
				}
				projected, _ := applyCurrentPVFItemExpirationAt(held, item, now)
				if currentDungeonDiscardStackExpired(projected, now) {
					return held, inventory.ErrGoldenGrowthCapsule
				}
				return projected, nil
			},
			Revalidate: func() bool {
				return s.boundGameSessionCharacterCurrent(identity) && session.dungeon.runtime == nil
			},
		})
	}()
	if err != nil {
		return reject("commit_rejected", err)
	}
	// 只有事务提交成功后才发成功应答；失败时既不扣胶囊也不改等级。
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUseStackableAction), buildCurrentGoldenGrowthCapsuleResult(r, true), dnfproto.DefaultChannelClassification); err != nil {
		return true, err
	}
	if err := s.sendSelectedIncrementalItemSlotRefreshes(session, "golden_growth_capsule_after_ack", []alignedcmd.ItemSlotRefresh{{ListType: r.ListType, SlotIndex: r.SourceSlotIndex}}); err != nil {
		return true, err
	}
	// 只刷新经验条会让面板与场景角色等级分叉：先刷角色资料与本体，再发状态与技能。
	if err := s.sendCurrentLevelUpTicketActorRefresh(ctx, session, identity, inventory.LevelUpTicketResult{Character: result.Character, Skill: result.Skill, Progression: result.Progression}); err != nil {
		return true, err
	}
	if err := s.sendGameUpperRawClass(session, currentDungeonCharacterStateMsgID, buildCurrentFinishLoadingCharacterStateBody(result.Character, result.Skill.Points), 0); err != nil {
		return true, err
	}
	if !s.boundGameSessionCharacterCurrent(identity) {
		return true, fmt.Errorf("黄金成长胶囊提交后的角色绑定已变化")
	}
	if err := s.sendCommittedDarkKnightSkillRefresh(session, result.Character, result.Skill, "golden_growth_capsule_after_state"); err != nil {
		return true, err
	}
	// 左右槽/耳环是「角色特殊装备槽位」状态，任务归档后还要单独发一次槽位快照，
	// 否则客户端要重登才看到新增的槽位。
	if result.SlotsExpanded {
		if err := s.sendCurrentFinishQuestSlotExpansionMode1Snapshot(session, dnfquest.FinishCommitResult{
			AtomicCommitted: true, HasSlotExpansion: true,
			CharacterID: characterID, PostCommitCharacter: result.Character,
		}); err != nil {
			return true, err
		}
	}
	s.logGameEvent(session, "game-golden-growth-capsule-committed",
		"character_id", identity.character, "item_id", result.ItemID,
		"previous_level", result.PreviousLevel, "target_level", result.TargetLevel,
		"target_source", definition.TargetSource,
		"level", result.Character.Level, "remaining", result.Remaining,
		"branch", result.BranchChosen, "grow_type", result.Character.Stats["grow_type"],
		"previous_grow_type", result.Transition.PreviousGrowType,
		"sp_gain", result.Progression.SkillPoints.SPGain, "tp_gain", result.Progression.SkillPoints.TPGain,
		"closed_quest_ids", int64ListText(inventory.GoldenGrowthCapsuleClosedQuestIDs(result)),
		"abyss_quest_ids", int64ListText(result.AbyssQuestIDs),
		"slot_quest_ids", int64ListText(result.SlotQuestIDs),
		"slots_expanded", result.SlotsExpanded,
		"ex_equip_slot_stat", result.Character.Stats["ex_equip_slot_stat"],
		"blocked_question_ids", int64ListText(result.QuestPlan.BlockedQuestionIDs),
		"damaged_question_ids", int64ListText(result.QuestPlan.DamagedQuestionIDs),
		"used_at", now.UTC().Format(time.RFC3339))
	return true, s.sendCommittedStorySweepSnapshots(session, result.Character, result.Quest, inventory.GoldenGrowthCapsuleClosedQuestIDs(result), "golden_growth_capsule")
}

// reconcileCurrentGoldenGrowthCapsuleQuests 在任务账刷新前修一次历史数据：
// 只处理「有真实胶囊使用授权、且职业选择任务仍挂着」的角色。没有授权就什么都不做。
func (s *Service) reconcileCurrentGoldenGrowthCapsuleQuests(ctx context.Context, session *gameSession, repositories dnfrepo.Group, catalog *dnfquest.Catalog, character dnfrepo.CharacterRecord, record dnfrepo.QuestRecord) (dnfrepo.QuestRecord, bool, error) {
	if s == nil || session == nil || catalog == nil || character.CharacterID == "" {
		return record, false, nil
	}
	now := s.gameplayNow()
	// 觉醒落地需要运行时职业 profile 与技能表；拿不到就只归档任务（结果里会体现）。
	profiles, skillTable, _ := s.currentProfessionResources(ctx)
	result, err := inventory.ReconcileGoldenGrowthCapsuleQuests(ctx, repositories, inventory.GoldenGrowthQuestRepairRequest{
		AccountID: s.accountIDForSession(session), CharacterID: character.CharacterID,
		Catalog: catalog, Profiles: profiles, Skills: skillTable,
		Character: character, Quest: record, Now: now,
	})
	if err != nil {
		return record, false, err
	}
	if !result.Applied {
		return record, false, nil
	}
	s.logGameEvent(session, "game-golden-growth-profession-quests-repaired",
		"character_id", character.CharacterID, "cutoff", result.Cutoff,
		"reason", result.Reason, "repaired_at", now.UTC().Format(time.RFC3339))
	return result.Quest, true, nil
}
