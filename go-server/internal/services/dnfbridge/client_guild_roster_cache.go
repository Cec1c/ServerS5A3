package dnfbridge

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	defaultClientGuildRosterCacheTTL       = 3 * time.Second
	clientGuildRosterCacheMaxGuilds        = 64
	clientGuildRosterCacheMaxChunkVariants = 8
	clientGuildRosterCacheMaxInflight      = 32
)

var errClientGuildRosterWait = errors.New("client guild roster cache wait")

type clientGuildRosterHydrateKey struct {
	guildID uint32
	version dnfguild.GuildReadVersion
}

type clientGuildRosterChunkKey struct {
	opcode      uint16
	full        bool
	cursor      bool
	region      byte
	sampledSec  int64
	onlineState string
}

type clientGuildRosterChunkFlightKey struct {
	guildID uint32
	version dnfguild.GuildReadVersion
	chunk   clientGuildRosterChunkKey
}

type clientGuildRosterEntry struct {
	roster    dnfguild.RosterIdentity
	version   dnfguild.GuildReadVersion
	g         *dnfguild.Guild // immutable after publish
	expiresAt time.Time
	chunks    map[clientGuildRosterChunkKey][]currentGuildPacketChunk
	chunkOrd  []clientGuildRosterChunkKey
}

type clientGuildRosterHydrateFlight struct {
	previous        *clientGuildRosterEntry
	done            chan struct{}
	invalidationGen uint64
	retired         bool
}

type clientGuildRosterChunkFlight struct {
	done            chan struct{}
	invalidationGen uint64
	retired         bool
	chunks          []currentGuildPacketChunk
	valid           bool
}

type clientGuildRosterLookupOutcome int

const (
	clientGuildRosterLookupHit clientGuildRosterLookupOutcome = iota
	clientGuildRosterLookupWait
	clientGuildRosterLookupBuild
	clientGuildRosterLookupBypass
)

// clientGuildRosterCache caches short-TTL immutable hydrated guild display
// snapshots and encoded roster chunks for explicit client opens (source=="client").
// Leaf lock only: mu is NEVER held across WithinGuildRead, DB I/O, or socket writes.
type clientGuildRosterCache struct {
	mu              sync.Mutex
	entries         map[uint32]*clientGuildRosterEntry
	grades          map[uint32]*clientGuildGradeEntry
	inflight        map[clientGuildRosterHydrateKey]*clientGuildRosterHydrateFlight
	chunkInflight   map[clientGuildRosterChunkFlightKey]*clientGuildRosterChunkFlight
	invalidationGen uint64
	nowFn           func() time.Time
	ttlOverride     time.Duration
	// rosterChunksBuilder is a test seam; production leaves it nil and uses
	// buildCurrentGuildMemberListChunks directly.
	rosterChunksBuilder func(*dnfguild.Guild, uint16, bool, bool, map[string]byte, time.Time, byte) []currentGuildPacketChunk
}

func (c *clientGuildRosterCache) now() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *clientGuildRosterCache) ttl() time.Duration {
	if c == nil {
		return 0
	}
	if c.ttlOverride < 0 {
		return 0
	}
	if c.ttlOverride > 0 {
		return c.ttlOverride
	}
	return defaultClientGuildRosterCacheTTL
}

func (c *clientGuildRosterCache) invalidateAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.invalidationGen++
	clear(c.entries)
	clear(c.grades)
	for k, f := range c.inflight {
		f.retired = true
		delete(c.inflight, k)
	}
	for k, f := range c.chunkInflight {
		f.retired = true
		delete(c.chunkInflight, k)
	}
	c.mu.Unlock()
}

func (c *clientGuildRosterCache) invalidateGuild(guildID uint32) {
	if c == nil {
		return
	}
	if guildID == 0 {
		c.invalidateAll()
		return
	}
	c.mu.Lock()
	c.invalidationGen++
	delete(c.entries, guildID)
	delete(c.grades, guildID)
	for k, f := range c.inflight {
		if k.guildID == guildID {
			f.retired = true
			delete(c.inflight, k)
		}
	}
	for k, f := range c.chunkInflight {
		if k.guildID == guildID {
			f.retired = true
			delete(c.chunkInflight, k)
		}
	}
	c.mu.Unlock()
}

var testBeforeClientGuildRosterCacheLookupHook func()

func (c *clientGuildRosterCache) currentGeneration() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	gen := c.invalidationGen
	c.mu.Unlock()
	return gen
}

func (s *Service) noteGuildStateMutated(guildID uint32) {
	if s == nil {
		return
	}
	s.clientGuildRosterCache.invalidateGuild(guildID)
	s.guildMutationGate.MarkMutated()
}

