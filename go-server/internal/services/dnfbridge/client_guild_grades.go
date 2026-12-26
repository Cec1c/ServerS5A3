package dnfbridge

import (
	"sync"
	"time"

	dnfguild "longheng.io/server/internal/modules/dnf/guild"
)

// Grade packets use registry names and grades, not hydrated character rows.
// Keep them independent of roster opens, channel samples and offline seconds.
type clientGuildGradeEntry struct {
	version   dnfguild.GuildReadVersion
	roster    dnfguild.RosterIdentity
	expiresAt time.Time
	once      sync.Once
	chunks    []currentGuildPacketChunk
	err       error
}

func (s *Service) currentGuildGradeChunks(session *gameSession, op uint16) ([]currentGuildPacketChunk, error) {
	cache := &s.clientGuildRosterCache
	gen := cache.currentGeneration()
	membership, owner, err := s.currentGuildMembershipForSelectedCharacter(session)
	if err != nil {
		return nil, err
	}
	id, owned := membership.GuildID(owner)
	if !owned {
		return buildCurrentGuildGradeChunks(nil, op), nil
	}
	if op != currentGuildGradesOpcode {
		return buildCurrentGuildGradeChunks(&dnfguild.Guild{ID: id}, op), nil
	}
	entry := cache.gradeEntry(id, gen, membership.Version(), membership.RosterIdentity(owner))
	entry.once.Do(func() {
		g, err := membership.RosterProjection(owner)
		if err != nil {
			entry.err = err
			return
		}
		entry.chunks = buildCurrentGuildGradeChunks(g, op)
	})
	return entry.chunks, entry.err
}

// Compare changed revisions and serialize the first build outside the leaf
// lock. A concurrent mutation retires the entry before future readers see it.
func (c *clientGuildRosterCache) gradeEntry(id uint32, gen uint64, version dnfguild.GuildReadVersion, roster dnfguild.RosterIdentity) *clientGuildGradeEntry {
	now := c.now()
	ttl := c.ttl()
	c.mu.Lock()
	prev := c.grades[id]
	ready := prev != nil && ttl > 0 && now.Before(prev.expiresAt) && gen == c.invalidationGen
	same := ready && prev.version == version
	c.mu.Unlock()
	if same {
		return prev
	}
	match := ready && roster.SameProfiles(prev.roster)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := &clientGuildGradeEntry{version: version, roster: roster, expiresAt: now.Add(ttl)}
	if ttl <= 0 || gen != c.invalidationGen {
		return entry
	}
	if existing := c.grades[id]; existing != nil && now.Before(existing.expiresAt) {
		if existing.version == version {
			return existing
		}
		if existing == prev && match {
			prev.version = version
			return prev
		}
	}
	if c.grades == nil {
		c.grades = make(map[uint32]*clientGuildGradeEntry)
	}
	if c.grades[id] == nil && len(c.grades) >= clientGuildRosterCacheMaxGuilds {
		var oldest uint32
		for key, e := range c.grades {
			if oldest == 0 || e.expiresAt.Before(c.grades[oldest].expiresAt) {
				oldest = key
			}
		}
		delete(c.grades, oldest)
	}
	c.grades[id] = entry
	return entry
}
