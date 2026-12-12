package dnfbridge

import (
	"testing"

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