func (c *clientGuildRosterCache) lookupOrStartHydrate(
	guildID uint32,
	version dnfguild.GuildReadVersion,
	preReadGen uint64,
	allowWait bool,
	canPublish bool,
) (clientGuildRosterLookupOutcome, *dnfguild.Guild, *clientGuildRosterHydrateFlight) {
	if c == nil || guildID == 0 || c.ttl() <= 0 {
		return clientGuildRosterLookupBypass, nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if entry, ok := c.entries[guildID]; ok {
		if entry.g != nil && entry.version == version && now.Before(entry.expiresAt) {
			return clientGuildRosterLookupHit, entry.g, nil
		}
		if !now.Before(entry.expiresAt) {
			delete(c.entries, guildID)
		}
	}
	key := clientGuildRosterHydrateKey{guildID: guildID, version: version}
	if existing, waiting := c.inflight[key]; waiting && !existing.retired {
		if allowWait {
			return clientGuildRosterLookupWait, nil, existing
		}
		return clientGuildRosterLookupBypass, nil, nil
	}
	// Do not start a publishable flight from an RR snapshot that predates a
	// cache invalidation or overlapped an active character/guild mutation.
	if !canPublish || c.invalidationGen != preReadGen || len(c.inflight) >= clientGuildRosterCacheMaxInflight {
		return clientGuildRosterLookupBypass, nil, nil
	}
	if c.inflight == nil {
		c.inflight = make(map[clientGuildRosterHydrateKey]*clientGuildRosterHydrateFlight)
	}
	flight := &clientGuildRosterHydrateFlight{
		previous:        c.entries[guildID],
		done:            make(chan struct{}),
		invalidationGen: preReadGen,
	}
	c.inflight[key] = flight
	return clientGuildRosterLookupBuild, nil, flight
}

func (c *clientGuildRosterCache) storeGuildLocked(guildID uint32, entry *clientGuildRosterEntry) {
	now := c.now()
	if !now.Before(entry.expiresAt) || entry.g == nil || guildID == 0 {
		return
	}
	if c.entries == nil {
		c.entries = make(map[uint32]*clientGuildRosterEntry)
	}
	if _, exists := c.entries[guildID]; !exists && len(c.entries) >= clientGuildRosterCacheMaxGuilds {
		for id, e := range c.entries {
			if !now.Before(e.expiresAt) {
				delete(c.entries, id)
			}
		}
		if len(c.entries) >= clientGuildRosterCacheMaxGuilds {
			var oldestID uint32
			var oldestAt time.Time
			first := true
			for id, e := range c.entries {
				if first || e.expiresAt.Before(oldestAt) {
					oldestID, oldestAt, first = id, e.expiresAt, false
				}
			}
			if !first {
				delete(c.entries, oldestID)
			}
		}
	}
	c.entries[guildID] = entry
}

func (c *clientGuildRosterCache) finishHydrateFlight(
	guildID uint32,
	version dnfguild.GuildReadVersion,
	flight *clientGuildRosterHydrateFlight,
	entry *clientGuildRosterEntry,
	canCommit func() bool,
) {
	if c == nil || flight == nil {
		return
	}
	key := clientGuildRosterHydrateKey{guildID: guildID, version: version}
	c.mu.Lock()
	active := !flight.retired && c.inflight[key] == flight && c.invalidationGen == flight.invalidationGen
	if active && entry != nil && (canCommit == nil || canCommit()) {
		c.storeGuildLocked(guildID, entry)
	}
	if c.inflight[key] == flight {
		delete(c.inflight, key)
	}
	c.mu.Unlock()
	close(flight.done)
}

func (c *clientGuildRosterCache) storeGuildIfCurrent(
	guildID uint32,
	entry *clientGuildRosterEntry,
	expectedGen uint64,
	canCommit func() bool,
) {
	if c == nil || entry == nil || guildID == 0 || c.ttl() <= 0 {
		return
	}
	c.mu.Lock()
	if c.invalidationGen == expectedGen && (canCommit == nil || canCommit()) {
		c.storeGuildLocked(guildID, entry)
	}
	c.mu.Unlock()
}

func encodeGuildOnlineChannelsKey(online map[string]byte) string {
	if len(online) == 0 {
		return ""
	}
	type pair struct {
		id uint16
		ch byte
	}
	pairs := make([]pair, 0, len(online))
	for idStr, ch := range online {
		n, err := strconv.ParseUint(idStr, 10, 16)
		if err != nil || n == 0 {
			continue
		}
		pairs = append(pairs, pair{id: uint16(n), ch: ch})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].id < pairs[j].id })
	buf := make([]byte, len(pairs)*3)
	for i, p := range pairs {
		buf[i*3] = byte(p.id)
		buf[i*3+1] = byte(p.id >> 8)
		buf[i*3+2] = p.ch
	}
	return string(buf)
}

