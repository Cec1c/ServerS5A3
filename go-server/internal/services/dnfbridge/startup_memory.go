package dnfbridge

import (
	"fmt"
	platformpvf "longheng.io/server/internal/platform/pvf"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

const (
	pvfReadCacheMiBEnv            = "DNFBRIDGE_PVF_READ_CACHE_MIB"
	pvfTextCacheMiBEnv            = "DNFBRIDGE_PVF_TEXT_CACHE_MIB"
	pvfChunkCacheMiBEnv           = "DNFBRIDGE_PVF_CHUNK_CACHE_MIB"
	defaultLowMemoryPVFCacheBytes = int64(8) << 20
	maxPVFReadCacheMiB            = 4096
)

type pvfReadCacheBudget struct {
	textBytes  int64
	chunkBytes int64
	disabled   bool
	err        error
}

func parsePVFCacheMiBEnv(envName string) (bytes int64, set bool, disabled bool, err error) {
	raw, exists := os.LookupEnv(envName)
	if !exists {
		return 0, false, false, nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, false, nil
	}
	lower := strings.ToLower(trimmed)
	if lower == "0" || lower == "off" || lower == "none" || lower == "unbounded" {
		return 0, true, true, nil
	}
	parsed, parseErr := strconv.ParseInt(trimmed, 10, 64)
	if parseErr != nil {
		return 0, true, false, fmt.Errorf("%s=%q is not a valid integer MiB value", envName, raw)
	}
	if parsed < 0 {
		return 0, true, false, fmt.Errorf("%s=%q must not be negative", envName, raw)
	}
	if parsed > maxPVFReadCacheMiB {
		return 0, true, false, fmt.Errorf("%s=%q exceeds maximum %d MiB", envName, raw, maxPVFReadCacheMiB)
	}
	return parsed << 20, true, false, nil
}

func readPVFReadCacheBudget(lowMemory bool) pvfReadCacheBudget {
	sharedBytes, sharedSet, sharedDisabled, sharedErr := parsePVFCacheMiBEnv(pvfReadCacheMiBEnv)
	if sharedErr != nil {
		return pvfReadCacheBudget{err: sharedErr}
	}
	textBytes, textSet, textDisabled, textErr := parsePVFCacheMiBEnv(pvfTextCacheMiBEnv)
	if textErr != nil {
		return pvfReadCacheBudget{err: textErr}
	}
	chunkBytes, chunkSet, chunkDisabled, chunkErr := parsePVFCacheMiBEnv(pvfChunkCacheMiBEnv)
	if chunkErr != nil {
		return pvfReadCacheBudget{err: chunkErr}
	}

	if !textSet && sharedSet {
		textBytes, textSet, textDisabled = sharedBytes, true, sharedDisabled
	}
	if !chunkSet && sharedSet {
		chunkBytes, chunkSet, chunkDisabled = sharedBytes, true, sharedDisabled
	}

	if !textSet && !chunkSet {
		if lowMemory {
			return pvfReadCacheBudget{
				textBytes:  defaultLowMemoryPVFCacheBytes,
				chunkBytes: defaultLowMemoryPVFCacheBytes,
			}
		}
		return pvfReadCacheBudget{}
	}

	if textDisabled && chunkDisabled {
		return pvfReadCacheBudget{disabled: true}
	}
	if textDisabled && !chunkSet {
		return pvfReadCacheBudget{disabled: true}
	}
	if chunkDisabled && !textSet {
		return pvfReadCacheBudget{disabled: true}
	}
	if textDisabled || chunkDisabled {
		return pvfReadCacheBudget{
			err: fmt.Errorf("%s and %s cannot disable only one cache half", pvfTextCacheMiBEnv, pvfChunkCacheMiBEnv),
		}
	}

	if !textSet {
		if lowMemory {
			textBytes = defaultLowMemoryPVFCacheBytes
		} else {
			textBytes = chunkBytes
		}
	}
	if !chunkSet {
		if lowMemory {
			chunkBytes = defaultLowMemoryPVFCacheBytes
		} else {
			chunkBytes = textBytes
		}
	}
	return pvfReadCacheBudget{
		textBytes:  textBytes,
		chunkBytes: chunkBytes,
	}
}

func (s *Service) effectivePVFReadCacheBudget() (int64, int64, error) {
	if s == nil {
		return 0, 0, nil
	}
	if s.options.pvfReadCacheErr != nil {
		return 0, 0, s.options.pvfReadCacheErr
	}
	if s.options.pvfReadCacheDisabled {
		return 0, 0, nil
	}
	if s.options.pvfTextCacheBytes > 0 && s.options.pvfChunkCacheBytes > 0 {
		return s.options.pvfTextCacheBytes, s.options.pvfChunkCacheBytes, nil
	}
	if s.options.lowMemory {
		return defaultLowMemoryPVFCacheBytes, defaultLowMemoryPVFCacheBytes, nil
	}
	return 0, 0, nil
}

// 低内存档或显式有界缓存档只在启动阶段丢弃可重建缓存，不在玩家请求中强制GC。
func (s *Service) releaseStartupPVFStageCaches() {
	if s == nil {
		return
	}
	textBytes, chunkBytes, err := s.effectivePVFReadCacheBudget()
	if err != nil || (!s.options.lowMemory && (textBytes <= 0 || chunkBytes <= 0)) {
		return
	}
	s.initialEquipmentMu.Lock()
	defer s.initialEquipmentMu.Unlock()
	if s.initialEquipmentArchive != nil {
		s.initialEquipmentArchive.ReleaseReadCaches()
	}
}

// 业务目录已把所需规则保存为结构化数据。一次性全量扫描形成的解码缓存
// 可以在开放监听前释放，之后只有实际用到的脚本会重新进入缓存。
func (s *Service) releaseStartupPVFReadCaches() {
	if s == nil {
		return
	}
	s.initialEquipmentMu.Lock()
	archive := s.initialEquipmentArchive
	if archive != nil {
		archive.ReleaseReadCaches()
	}
	s.initialEquipmentMu.Unlock()
	if archive != nil {
		// 只在启动预载结束时回收一次，归还扫描期的空闲页；不放到玩家请求路径。
		debug.FreeOSMemory()
	}
}

// 框架传入的已有归档和按路径新开的归档都经过同一预算入口。
func (s *Service) prepareLowMemoryPVFReadCaches(a *platformpvf.Archive) error {
	textBytes, chunkBytes, err := s.effectivePVFReadCacheBudget()
	if err != nil {
		return err
	}
	if textBytes <= 0 || chunkBytes <= 0 || a == nil || a.BoundedReadCacheSnapshot() != nil {
		return nil
	}
	return a.EnableBoundedReadCaches(textBytes, chunkBytes)
}
