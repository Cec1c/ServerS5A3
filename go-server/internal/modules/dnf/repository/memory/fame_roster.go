package memory

import (
	"context"

	"longheng.io/server/internal/modules/dnf/repository"
)

func (s *memoryCharStore) ListActiveFameCharacters(ctx context.Context, limit int) ([]repository.FameCharacterSummary, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 50000 {
		limit = 5000
	}
	snap := s.Snapshot(func(a, b repository.CharacterRecord) bool {
		if a.Level != b.Level {
			return a.Level > b.Level
		}
		return a.CharacterID < b.CharacterID
	})
	out := make([]repository.FameCharacterSummary, 0, min(len(snap), limit))
	for _, ch := range snap {
		if ch.Stats["delete_flag"] != 0 || ch.Stats[repository.PVPPrivateCharacterKey] == 1 {
			continue
		}
		growType := int(ch.Stats["grow_type"])
		if growType == 0 && ch.Roster.Entry.PackedJobGrow > 0 {
			growType = int((ch.Roster.Entry.PackedJobGrow >> 8) & 0xFF)
		}
		out = append(out, repository.FameCharacterSummary{
			CharacterID: ch.CharacterID,
			AccountID:   ch.AccountID,
			Name:        ch.Name,
			Job:         ch.Job,
			Level:       ch.Level,
			GrowType:    growType,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, ctx.Err()
}
