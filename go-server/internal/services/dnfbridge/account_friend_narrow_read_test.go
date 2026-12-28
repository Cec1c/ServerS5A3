package dnfbridge

import (
	"context"
	"testing"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

type accountFriendMirrorStatsProbe struct {
	repo.CharacterRepository
	calls    int
	statKeys []string
}

func (p *accountFriendMirrorStatsProbe) ListAccountCharacterMirrorStats(ctx context.Context, account string, limit int, statKeys ...string) ([]repo.CharacterRecord, error) {
	p.calls++
	p.statKeys = append(p.statKeys[:0], statKeys...)
	rows, err := p.CharacterRepository.ListByAccount(ctx, account, limit)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].Stats == nil {
			rows[i].Stats = make(map[string]int64)
		}
		rows[i].Stats[repo.CharacterGrowTypeStatKey] = 33
	}
	return rows, nil
}

func TestCurrentAccountFriendProjectionUsesNarrowGrowTypeRead(t *testing.T) {
	s, a, b, _, _ := prepareAccountFriendTest(t)
	base, ok := s.repositoryGroup()
	if !ok {
		t.Fatal("repository group unavailable")
	}
	probe := &accountFriendMirrorStatsProbe{CharacterRepository: base.Character}
	base.Character = probe
	s.repositoryProvider = func() (repo.Group, bool) { return base, true }

	callAccountFriend(t, s, a, 1436, "Beta", "申请", 0)
	callAccountFriend(t, s, b, 1437, "Alpha", "", 0)
	rows, _, err := s.currentAccountFriendProjection(context.Background(), "dnf:1")
	if err != nil {
		t.Fatal(err)
	}
	if probe.calls == 0 {
		t.Fatal("projection did not use AccountCharacterMirrorStatsReader")
	}
	if len(probe.statKeys) != 2 || probe.statKeys[0] != "server_group_id" || probe.statKeys[1] != repo.CharacterGrowTypeStatKey {
		t.Fatalf("narrow stat keys=%v", probe.statKeys)
	}
	if len(rows) != 1 {
		t.Fatalf("online friend rows=%+v", rows)
	}
	if rows[0].Grow == 0 {
		t.Fatalf("online friend grow=%d rows=%+v", rows[0].Grow, rows)
	}
}
