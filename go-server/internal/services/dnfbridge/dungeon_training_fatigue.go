package dnfbridge

import (
	"strings"

	"longheng.io/server/internal/modules/dnf/worldmap"
)

const (
	currentPoongjinTrainingDungeonID   int64 = 5000
	currentPoongjinTrainingDungeonPath       = "dungeon/PoongjinTrainingRoom/PoongjinTrainingRoom.dgn"
	currentPoongjinTrainingMapID       int64 = 36250
)

func currentPoongjinTrainingDungeon(dungeon worldmap.Dungeon) bool {
	return dungeon.ID == currentPoongjinTrainingDungeonID &&
		strings.EqualFold(strings.ReplaceAll(dungeon.Path, "\\", "/"), currentPoongjinTrainingDungeonPath)
}

// The actual dungeon.lst binds 5000 to this training-room resource. Its DGN
// omits [no fatigue], so admission and room charging need the same explicit
// training policy. Keep the raw PVF metadata intact and require both identity
// fields; a renamed or reused ID must not exempt an ordinary dungeon.
func currentDungeonUsesNoFatigue(dungeon worldmap.Dungeon) bool {
	if dungeon.Metadata.NoFatigue {
		return true
	}
	return currentPoongjinTrainingDungeon(dungeon)
}

// currentSessionInCommittedTrainingRoom 严格验证当前会话本角色已落位在活动中的
// 风振修炼道场（dungeon 5000 + 规范化 DGN 路径 + map 36250），未结算、未回城。
// 必须在获取 session.party.mu 之前调用，保持既有锁顺序。
func (s *Service) currentSessionInCommittedTrainingRoom(session *gameSession, accountID string) bool {
	if s == nil || session == nil || session.selectedCharacterID == 0 || session.loginRevoked.Load() {
		return false
	}
	session.dungeon.mu.Lock()
	defer session.dungeon.mu.Unlock()
	runtime := session.dungeon.runtime
	if runtime == nil || runtime.Session == nil ||
		runtime.lifecycleToken == 0 || runtime.lifecycleToken != session.dungeon.runToken {
		return false
	}
	if runtime.AccountID != accountID || !dungeonRuntimeOwnsCharacter(runtime, session.selectedCharacterID) {
		return false
	}
	if !session.postStartMapPlayerStateSent || runtime.townReturnPending ||
		runtime.ordinaryFinalRoomClearAccepted || runtime.tutorialFinalRoomClearAccepted {
		return false
	}
	if runtime.Session.Snapshot().Run.Status != worldmap.DungeonRunActive {
		return false
	}
	if !currentPoongjinTrainingDungeon(runtime.Dungeon) {
		return false
	}
	scene, ok := runtime.Session.RuntimeScene()
	return ok && scene.Map.Map.ID == currentPoongjinTrainingMapID
}
