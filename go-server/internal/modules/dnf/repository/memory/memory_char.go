// 本文件提供角色仓储的内存实现。
// 它只服务本地开发和测试，不作为生产持久化后端。
package memory

import (
	"context"
	"longheng.io/server/internal/modules/dnf/moderation"
	"longheng.io/server/internal/modules/dnf/repository"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"longheng.io/server/internal/platform/db"
)

type memoryCharStore struct {
	*db.MemoryStore[repository.CharacterRecord]
	storyDigestMu sync.Mutex
	clearMu       sync.Mutex
	clears        map[string]moderation.Clear
}

func newMemoryCharStore() *memoryCharStore {
	return &memoryCharStore{
		MemoryStore: db.NewMemoryStore(repository.CharacterKey, repository.CloneCharacter),
	}
}

// Save preserves the two monotonic story-summary scalars when an unrelated
// character-stats writer saves a stale aggregate snapshot.
func (s *memoryCharStore) Save(ctx context.Context, record repository.CharacterRecord) error {
	return s.SaveFields(ctx, record, repository.CharacterSaveFields(ctx)...)
}

func (s *memoryCharStore) SaveFields(ctx context.Context, record repository.CharacterRecord, fields ...repository.CharacterField) error {
	fields = repository.CharacterFields.Normalize(fields)
	if len(fields) == 0 {
		return nil
	}
	s.storyDigestMu.Lock()
	defer s.storyDigestMu.Unlock()
	existing, _, err := s.MemoryStore.Load(ctx, record.CharacterID)
	if err != nil {
		return err
	}
	return s.savePreservingStoryDigest(ctx, repository.MergeCharacterFields(existing, record, fields...))
}

func (s *memoryCharStore) savePreservingStoryDigest(ctx context.Context, record repository.CharacterRecord) error {
	if existing, found, err := s.MemoryStore.Load(ctx, record.CharacterID); err != nil {
		return err
	} else if found {
		if !isLevelUpRollback(ctx) {
			repository.PreserveLevelUpHistory(&record, existing)
		}
		if record.Stats == nil {
			record.Stats = make(map[string]int64, 2)
		}
		for _, key := range []string{
			repository.CharacterStoryDigestLastLevelStatKey,
			repository.CharacterStoryDigestMigrationVersionStatKey,
		} {
			if existing.Stats[key] > record.Stats[key] {
				record.Stats[key] = existing.Stats[key]
			}
		}
	}
	return s.MemoryStore.Save(ctx, record)
}

func (s *memoryCharStore) AdvanceStoryDigest(ctx context.Context, characterID string, level, migrationVersion uint32) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	characterID = strings.TrimSpace(characterID)
	if characterID == "" {
		return repository.ErrCharacterStoryDigestCharacterMissing
	}
	s.storyDigestMu.Lock()
	defer s.storyDigestMu.Unlock()

	record, ok, err := s.Load(ctx, characterID)
	if err != nil {
		return err
	}
	if !ok {
		return repository.ErrCharacterStoryDigestCharacterMissing
	}
	if record.Stats == nil {
		record.Stats = make(map[string]int64, 2)
	}
	if int64(level) > record.Stats[repository.CharacterStoryDigestLastLevelStatKey] {
		record.Stats[repository.CharacterStoryDigestLastLevelStatKey] = int64(level)
	}
	if int64(migrationVersion) > record.Stats[repository.CharacterStoryDigestMigrationVersionStatKey] {
		record.Stats[repository.CharacterStoryDigestMigrationVersionStatKey] = int64(migrationVersion)
	}
	return s.MemoryStore.Save(ctx, record)
}

// CreateCharacter 只用于测试/本地开发的新建路径，模拟 MySQL 的主键和槽位唯一约束。
func (s *memoryCharStore) CreateCharacter(ctx context.Context, record repository.CharacterRecord) error {
	if _, ok, err := s.Load(ctx, record.CharacterID); err != nil || ok {
		if err != nil {
			return err
		}
		return repository.ErrCharacterIDExists
	}
	records, err := s.ListByAccount(ctx, record.AccountID, 0)
	if err != nil {
		return err
	}
	for _, existing := range records {
		if existing.Slot == record.Slot {
			return repository.ErrCharacterSlotOccupied
		}
	}
	return s.Save(ctx, record)
}

// ListByAccount 从内存快照中按槽位顺序返回账号角色列表。
// 该实现只用于测试和本地开发，不写 MySQL/Redis，也不做角色创建规则判断。
func (s *memoryCharStore) ListByAccount(ctx context.Context, accountID string, limit int) ([]repository.CharacterRecord, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, db.ErrRecordKeyRequired
	}
	if limit <= 0 {
		limit = repository.DefaultCharacterSlotLimit
	}
	records := s.Snapshot(func(a, b repository.CharacterRecord) bool {
		if a.Slot == b.Slot {
			return a.CharacterID < b.CharacterID
		}
		return a.Slot < b.Slot
	})
	out := make([]repository.CharacterRecord, 0, minInt(limit, len(records)))
	for _, record := range records {
		if record.AccountID != accountID {
			continue
		}
		if characterDeleteFlag(record) != 0 {
			continue
		}
		out = append(out, repository.CloneCharacter(record))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *memoryCharStore) SwapCharacterSlots(ctx context.Context, accountID string, slotA, slotB int) error {
	return s.swapCharacterSlots(ctx, accountID, slotA, slotB, "", "")
}

