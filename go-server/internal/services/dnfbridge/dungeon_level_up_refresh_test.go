package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/dungeoncmd"
	"longheng.io/server/internal/modules/dnf/progression"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestDungeonLevelUpRefreshEnv(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"", false},
		{"off", false},
		{"0", false},
		{"on", true},
		{"1", true},
		{"TRUE", true},
		{" yes ", true},
	} {
		t.Setenv(dungeonLevelUpRefreshEnv, tc.value)
		if got := dungeonLevelUpRefreshEnabled(); got != tc.want {
			t.Fatalf("%q: got %v want %v", tc.value, got, tc.want)
		}
	}
}

// 未跨级、或开关关闭时必须零发包：会话为空也不应该被访问。
func TestCurrentDungeonLevelUpRefreshSkipsWithoutGainOrSwitch(t *testing.T) {
	t.Setenv(dungeonLevelUpRefreshEnv, "on")
	var service Service
	service.currentDungeonLevelUpRefreshBeforeState(nil, dnfrepo.CharacterRecord{}, false, "unit")
	service.currentDungeonLevelUpRefreshAfterState(nil, false, "unit")

	t.Setenv(dungeonLevelUpRefreshEnv, "off")
	service.currentDungeonLevelUpRefreshBeforeState(nil, dnfrepo.CharacterRecord{Level: 10}, true, "unit")
	service.currentDungeonLevelUpRefreshAfterState(nil, true, "unit")
}

// levelUpRefreshLockProbeCharacterRepository 记录每次角色读取时副本锁是否仍被持有。
type levelUpRefreshLockProbeCharacterRepository struct {
	dnfrepo.CharacterRepository
	session *gameSession
	probes  *[]string
}

func (r levelUpRefreshLockProbeCharacterRepository) Load(ctx context.Context, id string) (dnfrepo.CharacterRecord, bool, error) {
	state := "held"
	if r.session.dungeon.mu.TryLock() {
		r.session.dungeon.mu.Unlock()
		state = "free"
	}
	record, found, err := r.CharacterRepository.Load(ctx, id)
	caller := "?"
	for skip := 2; skip < 8; skip++ {
		if _, file, line, ok := runtime.Caller(skip); ok {
			caller = fmt.Sprintf("%s:%d", filepath.Base(file), line)
			break
		}
	}
	*r.probes = append(*r.probes, fmt.Sprintf("%s:%d@%s", state, record.Level, caller))
	return record, found, err
}

