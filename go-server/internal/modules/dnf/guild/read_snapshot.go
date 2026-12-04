package guild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"

	r "longheng.io/server/internal/modules/dnf/repository"
)

const guildReadSnapshotSources = 8
const guildReadSnapshotVersions = 3
const guildReadSnapshotMaxBytes = 32 << 20

type guildReadSnapshot struct {
	registry Registry
	owners   map[string]uint32
	revision string
	cached   bool
}
type guildReadSnapshotEntry struct {
	revision string
	snapshot *guildReadSnapshot
}
type guildReadSnapshotCache struct {
	sync.RWMutex
	gate    chan struct{}
	entries []guildReadSnapshotEntry
}

var guildReadSnapshots = struct {
	sync.Mutex
	caches map[*r.GuildSnapshotNamespace]*guildReadSnapshotCache
	order  []*r.GuildSnapshotNamespace
}{caches: map[*r.GuildSnapshotNamespace]*guildReadSnapshotCache{}}

func guildSnapshotCacheFor(namespace *r.GuildSnapshotNamespace) *guildReadSnapshotCache {
	guildReadSnapshots.Lock()
	defer guildReadSnapshots.Unlock()
	if cache := guildReadSnapshots.caches[namespace]; cache != nil {
		return cache
	}
	for len(guildReadSnapshots.order) >= guildReadSnapshotSources {
		old := guildReadSnapshots.order[0]
		guildReadSnapshots.order = guildReadSnapshots.order[1:]
		delete(guildReadSnapshots.caches, old)
	}
	cache := &guildReadSnapshotCache{gate: make(chan struct{}, 1)}
	guildReadSnapshots.caches[namespace] = cache
	guildReadSnapshots.order = append(guildReadSnapshots.order, namespace)
	return cache
}

func newGuildReadSnapshot(reg Registry) (*guildReadSnapshot, error) {
	snapshot := &guildReadSnapshot{registry: Registry{Guilds: reg.Guilds, Ranking: reg.Ranking}, owners: map[string]uint32{}}
	if reg.DungeonPolicy != nil {
		policy := *reg.DungeonPolicy
		snapshot.registry.DungeonPolicy = &policy
	}
	for id, g := range reg.Guilds {
		for characterID := range g.Members {
			if _, dup := snapshot.owners[characterID]; dup {
				return nil, ErrInvalidRegistry
			}
			snapshot.owners[characterID] = id
		}
	}
	return snapshot, nil
}

// WarmGuildReadSnapshot fills the shared immutable cache before a caller opens
// its repeatable-read transaction. Settings.Load returns its connection before
// hashing/decoding; waiters at the single-flight gate hold no transaction.
// Transactional readers still validate their own revision in loadGuildReadSnapshot.
func WarmGuildReadSnapshot(ctx context.Context, settings r.SettingsRepository) error {
	reader, ok := settings.(r.GuildSnapshotRevisionReader)
	if !ok || reader.GuildSnapshotNamespace() == nil {
		return nil
	}
	_, err := loadGuildReadSnapshot(ctx, settings)
	return err
}