func (s *memoryCharStore) SwapCharacterSlotsFromSnapshot(ctx context.Context, accountID string, left, right repository.CharacterRecord) error {
	if left.AccountID != accountID || right.AccountID != accountID || left.CharacterID == "" || right.CharacterID == "" {
		return repository.ErrCharacterSlotMissing
	}
	return s.swapCharacterSlots(ctx, accountID, left.Slot, right.Slot, left.CharacterID, right.CharacterID)
}

func (s *memoryCharStore) swapCharacterSlots(ctx context.Context, accountID string, slotA, slotB int, expectedA, expectedB string) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return db.ErrRecordKeyRequired
	}
	if slotA == slotB && expectedA == "" {
		return nil
	}
	if slotA < 0 || slotA >= repository.DefaultCharacterSlotLimit || slotB < 0 || slotB >= repository.DefaultCharacterSlotLimit {
		return repository.ErrCharacterSlotMissing
	}
	s.storyDigestMu.Lock()
	defer s.storyDigestMu.Unlock()
	records, err := s.ListByAccount(ctx, accountID, repository.DefaultCharacterSlotLimit)
	if err != nil {
		return err
	}
	var left, right repository.CharacterRecord
	leftFound, rightFound := false, false
	for _, record := range records {
		if record.Slot == slotA {
			left, leftFound = record, true
		}
		if record.Slot == slotB {
			right, rightFound = record, true
		}
	}
	if expectedA != "" && (!leftFound || !rightFound || left.CharacterID != expectedA || right.CharacterID != expectedB) {
		return repository.ErrCharacterSlotMissing
	}
	if slotA == slotB {
		return nil
	}
	if !leftFound || !rightFound {
		return nil
	}
	left.Slot, right.Slot = slotB, slotA
	if err := s.savePreservingStoryDigest(ctx, left); err != nil {
		return err
	}
	if err := s.savePreservingStoryDigest(ctx, right); err != nil {
		left.Slot = slotA
		_ = s.savePreservingStoryDigest(context.Background(), left)
		return err
	}
	return nil
}

// FindIDByName 从内存快照中按角色名查找角色 ID。
// 这里只提供测试后端的查询能力，生产路径由 MySQL 索引和 Redis 名字缓存承担。
func (s *memoryCharStore) FindIDByName(ctx context.Context, name string) (string, bool, error) {
	id, _, found, err := s.findIdentityByName(ctx, name, false)
	return id, found, err
}

func (s *memoryCharStore) FindIdentityByName(ctx context.Context, name string) (string, string, bool, error) {
	return s.findIdentityByName(ctx, name, true)
}

func (s *memoryCharStore) findIdentityByName(ctx context.Context, name string, unique bool) (string, string, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return "", "", false, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", false, nil
	}
	match := func(candidate string) bool { return candidate == name }
	if unique {
		// Approximate the name column's case, accent and width folding
		// without changing the ordinary exact-name lookup.
		c := collate.New(language.Und, collate.IgnoreCase, collate.IgnoreDiacritics, collate.IgnoreWidth)
		match = func(candidate string) bool { return c.CompareString(candidate, name) == 0 }
	}
	var id, account string
	found := false
	for _, record := range s.Snapshot(nil) {
		if characterDeleteFlag(record) != 0 || !match(record.Name) {
			continue
		}
		if !unique {
			return record.CharacterID, record.AccountID, true, nil
		}
		if found && (id != record.CharacterID || account != record.AccountID) {
			return "", "", false, repository.ErrCharacterNameAmbiguous
		}
		id, account, found = record.CharacterID, record.AccountID, true
	}
	return id, account, found, nil
}

func characterDeleteFlag(record repository.CharacterRecord) int64 {
	if record.Stats == nil {
		return 0
	}
	if value, ok := record.Stats["delete_flag"]; ok {
		return value
	}
	return 0
}

// NextNumericID 扫描内存角色 ID 并返回下一个数字 ID。
// 该实现不提供跨进程唯一性，只用于测试；生产路径使用 MySQL 最大值加 Redis 原子自增。
func (s *memoryCharStore) NextNumericID(ctx context.Context) (int, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	maxID := 0
	for _, record := range s.Snapshot(nil) {
		id, err := strconv.Atoi(strings.TrimSpace(record.CharacterID))
		if err == nil && id > maxID {
			maxID = id
		}
	}
	return maxID + 1, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
