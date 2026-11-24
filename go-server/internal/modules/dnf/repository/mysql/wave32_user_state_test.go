package mysql

import (
	"database/sql"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

func TestWave32UserStateAuthoritativeColumn(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"owner", int64(0)}}, {values: []any{"owner", nil}}, {values: []any{"owner", int64(256)}}, {err: sql.ErrNoRows}}}
	store := newTestMySQLGroup(t, db).Character
	for _, want := range []int64{0, 3, 256} {
		value, found, err := r.LoadCharacterUserStateBits(nil, store, "19")
		if err != nil || !found || !value.Exists || value.AccountID != "owner" || value.Value != want {
			t.Fatalf("%+v %v %v", value, found, err)
		}
	}
	_, found, err := r.LoadCharacterUserStateBits(nil, store, "missing")
	if err != nil || found {
		t.Fatal("missing")
	}
	for _, c := range db.execs {
		if strings.Contains(c.Query, "JOIN") || !strings.Contains(c.Query, "account_id, user_state_bits") {
			t.Fatal(c.Query)
		}
	}
}