// The cached registry is immutable and never returned to callers. Every hit
// validates the source fingerprint, including inside repeatable-read views.
func loadGuildReadSnapshot(ctx context.Context, settings r.SettingsRepository) (*guildReadSnapshot, error) {
	reader, ok := settings.(r.GuildSnapshotRevisionReader)
	if !ok || reader.GuildSnapshotNamespace() == nil {
		if settings == nil {
			return nil, ErrRepositoryUnavailable
		}
		record, found, err := settings.Load(ctx, RegistryScope)
		if err != nil {
			return nil, err
		}
		raw := record.Values[registryStateKey]
		if !found || strings.TrimSpace(raw) == "" {
			snapshot, err := newGuildReadSnapshot(NewRegistry())
			if err != nil {
				return nil, err
			}
			snapshot.revision = "empty"
			return snapshot, nil
		}
		rawBytes := []byte(raw)
		var reg Registry
		if err := json.Unmarshal(rawBytes, &reg); err != nil {
			return nil, err
		}
		if err := validateRegistry(reg); err != nil {
			return nil, err
		}
		normalizeRegistry(&reg)
		snapshot, err := newGuildReadSnapshot(reg)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(rawBytes)
		snapshot.revision = hex.EncodeToString(digest[:])
		return snapshot, nil
	}
	cache := guildSnapshotCacheFor(reader.GuildSnapshotNamespace())
	revision, found, err := reader.LoadGuildSnapshotRevision(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		snapshot, err := newGuildReadSnapshot(NewRegistry())
		if err != nil {
			return nil, err
		}
		snapshot.revision = "empty"
		return snapshot, nil
	}
	if snapshot := cache.lookup(revision); snapshot != nil {
		return snapshot, nil
	}
	select {
	case cache.gate <- struct{}{}:
		defer func() { <-cache.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for attempt := 0; attempt < 3; attempt++ {
		revision, found, err := reader.LoadGuildSnapshotRevision(ctx)
		if err != nil {
			return nil, err
		}
		if !found {
			snapshot, err := newGuildReadSnapshot(NewRegistry())
			if err != nil {
				return nil, err
			}
			snapshot.revision = "empty"
			return snapshot, nil
		}
		if snapshot := cache.lookup(revision); snapshot != nil {
			return snapshot, nil
		}
		record, exists, err := settings.Load(ctx, RegistryScope)
		if err != nil {
			return nil, err
		}
		raw := record.Values[registryStateKey]
		rawBytes := []byte(raw)
		digest := sha256.Sum256(rawBytes)
		var hexBuf [64]byte
		hex.Encode(hexBuf[:], digest[:])
		if !exists || revision != "" && string(hexBuf[:]) != revision {
			continue
		}
		after, stillFound, err := reader.LoadGuildSnapshotRevision(ctx)
		if err != nil {
			return nil, err
		}
		if !stillFound || after != revision {
			continue
		}
		reg := NewRegistry()
		if strings.TrimSpace(raw) != "" {
			if err = json.Unmarshal(rawBytes, &reg); err != nil {
				return nil, err
			}
			if err = validateRegistry(reg); err != nil {
				return nil, err
			}
			normalizeRegistry(&reg)
		}
		snapshot, err := newGuildReadSnapshot(reg)
		if err != nil {
			return nil, err
		}
		if revision != "" {
			snapshot.revision = revision
		} else {
			snapshot.revision = string(hexBuf[:])
		}
		if len(raw) <= guildReadSnapshotMaxBytes {
			snapshot.cached = true
			cache.Lock()
			cache.entries = append([]guildReadSnapshotEntry{{revision: revision, snapshot: snapshot}}, cache.entries...)
			if len(cache.entries) > guildReadSnapshotVersions {
				cache.entries = cache.entries[:guildReadSnapshotVersions]
			}
			cache.Unlock()
		}
		return snapshot, nil
	}
	return nil, ErrRankingSnapshotChanged
}

func (cache *guildReadSnapshotCache) lookup(revision string) *guildReadSnapshot {
	cache.RLock()
	defer cache.RUnlock()
	for _, entry := range cache.entries {
		if entry.revision == revision {
			return entry.snapshot
		}
	}
	return nil
}

func (snapshot *guildReadSnapshot) owned(owner r.GuildOwner) *Guild {
	id, found := snapshot.owners[owner.CharacterID]
	if !found {
		return nil
	}
	g := snapshot.registry.Guilds[id]
	member, found := g.Members[owner.CharacterID]
	if !found || member.AccountID != owner.AccountID {
		return nil
	}
	return g
}

// GuildReadMembership binds one operation to one immutable registry view and
// one character. Acquire a new handle for each read operation, then validate
// the authoritative character before requesting a display or entitlement.
type GuildReadMembership struct {
	snapshot    *guildReadSnapshot
	characterID string
}

func ReadGuildMembership(ctx context.Context, settings r.SettingsRepository, characterID string) (*GuildReadMembership, bool, error) {
	snapshot, err := loadGuildReadSnapshot(ctx, settings)
	if err != nil {
		return nil, false, err
	}
	_, found := snapshot.owners[characterID]
	if !found {
		return nil, false, nil
	}
	return &GuildReadMembership{snapshot: snapshot, characterID: characterID}, true, nil
}

func (membership *GuildReadMembership) Display(owner r.GuildOwner) (*Guild, error) {
	if membership == nil || membership.characterID != owner.CharacterID {
		return nil, nil
	}
	return membership.snapshot.display(owner)
}

func (membership *GuildReadMembership) Entitlement(owner r.GuildOwner) (GuildEntitlement, bool) {
	if membership == nil || membership.characterID != owner.CharacterID {
		return GuildEntitlement{}, false
	}
	return membership.snapshot.entitlement(owner)
}

// ReadGuildDisplay returns a detached display object. Mutations by packet
// projection cannot poison another session's membership or cached facts.
func ReadGuildDisplay(ctx context.Context, settings r.SettingsRepository, owner r.GuildOwner) (*Guild, error) {
	snapshot, err := loadGuildReadSnapshot(ctx, settings)
	if err != nil {
		return nil, err
	}
	return snapshot.display(owner)
}

func (snapshot *guildReadSnapshot) display(owner r.GuildOwner) (*Guild, error) {
	g := snapshot.owned(owner)
	if g == nil {
		return nil, nil
	}
	return cloneGuild(g), nil
}

type GuildEntitlement struct {
	ID       uint32
	Mark     byte
	Name     string
	Benefits map[byte]Benefit
}

// ReadGuildEntitlement copies only membership-checked metadata and benefits.
// It exposes neither mutable member maps nor historical reward receipts.
func ReadGuildEntitlement(ctx context.Context, settings r.SettingsRepository, owner r.GuildOwner) (GuildEntitlement, bool, error) {
	snapshot, err := loadGuildReadSnapshot(ctx, settings)
	if err != nil {
		return GuildEntitlement{}, false, err
	}
	result, found := snapshot.entitlement(owner)
	return result, found, nil
}

func (snapshot *guildReadSnapshot) entitlement(owner r.GuildOwner) (GuildEntitlement, bool) {
	g := snapshot.owned(owner)
	if g == nil {
		return GuildEntitlement{}, false
	}
	result := GuildEntitlement{ID: g.ID, Mark: g.Mark, Name: g.Name, Benefits: make(map[byte]Benefit, len(g.Benefits))}
	for kind, value := range g.Benefits {
		result.Benefits[kind] = value
	}
	return result, true
}

// GuildID returns the guild ID owned by owner without cloning the member map.
func (membership *GuildReadMembership) GuildID(owner r.GuildOwner) (uint32, bool) {
	if membership == nil || membership.snapshot == nil || membership.characterID != owner.CharacterID {
		return 0, false
	}
	g := membership.snapshot.owned(owner)
	if g == nil {
		return 0, false
	}
	return g.ID, true
}

// GuildReadVersion identifies immutable registry contents in this process.
// It has no mutable fields and is meaningful only within a bounded read fanout
// or process-local read cache.
type GuildReadVersion struct {
	snapshot *guildReadSnapshot
	revision string
}

func (m *GuildReadMembership) Version() GuildReadVersion {
	if m == nil || m.snapshot == nil {
		return GuildReadVersion{}
	}
	if m.snapshot.cached {
		return GuildReadVersion{snapshot: m.snapshot}
	}
	return GuildReadVersion{revision: m.snapshot.revision}
}
