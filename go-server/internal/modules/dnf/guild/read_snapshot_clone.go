package guild

import (
	r "longheng.io/server/internal/modules/dnf/repository"
	"slices"
)

// Snapshot inputs have already been JSON-decoded and normalized. Copy all
// mutable storage while preserving Display's former omitempty normalization.
func cloneGuild(g *Guild) *Guild {
	if g == nil {
		return nil
	}
	out := *g
	if g.Placements != nil {
		v := *g.Placements
		v.Rows = cloneGuildOmitSlice(v.Rows)
		for i := range v.Rows {
			v.Rows[i].Cells = slices.Clone(v.Rows[i].Cells)
		}
		out.Placements = &v
	}
	if g.RankingActivity != nil {
		v := *g.RankingActivity
		out.RankingActivity = &v
	}
	if g.Guardians != nil {
		v := *g.Guardians
		v.Owned = cloneGuildOmitSlice(v.Owned)
		out.Guardians = &v
	}
	if g.Merchants != nil {
		v := *g.Merchants
		out.Merchants = &v
	}
	if g.Dungeon != nil {
		v := *g.Dungeon
		v.Counts = cloneGuildOmitMap(v.Counts)
		out.Dungeon = &v
	}
	out.MileageHistory = cloneGuildOmitSlice(g.MileageHistory)
	out.Benefits = cloneGuildOmitMap(g.Benefits)
	out.Tags = cloneGuildOmitSlice(g.Tags)
	out.GradeNames = cloneGuildOmitMap(g.GradeNames)
	out.GradePermissions = cloneGuildOmitMap(g.GradePermissions)
	out.Members = cloneGuildOmitMap(g.Members)
	for id, m := range out.Members {
		if m.RankingActivity != nil {
			v := *m.RankingActivity
			m.RankingActivity = &v
		}
		if m.DungeonContributionPoints != nil {
			v := *m.DungeonContributionPoints
			m.DungeonContributionPoints = &v
		}
		if m.RankingPresence != nil {
			v := *m.RankingPresence
			m.RankingPresence = &v
		}
		out.Members[id] = m
	}
	out.Applications = cloneGuildOmitMap(g.Applications)
	out.Invitations = cloneGuildOmitMap(g.Invitations)
	if g.Cargo != nil {
		v := *g.Cargo
		v.Slots = cloneGuildOmitMap(v.Slots)
		for id, item := range v.Slots {
			v.Slots[id] = cloneGuildItem(item)
		}
		v.History = cloneGuildOmitSlice(v.History)
		for i := range v.History {
			v.History[i].Item = cloneGuildItem(v.History[i].Item)
		}
		v.Transfers = cloneGuildOmitMap(v.Transfers)
		out.Cargo = &v
	}
	return &out
}
func cloneGuildItem(item r.ItemStack) r.ItemStack {
	item.RawEntry = cloneGuildOmitSlice(item.RawEntry)
	item.Extra = cloneGuildOmitMap(item.Extra)
	return item
}
func cloneGuildOmitSlice[T any](src []T) []T {
	if len(src) == 0 {
		return nil
	}
	return slices.Clone(src)
}
func cloneGuildOmitMap[K comparable, V any](src map[K]V) map[K]V {
	if len(src) == 0 {
		return nil
	}
	out := make(map[K]V, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