// installDungeonLevelUpRefreshSessionFixture 让会话可绑定、可投影 op19，并注册到服务。
func installDungeonLevelUpRefreshSessionFixture(t *testing.T, service *Service, repositories dnfrepo.Group, session *gameSession) dnfrepo.Group {
	t.Helper()
	catalog, err := buildSkillCatalogFromSource(context.Background(), initialEquipmentMemSource{
		"skill/skilllist.lst":    "0 `job0.lst`\n",
		"skill/job0.lst":         "46 `job0/initial.skl`\n",
		"skill/job0/initial.skl": "[skill type]\n`active`\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	service.skillCatalog = catalog
	service.initialSkillsByJob = map[byte][]initialSkillEntry{0: {{SkillID: 46, Level: 1}}}
	service.initialSPTable = map[int]int{21: 500, 22: 520}
	service.initialTPTable = map[int]int{21: 10, 22: 11}
	session.characterGeneration = 1
	session.accountID = "account-1"
	service.mu.Lock()
	if service.gameSessions == nil {
		service.gameSessions = map[uint16]*gameSession{}
	}
	service.gameSessions[99] = session
	service.mu.Unlock()
	return repositories
}

func assertDungeonLevelUpRefreshProbes(t *testing.T, probes []string) {
	t.Helper()
	op19Free := false
	for _, probe := range probes {
		parts := strings.SplitN(probe, "@", 2)
		head := parts[0]
		caller := ""
		if len(parts) == 2 {
			caller = parts[1]
		}
		if !strings.HasSuffix(head, ":21") {
			continue
		}
		if !strings.HasPrefix(head, "free:") {
			// 升级刷新完成并重新上锁后，清房流程还会在锁内读一次角色；此前的
			// 刷新/技能投影读取必须都在锁外。
			if caller == "dungeon_clear_map_completion.go:75" {
				continue
			}
			t.Fatalf("升级刷新仍在持有副本锁时读取数据库: %v", probes)
		}
		if caller == "game_select_resolve.go:201" {
			op19Free = true
		}
	}
	if !op19Free {
		t.Fatalf("未观测到锁外 op19 技能投影读取: %v", probes)
	}
}

// 多杀批次首杀跨级、后续不跨级：整批仍须在锁外补齐 mode0→mode1→buff→op37→op19，
// 且 op37 携带最终等级/经验（回归 levelGained 被 b.last 覆盖的丢失）。
func TestCurrentDungeonDeathBurstAccumulatesLevelGainedAndRefreshesOutsideLock(t *testing.T) {
	t.Setenv(dungeonLevelUpRefreshEnv, "on")
	service, session, repositories, packets := prepareDungeonDeathBurstLevelBoundary(t, "100")
	probes := []string{}
	probedRepos := repositories
	probedRepos.Character = levelUpRefreshLockProbeCharacterRepository{CharacterRepository: repositories.Character, session: session, probes: &probes}
	probedRepos = installDungeonLevelUpRefreshSessionFixture(t, service, probedRepos, session)
	service.repositoryProvider = func() (dnfrepo.Group, bool) { return probedRepos, true }

	if err := service.handleCurrentDungeonDeathBurstPackets(session, packets[:3], false); err != nil {
		t.Fatal(err)
	}
	frames := splitAllCurrentGameServerUpperPackets(t, session.conn.(*bufferConn).write.Bytes())
	var ops []uint16
	var stateBody []byte
	for _, frame := range frames {
		ops = append(ops, frame.Header.MsgID)
		if frame.Header.MsgID == currentDungeonCharacterStateMsgID {
			stateBody = frame.Body
		}
	}
	want := []uint16{38, 38, 38, 2, 2, 1368, currentDungeonCharacterStateMsgID, currentSkillInfoMsgID}
	if !reflect.DeepEqual(ops, want) {
		t.Fatalf("发包顺序=%v want=%v", ops, want)
	}
	if stateBody[0] != 21 || binary.LittleEndian.Uint32(stateBody[1:5]) != 550 {
		t.Fatalf("op37 body level=%d exp=%d, want 21/550", stateBody[0], binary.LittleEndian.Uint32(stateBody[1:5]))
	}
	assertDungeonLevelUpRefreshProbes(t, probes)
}

// 单杀跨级：op37 前后刷新与后续清场包顺序保持 op38 → mode0 → mode1 → buff → op37 → op19 → op34 → 结算。
func TestCurrentDungeonMonsterDeathLevelUpRefreshOrderAndLock(t *testing.T) {
	t.Setenv(dungeonLevelUpRefreshEnv, "on")
	service, runtime, repositories := prepareCurrentDungeonMonsterExperienceTest(t)
	service.options.currentClientVersion = "official-24.9"
	catalog, err := service.dungeonMonsterCatalog()
	if err != nil {
		t.Fatal(err)
	}
	source := catalog.source.(bridgePVFSource)
	source[progression.ExperienceTablePath] = strings.TrimSpace(strings.Repeat("0 ", 19) + "100 1000")
	source[progression.SkillPointTablePath] = "[sp table]\n20 20\n21 10\n[/sp table]\n[tp table]\n50 1\n[/tp table]\n"

	connection := &bufferConn{}
	session := &gameSession{
		conn:                connection,
		connID:              "dungeon-level-up-refresh-test",
		selectedCharacterID: 99,
		dungeon:             dungeonSessionState{runtime: runtime},
	}
	probes := []string{}
	probedRepos := repositories
	probedRepos.Character = levelUpRefreshLockProbeCharacterRepository{CharacterRepository: repositories.Character, session: session, probes: &probes}
	probedRepos = installDungeonLevelUpRefreshSessionFixture(t, service, probedRepos, session)
	service.repositoryProvider = func() (dnfrepo.Group, bool) { return probedRepos, true }

	monster := runtime.Room.Snapshot().Monsters[0]
	request := make([]byte, dungeoncmd.Official249DieMonsterBaseSize+dungeoncmd.Official249DieMonsterEntrySize)
	binary.LittleEndian.PutUint32(request[0:4], monster.ObjectKey)
	binary.LittleEndian.PutUint16(request[4:6], currentSceneActorObjectKey(99))
	request[30] = 1
	if err := service.handleDungeonMonsterDeath(session, request); err != nil {
		t.Fatal(err)
	}
	frames := splitAllCurrentGameServerUpperPackets(t, connection.write.Bytes())
	var ops []uint16
	var stateBody []byte
	for _, frame := range frames {
		ops = append(ops, frame.Header.MsgID)
		if frame.Header.MsgID == currentDungeonCharacterStateMsgID {
			stateBody = frame.Body
		}
	}
	want := []uint16{38, 2, 2, 1368, currentDungeonCharacterStateMsgID, currentSkillInfoMsgID, uint16(dnfenum.CmdPacketNotifyBossDieCheck), currentDungeonSettlementEntryMsgID}
	if !reflect.DeepEqual(ops, want) {
		t.Fatalf("发包顺序=%v want=%v", ops, want)
	}
	if stateBody[0] != 21 || binary.LittleEndian.Uint32(stateBody[1:5]) != 200 {
		t.Fatalf("op37 body level=%d exp=%d, want 21/200", stateBody[0], binary.LittleEndian.Uint32(stateBody[1:5]))
	}
	assertDungeonLevelUpRefreshProbes(t, probes)
}
