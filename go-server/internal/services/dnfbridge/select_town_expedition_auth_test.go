package dnfbridge

import (
	"context"
	"errors"
	"reflect"
	"testing"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestSelectTownExpeditionAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name        string
		loginSeen   bool
		tokenOwner  bool
		viewAccount string
		roleOwner   string
		wantLoads   int
	}{
		{name: "login_missing", tokenOwner: true, viewAccount: "owner", roleOwner: "owner"},
		{name: "token_missing", loginSeen: true, viewAccount: "owner", roleOwner: "owner"},
		{name: "other_account_view", loginSeen: true, tokenOwner: true, viewAccount: "other", roleOwner: "owner"},
		{name: "selected_role_owner_changed", loginSeen: true, tokenOwner: true, viewAccount: "owner", roleOwner: "other", wantLoads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := expeditionRosterTestCharacters()
			group := &accountAdventureGroupState{Characters: rows}
			g := testRepositoryGroup()
			ch := rows[0]
			ch.AccountID = tc.roleOwner
			if err := g.Character.Save(context.Background(), ch); err != nil {
				t.Fatal(err)
			}
			reads := &selectionReadsCharacterRepository{CharacterRepository: g.Character}
			g.Character = reads
			s := &Service{repositoryProvider: func() (repo.Group, bool) { return g, true }}
			conn := &bufferConn{}
			before := currentAdventureExpeditionSentView{AccountID: tc.viewAccount, Generation: 4}
			session := &gameSession{
				conn: conn, accountID: "owner", loginPacketSeen: tc.loginSeen, accountFromToken: tc.tokenOwner,
				selectedCharacterID: 1, characterGeneration: 5, currentAdventureExpeditionView: before,
			}
			err := s.sendCurrentAdventureExpeditionRosterAfterSelectionWithGroup(session, group)
			if !errors.Is(err, errCurrentAdventureStateInvalid) || len(reads.loadIDs) != tc.wantLoads || reads.listByAccountCalls != 0 {
				t.Fatalf("err=%v character loads=%v lists=%d, want invalid state, %d loads and zero lists", err, reads.loadIDs, reads.listByAccountCalls, tc.wantLoads)
			}
			if conn.write.Len() != 0 || !reflect.DeepEqual(session.currentAdventureExpeditionView, before) {
				t.Fatalf("rejected refresh wrote %d bytes or changed view to %+v", conn.write.Len(), session.currentAdventureExpeditionView)
			}
		})
	}
}
