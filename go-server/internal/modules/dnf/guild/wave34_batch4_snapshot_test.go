package guild

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// Fill every exported field recursively, so newly added reference fields also
// participate in the JSON parity and isolation contract.
func wave34FillGuild(v reflect.Value) {
	if v.Type() == reflect.TypeOf(time.Time{}) {
		v.Set(reflect.ValueOf(time.Date(2026, 11, 24, 1, 2, 3, 4, time.UTC)))
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		wave34FillGuild(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			wave34FillGuild(v.Field(i))
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		k := reflect.New(v.Type().Key()).Elem()
		wave34FillGuild(k)
		x := reflect.New(v.Type().Elem()).Elem()
		wave34FillGuild(x)
		v.SetMapIndex(k, x)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		wave34FillGuild(v.Index(0))
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			wave34FillGuild(v.Index(i))
		}
	case reflect.String:
		v.SetString("member")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(7)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1.5)
	default:
		panic(v.Type().String())
	}
}

// Mutate every reference-containing branch, including map values (which are
// not addressable), then prove the source has not changed.
func wave34MutateGuild(v reflect.Value) {
	if v.Type() == reflect.TypeOf(time.Time{}) {
		v.Set(reflect.ValueOf(time.Time{}))
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			wave34MutateGuild(v.Elem())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			wave34MutateGuild(v.Field(i))
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			x := reflect.New(v.Type().Elem()).Elem()
			x.Set(v.MapIndex(k))
			wave34MutateGuild(x)
			v.SetMapIndex(k, x)
			v.SetMapIndex(k, reflect.Value{})
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			wave34MutateGuild(v.Index(i))
		}
	case reflect.String:
		v.SetString("changed")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(v.Float() + 1)
	}
}
func TestWave34Batch4GuildClone(t *testing.T) {
	g := &Guild{}
	wave34FillGuild(reflect.ValueOf(g).Elem())
	for _, empty := range []bool{false, true} {
		if empty {
			g.Tags = []byte{}
			g.Benefits = map[byte]Benefit{}
			g.Cargo.Slots = nil
			g.Placements.Rows[0].Cells = []PlacementCell{}
			g.Guardians.Owned = []Guardian{}
		}
		raw, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		var want Guild
		if err = json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		got := cloneGuild(g)
		if !reflect.DeepEqual(got, &want) {
			t.Fatalf("clone != JSON roundtrip: empty=%v\ngot=%#v\nwant=%#v", empty, got, want)
		}
		wave34MutateGuild(reflect.ValueOf(got).Elem())
		after, _ := json.Marshal(g)
		if string(after) != string(raw) {
			t.Fatal("clone aliases source")
		}
	}
	if cloneGuild(nil) != nil {
		t.Fatal("nil clone")
	}
}
func TestWave34Batch4GuildSnapshotDuplicateOwner(t *testing.T) {
	_, err := newGuildReadSnapshot(Registry{Guilds: map[uint32]*Guild{1: {Members: map[string]Member{"1": {}}}, 2: {Members: map[string]Member{"1": {}}}}})
	if err != ErrInvalidRegistry {
		t.Fatalf("duplicate: %v", err)
	}
}
func wave34GuildFixture(n, m int) Registry {
	reg := Registry{Guilds: make(map[uint32]*Guild, n)}
	for i := 1; i <= n; i++ {
		g := &Guild{}
		wave34FillGuild(reflect.ValueOf(g).Elem())
		g.ID = uint32(i)
		g.Members = make(map[string]Member, m)
		for j := 0; j < m; j++ {
			id := fmt.Sprint(i*1000 + j)
			member := Member{}
			wave34FillGuild(reflect.ValueOf(&member).Elem())
			member.CharacterID = id
			g.Members[id] = member
		}
		reg.Guilds[g.ID] = g
	}
	return reg
}

var wave34GuildSink any

func BenchmarkWave34Batch4GuildSnapshotBuild(b *testing.B) {
	reg := wave34GuildFixture(50, 40)
	b.Run("JSONBefore", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			encoded := map[uint32][]byte{}
			owners := map[string]uint32{}
			for id, g := range reg.Guilds {
				raw, _ := json.Marshal(g)
				encoded[id] = raw
				for k := range g.Members {
					owners[k] = id
				}
			}
			wave34GuildSink = encoded
			wave34GuildSink = owners
		}
	})
	b.Run("SnapshotAfter", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			s, err := newGuildReadSnapshot(reg)
			if err != nil {
				b.Fatal(err)
			}
			wave34GuildSink = s
		}
	})
}
func BenchmarkWave34Batch4GuildDisplayRead(b *testing.B) {
	g := wave34GuildFixture(1, 40).Guilds[1]
	raw, _ := json.Marshal(g)
	b.Run("JSONBefore", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var out Guild
			if err := json.Unmarshal(raw, &out); err != nil {
				b.Fatal(err)
			}
			wave34GuildSink = &out
		}
	})
	b.Run("CloneAfter", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			wave34GuildSink = cloneGuild(g)
		}
	})
}
