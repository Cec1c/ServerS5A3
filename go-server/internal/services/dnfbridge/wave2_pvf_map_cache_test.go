package dnfbridge

import (
	"context"
	"os"
	"testing"

	"longheng.io/server/internal/platform/config"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestWave2PVFReadCacheBudgetParsingMatrix(t *testing.T) {
	clearEnvs := func(t *testing.T) {
		t.Helper()
		t.Setenv("DNFBRIDGE_LOW_MEMORY", "")
		t.Setenv(pvfReadCacheMiBEnv, "")
		t.Setenv(pvfTextCacheMiBEnv, "")
		t.Setenv(pvfChunkCacheMiBEnv, "")
	}

	t.Run("default_unbounded_when_low_memory_off", func(t *testing.T) {
		clearEnvs(t)
		s := &Service{options: optionsFromConfig(config.ServiceConfig{})}
		txt, chk, err := s.effectivePVFReadCacheBudget()
		if err != nil || txt != 0 || chk != 0 {
			t.Fatalf("got (%d, %d, %v), want (0, 0, nil)", txt, chk, err)
		}
	})

	t.Run("low_memory_defaults_to_8_plus_8_mib", func(t *testing.T) {
		clearEnvs(t)
		t.Setenv("DNFBRIDGE_LOW_MEMORY", "true")
		s := &Service{options: optionsFromConfig(config.ServiceConfig{})}
		txt, chk, err := s.effectivePVFReadCacheBudget()
		if err != nil || txt != 8<<20 || chk != 8<<20 {
			t.Fatalf("got (%d, %d, %v), want (8MiB, 8MiB, nil)", txt, chk, err)
		}
	})

	t.Run("explicit_text_and_chunk_mib_without_low_memory", func(t *testing.T) {
		clearEnvs(t)
		t.Setenv(pvfTextCacheMiBEnv, "128")
		t.Setenv(pvfChunkCacheMiBEnv, "64")
		s := &Service{options: optionsFromConfig(config.ServiceConfig{})}
		txt, chk, err := s.effectivePVFReadCacheBudget()
		if err != nil || txt != 128<<20 || chk != 64<<20 {
			t.Fatalf("got (%d, %d, %v), want (128MiB, 64MiB, nil)", txt, chk, err)
		}
	})

	t.Run("shorthand_pvf_read_cache_mib_sets_both_halves", func(t *testing.T) {
		clearEnvs(t)
		t.Setenv(pvfReadCacheMiBEnv, "96")
		s := &Service{options: optionsFromConfig(config.ServiceConfig{})}
		txt, chk, err := s.effectivePVFReadCacheBudget()
		if err != nil || txt != 96<<20 || chk != 96<<20 {
			t.Fatalf("got (%d, %d, %v), want (96MiB, 96MiB, nil)", txt, chk, err)
		}
	})

	t.Run("explicit_zero_disables_even_with_low_memory", func(t *testing.T) {
		clearEnvs(t)
		t.Setenv("DNFBRIDGE_LOW_MEMORY", "true")
		t.Setenv(pvfReadCacheMiBEnv, "0")
		s := &Service{options: optionsFromConfig(config.ServiceConfig{})}
		txt, chk, err := s.effectivePVFReadCacheBudget()
		if err != nil || txt != 0 || chk != 0 {
			t.Fatalf("got (%d, %d, %v), want (0, 0, nil)", txt, chk, err)
		}
	})

	for _, tc := range []struct {
		name  string
		text  string
		chunk string
	}{
		{name: "negative", text: "-4", chunk: "8"},
		{name: "non_numeric", text: "abc", chunk: "8"},
		{name: "overflow_above_cap", text: "8192", chunk: "8"},
		{name: "half_disabled_mismatch", text: "128", chunk: "0"},
	} {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			clearEnvs(t)
			t.Setenv(pvfTextCacheMiBEnv, tc.text)
			t.Setenv(pvfChunkCacheMiBEnv, tc.chunk)
			s := &Service{options: optionsFromConfig(config.ServiceConfig{})}
			if _, _, err := s.effectivePVFReadCacheBudget(); err == nil {
				t.Fatalf("expected error for text=%q chunk=%q", tc.text, tc.chunk)
			}
			if err := s.prepareLowMemoryPVFReadCaches(&platformpvf.Archive{}); err == nil {
				t.Fatalf("prepareLowMemoryPVFReadCaches must fail closed for text=%q chunk=%q", tc.text, tc.chunk)
			}
		})
	}
}

func TestWave2MapCacheOnlyUsesStreamingWorldMapAndBoundedPVFCacheOnRealPVF(t *testing.T) {
	pvfPath := os.Getenv("DNFBRIDGE_REAL_PVF_PATH")
	if pvfPath == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_PATH to run real PVF map-cache and bounded read cache verification")
	}
	archive, err := platformpvf.LoadArchive(platformpvf.Options{Path: pvfPath, MaxBytes: platformpvf.DefaultMaxBytes})
	if err != nil {
		t.Fatalf("load real PVF: %v", err)
	}
	t.Setenv("DNFBRIDGE_LOW_MEMORY", "false")
	t.Setenv("DNFBRIDGE_MAP_CACHE", "true")
	t.Setenv(pvfTextCacheMiBEnv, "128")
	t.Setenv(pvfChunkCacheMiBEnv, "128")

	s := &Service{
		options:                 optionsFromConfig(config.ServiceConfig{}),
		initialEquipmentArchive: archive,
	}
	if s.options.lowMemory || !s.options.mapDefinitionCache {
		t.Fatalf("unexpected options: lowMemory=%v mapDefinitionCache=%v", s.options.lowMemory, s.options.mapDefinitionCache)
	}
	if err := s.preloadDungeonWorldMap(context.Background()); err != nil {
		t.Fatalf("preloadDungeonWorldMap(mapDefinitionCache=true, lowMemory=false): %v", err)
	}
	pvfSnap := archive.BoundedReadCacheSnapshot()
	if pvfSnap == nil || pvfSnap.TextBudget != 128<<20 || pvfSnap.ChunkBudget != 128<<20 {
		t.Fatalf("unexpected PVF bounded cache snapshot: %+v", pvfSnap)
	}
	mapSnap := s.worldMapTable.MapCacheSnapshot()
	if !mapSnap.Enabled || mapSnap.Entries != 0 {
		t.Fatalf("expected streaming map cache enabled with cold entries=0 after LoadSourceCached, got %+v", mapSnap)
	}
}