func (c *clientGuildRosterCache) sharedRosterChunks(
	g *dnfguild.Guild,
	version dnfguild.GuildReadVersion,
	opcode uint16,
	full, cursor bool,
	online map[string]byte,
	sampledAt time.Time,
	region byte,
) []currentGuildPacketChunk {
	if c == nil || g == nil || !full || c.ttl() <= 0 {
		return buildCurrentGuildMemberListChunks(g, opcode, full, cursor, online, sampledAt, region)
	}
	chunkKey := clientGuildRosterChunkKey{
		opcode:      opcode,
		full:        full,
		cursor:      cursor,
		region:      region,
		sampledSec:  sampledAt.Unix(),
		onlineState: encodeGuildOnlineChannelsKey(online),
	}
	flightKey := clientGuildRosterChunkFlightKey{
		guildID: g.ID,
		version: version,
		chunk:   chunkKey,
	}
	for attempt := 0; attempt < 2; attempt++ {
		c.mu.Lock()
		now := c.now()
		entry := c.entries[g.ID]
		if entry == nil || entry.g != g || entry.version != version || !now.Before(entry.expiresAt) {
			builder := c.rosterChunksBuilder
			c.mu.Unlock()
			if builder == nil {
				builder = buildCurrentGuildMemberListChunks
			}
			return builder(g, opcode, full, cursor, online, sampledAt, region)
		}
		if chunks, ok := entry.chunks[chunkKey]; ok && chunks != nil {
			c.mu.Unlock()
			return chunks
		}
		if existing, waiting := c.chunkInflight[flightKey]; waiting && !existing.retired {
			done := existing.done
			c.mu.Unlock()
			<-done
			if existing.valid && existing.chunks != nil {
				return existing.chunks
			}
			continue
		}
		builder := c.rosterChunksBuilder
		var flight *clientGuildRosterChunkFlight
		if len(c.chunkInflight) < clientGuildRosterCacheMaxInflight {
			if c.chunkInflight == nil {
				c.chunkInflight = make(map[clientGuildRosterChunkFlightKey]*clientGuildRosterChunkFlight)
			}
			flight = &clientGuildRosterChunkFlight{
				done:            make(chan struct{}),
				invalidationGen: c.invalidationGen,
			}
			c.chunkInflight[flightKey] = flight
		}
		c.mu.Unlock()

		if builder == nil {
			builder = buildCurrentGuildMemberListChunks
		}
		var chunks []currentGuildPacketChunk
		builtOK := false
		if flight != nil {
			defer func() {
				c.mu.Lock()
				active := builtOK && !flight.retired && c.chunkInflight[flightKey] == flight && c.invalidationGen == flight.invalidationGen
				if active {
					flight.chunks = chunks
					flight.valid = true
				}
				if c.chunkInflight[flightKey] == flight {
					delete(c.chunkInflight, flightKey)
				}
				if active {
					if e := c.entries[g.ID]; e != nil && e.g == g && e.version == version && c.now().Before(e.expiresAt) {
						c.storeChunkLocked(e, chunkKey, chunks)
					}
				}
				c.mu.Unlock()
				close(flight.done)
			}()
		}
		chunks = builder(g, opcode, full, cursor, online, sampledAt, region)
		builtOK = true
		if flight == nil {
			c.mu.Lock()
			if e := c.entries[g.ID]; e != nil && e.g == g && e.version == version && c.now().Before(e.expiresAt) {
				c.storeChunkLocked(e, chunkKey, chunks)
			}
			c.mu.Unlock()
		}
		return chunks
	}
	return buildCurrentGuildMemberListChunks(g, opcode, full, cursor, online, sampledAt, region)
}

func (c *clientGuildRosterCache) storeChunkLocked(entry *clientGuildRosterEntry, key clientGuildRosterChunkKey, chunks []currentGuildPacketChunk) {
	if entry.chunks == nil {
		entry.chunks = make(map[clientGuildRosterChunkKey][]currentGuildPacketChunk, 4)
	}
	if _, exists := entry.chunks[key]; !exists {
		if len(entry.chunkOrd) >= clientGuildRosterCacheMaxChunkVariants {
			evict := entry.chunkOrd[0]
			entry.chunkOrd = entry.chunkOrd[1:]
			delete(entry.chunks, evict)
		}
		entry.chunkOrd = append(entry.chunkOrd, key)
	}
	entry.chunks[key] = chunks
}

