package dnfbridge

import (
	"context"
	"strconv"

	"longheng.io/server/internal/modules/dnf/guild"
	r "longheng.io/server/internal/modules/dnf/repository"
)

// Resolve the entitlement for the accepted death. Progression subsequently
// revalidates the same character/account; no clear or quest consumer calls this.
func (s *Service) currentGuildMonsterExperienceBonus(ctx context.Context, session *gameSession, base uint32) (uint32, error) {
	return s.currentGuildMonsterExperienceBonusWithCache(ctx, session, base, nil)
}

type currentGuildMonsterExperienceBonusCache struct {
	loaded      bool
	entitlement guild.GuildEntitlement
	found       bool
}

func (s *Service) currentGuildMonsterExperienceBonusWithCache(ctx context.Context, session *gameSession, base uint32, cache *currentGuildMonsterExperienceBonusCache) (uint32, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil || session == nil || base == 0 {
		return 0, nil
	}
	entitlement, found := guild.GuildEntitlement{}, false
	if cache != nil && cache.loaded {
		entitlement, found = cache.entitlement, cache.found
	} else {
		var err error
		entitlement, found, err = guild.ReadGuildEntitlement(ctx, repos.Settings, r.GuildOwner{AccountID: s.accountIDForSession(session), CharacterID: strconv.Itoa(int(session.selectedCharacterID))})
		if err != nil {
			return 0, err
		}
		if cache != nil {
			cache.entitlement, cache.found, cache.loaded = entitlement, found, true
		}
	}
	if !found {
		return 0, nil
	}
	return guild.MonsterExperienceBonus(&guild.Guild{Benefits: entitlement.Benefits}, base, s.gameplayNow()), nil
}
