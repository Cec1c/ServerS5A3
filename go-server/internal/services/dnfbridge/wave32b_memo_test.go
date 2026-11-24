package dnfbridge

import (
	"context"
	r "longheng.io/server/internal/modules/dnf/repository"
	"testing"
)

type wave32bCharacterReader struct {
	r.CharacterRepository
	calls int
}

func (s *wave32bCharacterReader) LoadCharacterIdentity(context.Context, string) (r.CharacterIdentity, bool, error) {
	s.calls++
	return r.CharacterIdentity{CharacterID: "c", AccountID: "a"}, true, nil
}
func (s *wave32bCharacterReader) LoadCharacterAppearanceStats(context.Context, string) (map[string]int64, bool, error) {
	s.calls++
	return map[string]int64{"name_tag_item_id": 7}, true, nil
}
func (s *wave32bCharacterReader) LoadCharacterUserStateBits(context.Context, string) (r.CharacterUserStateBits, bool, error) {
	s.calls++
	return r.CharacterUserStateBits{AccountID: "a", Value: 3, Exists: true}, true, nil
}

type wave32bAccountReader struct {
	r.AccountRepository
	calls int
}

func (s *wave32bAccountReader) LoadAccountMetadataKeys(context.Context, string, ...string) (map[string]string, bool, error) {
	s.calls++
	return map[string]string{"k": "v"}, true, nil
}
func TestWave32BMemoOptionalReaders(t *testing.T) {
	inner := &wave32bCharacterReader{}
	account := &wave32bAccountReader{}
	memo := &repositoryMemo{}
	c := memoCharacterRepository{memo: memo, inner: inner}
	a := memoAccountRepository{memo: memo, inner: account}
	check := func() {
		t.Helper()
		identity, found, err := c.LoadCharacterIdentity(context.Background(), "c")
		if err != nil || !found || identity.AccountID != "a" {
			t.Fatal(identity, err)
		}
		stats, _, err := c.LoadCharacterAppearanceStats(context.Background(), "c")
		if err != nil || stats["name_tag_item_id"] != 7 {
			t.Fatal(stats, err)
		}
		stats["name_tag_item_id"] = 99
		bits, _, err := c.LoadCharacterUserStateBits(context.Background(), "c")
		if err != nil || bits.Value != 3 || !bits.Exists {
			t.Fatal(bits, err)
		}
		values, _, err := a.LoadAccountMetadataKeys(context.Background(), "a", "k")
		if err != nil || values["k"] != "v" {
			t.Fatal(values, err)
		}
		values["k"] = "bad"
	}
	check()
	if inner.calls != 3 || account.calls != 1 || memo.character != nil || memo.account != nil {
		t.Fatal("miss forced full load or cached partial")
	}
	memo.character = map[string]memoCharacterEntry{"c": {record: r.CharacterRecord{CharacterID: "c", AccountID: "a", Stats: map[string]int64{"name_tag_item_id": 7, "user_state_bits": 3}}, found: true}}
	memo.account = map[string]memoAccountEntry{"a": {record: r.AccountRecord{AccountID: "a", Metadata: map[string]string{"k": "v"}}, found: true}}
	check()
	check()
	if inner.calls != 3 || account.calls != 1 {
		t.Fatal("memo hit delegated")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := c.LoadCharacterIdentity(ctx, "c"); err != context.Canceled {
		t.Fatal("cancel")
	}
	memo.invalidate()
	check()
	if inner.calls != 6 || account.calls != 2 {
		t.Fatal("invalidation")
	}
}
func BenchmarkWave32BMemoIdentity(b *testing.B) {
	for _, hit := range []bool{false, true} {
		name := "miss"
		if hit {
			name = "hit"
		}
		b.Run(name, func(b *testing.B) {
			memo := &repositoryMemo{}
			if hit {
				memo.character = map[string]memoCharacterEntry{"c": {record: r.CharacterRecord{CharacterID: "c", AccountID: "a"}, found: true}}
			}
			store := memoCharacterRepository{memo: memo, inner: &wave32bCharacterReader{}}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _, _ = store.LoadCharacterIdentity(context.Background(), "c")
			}
		})
	}
}