// readCurrentGuildDisplayClientCached serves explicit client full-roster opens
// (source == "client", contribution == false, hydrateMembers == true) using the
// short-TTL process-local cache. Viewer ownership and delete_flag==0 are always
// verified authoritatively in MariaDB inside WithinGuildRead (single-row PK
// lookup on cache hit). Every registry revision refreshes the projection and
// chunks. Only verified profile fields can carry over within the original TTL.
// Waiters exit WithinGuildRead before waiting on an in-flight hydration.
func (s *Service) readCurrentGuildDisplayClientCached(ctx context.Context, source boundGameSessionCharacter) (*dnfguild.Guild, dnfguild.GuildReadVersion, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	repos, ok := s.repositoryGroup()
	if !ok {
		return nil, dnfguild.GuildReadVersion{}, dnfguild.ErrRepositoryUnavailable
	}
	reader, ok := repos.Guild.(dnfrepo.GuildReadUnitOfWork)
	if !ok {
		return nil, dnfguild.GuildReadVersion{}, dnfguild.ErrRepositoryUnavailable
	}
	owner := dnfrepo.GuildOwner{
		CharacterID: strconv.Itoa(int(source.character)),
		AccountID:   s.accountIDForSession(source.session),
	}
	cache := &s.clientGuildRosterCache

	for attempt := 0; attempt < 2; attempt++ {
		// Capture invalidationGen and mutation stability snapshots strictly BEFORE
		// WithinGuildRead opens its REPEATABLE READ snapshot (and refresh on retry
		// after waiting on singleflight), so a soft-delete/rename that invalidates
		// cache after the RR snapshot is established can never be overwritten by
		// this older RR read.
		preReadGen := cache.currentGeneration()
		preDeleteSnap := s.characterDeleteGate.Snapshot()
		preRenameSnap := s.characterRenameGate.Snapshot()
		preGuildSnap := s.guildMutationGate.Snapshot()
		stillPublishable := func() bool {
			return preDeleteSnap.valid && preRenameSnap.valid && preGuildSnap.valid &&
				s.characterDeleteGate.IsStable(preDeleteSnap) &&
				s.characterRenameGate.IsStable(preRenameSnap) &&
				s.guildMutationGate.IsStable(preGuildSnap)
		}
		var (
			result     *dnfguild.Guild
			resultVer  dnfguild.GuildReadVersion
			waitFlight *clientGuildRosterHydrateFlight
		)
		allowWait := attempt == 0
		err := reader.WithinGuildRead(ctx, func(view dnfrepo.GuildReadView) error {
			if !s.boundGameSessionCharacterCurrent(source) {
				return dnfguild.ErrCharacterNotFound
			}
			registryStart := s.performanceStart()
			membership, _, err := dnfguild.ReadGuildMembership(ctx, view.Settings, owner.CharacterID)
			if err != nil {
				s.performanceEnd(perfGuildRegistryRead, registryStart, err)
				return err
			}
			if membership == nil {
				s.performanceEnd(perfGuildRegistryRead, registryStart, nil)
				current, charErr := view.Characters.LoadGuildCharacters(ctx, []string{owner.CharacterID})
				if charErr != nil {
					return charErr
				}
				actor, found := current[owner.CharacterID]
				if !found || actor.CharacterID != owner.CharacterID || actor.AccountID != owner.AccountID || actor.DeleteFlag != 0 {
					return dnfguild.ErrCharacterNotFound
				}
				return nil
			}
			guildID, owned := membership.GuildID(owner)
			if !owned {
				s.performanceEnd(perfGuildRegistryRead, registryStart, nil)
				current, charErr := view.Characters.LoadGuildCharacters(ctx, []string{owner.CharacterID})
				if charErr != nil {
					return charErr
				}
				actor, found := current[owner.CharacterID]
				if !found || actor.CharacterID != owner.CharacterID || actor.AccountID != owner.AccountID || actor.DeleteFlag != 0 {
					return dnfguild.ErrCharacterNotFound
				}
				return nil
			}

			ver := membership.Version()
			if testBeforeClientGuildRosterCacheLookupHook != nil {
				testBeforeClientGuildRosterCacheLookupHook()
			}
			outcome, cachedGuild, flight := cache.lookupOrStartHydrate(guildID, ver, preReadGen, allowWait, stillPublishable())
			if outcome == clientGuildRosterLookupHit && cachedGuild != nil {
				if m, member := cachedGuild.Members[owner.CharacterID]; member && m.AccountID == owner.AccountID {
					s.performanceEnd(perfGuildRegistryRead, registryStart, nil)
					current, charErr := view.Characters.LoadGuildCharacters(ctx, []string{owner.CharacterID})
					if charErr != nil {
						return charErr
					}
					actor, found := current[owner.CharacterID]
					if !found || actor.CharacterID != owner.CharacterID || actor.AccountID != owner.AccountID || actor.DeleteFlag != 0 {
						return dnfguild.ErrCharacterNotFound
					}
					result = cachedGuild
					resultVer = ver
					return nil
				}
				// Viewer was previously filtered out of the cached snapshot (e.g.
				// deleted then restored). Bypass cache and hydrate authoritatively.
				outcome = clientGuildRosterLookupBypass
			}
			if outcome == clientGuildRosterLookupWait && flight != nil {
				s.performanceEnd(perfGuildRegistryRead, registryStart, nil)
				waitFlight = flight
				return errClientGuildRosterWait
			}

			var built *clientGuildRosterEntry
			if outcome == clientGuildRosterLookupBuild && flight != nil {
				defer func() {
					cache.finishHydrateFlight(guildID, ver, flight, built, stillPublishable)
				}()
			}

			g, projErr := membership.RosterProjection(owner)
			s.performanceEnd(perfGuildRegistryRead, registryStart, projErr)
			if projErr != nil {
				return projErr
			}
			roster := membership.RosterIdentity(owner)
			var profiles *clientGuildRosterEntry
			if flight != nil && flight.previous != nil && g != nil {
				prev := flight.previous
				// A filtered snapshot cannot supply every character. Never use
				// it to reintroduce a missing, deleted or reassigned member.
				if len(prev.g.Members) == len(g.Members) && cache.now().Before(prev.expiresAt) && roster.SameProfiles(prev.roster) {
					profiles = prev
				}
			}
			ids := []string{owner.CharacterID}
			if g != nil && profiles == nil {
				ids = make([]string, 0, len(g.Members))
				for id := range g.Members {
					ids = append(ids, id)
				}
			}
			s.guildRosterCounter(guildSummaryMembers, int64(len(ids)))
			summaryStart := s.performanceStart()
			readCtx, counts := dnfrepo.WithGuildReadCounts(ctx)
			characters, charErr := view.Characters.LoadGuildCharacters(readCtx, ids)
			s.performanceEnd(perfGuildMemberSummaryRead, summaryStart, charErr)
			s.guildRosterCounter(guildSummaryQueries, counts.Queries)
			s.guildRosterCounter(guildSummaryRows, int64(len(characters)))
			if charErr != nil {
				s.guildRosterCounter(guildSummaryFailed, 1)
				return charErr
			}
			actor, found := characters[owner.CharacterID]
			if !found || actor.CharacterID != owner.CharacterID || actor.AccountID != owner.AccountID || actor.DeleteFlag != 0 {
				return dnfguild.ErrCharacterNotFound
			}
			if g == nil {
				return nil
			}
			for id, m := range g.Members {
				if profiles != nil {
					c := profiles.g.Members[id]
					m.Name, m.Level, m.Job, m.GrowType = c.Name, c.Level, c.Job, c.GrowType
					g.Members[id] = m
					continue
				}
				c, found := characters[m.CharacterID]
				if !found || c.AccountID != m.AccountID || c.DeleteFlag != 0 {
					delete(g.Members, id)
					continue
				}
				m.Name, m.Level, m.Job, m.GrowType = c.Name, c.Level, c.Job, strconv.FormatInt(c.GrowType, 10)
				g.Members[id] = m
			}
			if (ctx == nil || ctx.Err() == nil) && stillPublishable() {
				expires := cache.now().Add(cache.ttl())
				if profiles != nil {
					expires = profiles.expiresAt // repeated presence writes must not slide the TTL
				}
				built = &clientGuildRosterEntry{g: g, version: ver, roster: roster, expiresAt: expires}
				if outcome == clientGuildRosterLookupBypass {
					cache.storeGuildIfCurrent(guildID, built, preReadGen, stillPublishable)
				}
			}
			result = g
			resultVer = ver
			return nil
		})
		if errors.Is(err, errClientGuildRosterWait) && waitFlight != nil {
			select {
			case <-waitFlight.done:
				continue
			case <-ctx.Done():
				return nil, dnfguild.GuildReadVersion{}, ctx.Err()
			}
		}
		return result, resultVer, err
	}
	return nil, dnfguild.GuildReadVersion{}, ctx.Err()
}
