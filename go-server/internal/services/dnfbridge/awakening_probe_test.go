package dnfbridge

import (
	"context"
	"os"
	"testing"

	"longheng.io/server/internal/modules/dnf/profession"
)

// 二次觉醒落地探测：用真档 profile 对 (job, 当前成长段) 逐个尝试觉醒段，打印结果。
//
//	PRIVATE_CAPSULE012_CANDIDATE_PVF=<Script.pvf> go test ./internal/services/dnfbridge -run TestProfessionAwakeningProbe -v
func TestProfessionAwakeningProbe(t *testing.T) {
	if os.Getenv("PRIVATE_CAPSULE012_CANDIDATE_PVF") == "" {
		t.Skip("012 full PVF fixture required")
	}
	ctx := context.Background()
	s, _, _, _ := privateCapsule012CandidateFixture(t, 30, "middle")
	profiles, _, err := s.currentProfessionResources(ctx)
	if err != nil || profiles == nil {
		t.Fatalf("profession resources: %v", err)
	}
	for _, job := range []byte{0, 6, 11} {
		for _, grow := range []byte{0x03, 0x13, 0x23, 0x12, 0x02} {
			for _, stage := range []byte{1, 2} {
				transition, err := profiles.PlanTransition(job, grow, profession.Request{
					Kind: profession.KindAwakening, ChainType: 2, GrowNumber: stage, JobChangeQuest: int(stage) + 1,
				})
				status := "ok"
				if err != nil {
					status = "ERR: " + err.Error()
				} else {
					status = "new=" + itoaHex(transition.NewGrowType)
				}
				t.Logf("job=%d grow=%#x stage=%d -> %s", job, grow, stage, status)
			}
		}
	}
}

func itoaHex(value byte) string {
	const digits = "0123456789abcdef"
	return "0x" + string([]byte{digits[value>>4], digits[value&0x0f]})
}
