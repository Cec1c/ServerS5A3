package dnfbridge

import (
	"bytes"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"
	"longheng.io/server/internal/modules/dnf/raid"
)

func currentRaidSearchName(raw []byte) (string, bool) {
	if len(raw) > 1020 {
		return "", false
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw)
	if err != nil {
		return "", false
	}
	encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes(decoded)
	name := string(decoded)
	if err != nil || !bytes.Equal(raw, encoded) || len(utf16.Encode([]rune(name))) > 255 {
		return "", false
	}
	for _, c := range name {
		if unicode.IsControl(c) {
			return "", false
		}
	}
	return strings.ToLower(name), true
}

type currentRaidDirectoryCandidate struct {
	key            uint32
	name           []byte
	normalizedName string
	route          byte
	status         byte
	phase          byte
	flags          [4]byte
	memberCount    int
	leader         runtimeRaidMemberState
	leaderClears   byte
	started        bool
}

// Copy the displayed leader only if the bounded roster has distinct, nonzero
// owners and contains that leader. An invalid leader stays zero and fails the
// codec if the row is selected, just as a malformed row on the old page did.
func currentRaidDirectorySnapshot(key uint32, state *runtimeRaidState) currentRaidDirectoryCandidate {
	status, phase := currentRuntimeRaidStatus(*state)
	row := currentRaidDirectoryCandidate{key: state.RaidKey, name: bytes.Clone(state.NameBytes),
		route: state.RouteOrRaidType, status: status, phase: phase, started: state.Started,
		flags: [4]byte{state.CurrentUIFlags[0], state.CurrentUIFlags[1]}, memberCount: len(state.Members)}
	if row.key != key || row.memberCount > raid.MaxAttackPartyMembers {
		return row
	}
	var leader runtimeRaidMemberState
	seen := make(map[uint16]bool)
	for _, member := range state.Members {
		if member.CharID == 0 || seen[member.CharID] {
			return row
		}
		seen[member.CharID] = true
		if member.CharID == state.LeaderID {
			leader = member
		}
	}
	row.leader = leader
	row.leaderClears = currentRaidMemberPhaseClearCount(*state, leader.CharID)
	return row
}

func (c *currentRaidDirectoryCandidate) directoryRow(s *Service) raid.CurrentDirectoryRow {
	m := c.leader
	solo := m.OrdinaryPartySolo
	if m.CharID != 0 && c.route <= 1 {
		planned := !c.started && m.RecruitingPlacementExplicit && m.GroupIndex > 0 &&
			m.GroupIndex <= currentRaidGroupMaximum(runtimeRaidState{RouteOrRaidType: c.route})
		solo = false
		if !planned {
			party, found := s.runtimePartyManagerForService().SnapshotByUser(m.CharID, 0)
			solo = !found || len(party.Members) < 2
		}
	}
	if solo {
		m.GroupIndex, m.SlotOrder = 0, 0
	}
	record := raid.MemberRecord{CharKey: m.CharID, Field4: m.UserState, Name: m.Name,
		Field40: m.Job, Field44: m.GrowType, GroupIndex: m.GroupIndex, SlotOrder: m.SlotOrder,
		Field48: m.Level, Field56: c.leaderClears, Field66BoolSource: 1}
	return raid.CurrentDirectoryRow{RaidKey: c.key, NameBytes: c.name, Route: c.route,
		State: c.status, Phase: c.phase, Flags: c.flags, Leader: raid.CurrentMemberRecord{Core: record}, MemberCount: c.memberCount}
}

func (s *Service) currentRaidSearchEntries(session *gameSession, req raid.CurrentSearchRequest, name string) ([]raid.CurrentDirectoryRow, uint32, uint32) {
	route, supported := currentRaidRouteForChannel(int(session.channel.Type))
	if !supported {
		return nil, 0, 0
	}
	s.raidMu.Lock()
	rows := make([]currentRaidDirectoryCandidate, 0, len(s.raids))
	for key, state := range s.raids {
		if state == nil || !state.CurrentLayout || state.RouteOrRaidType != route || len(state.Members) == 0 {
			continue
		}
		if (req.Mode == 1 || req.OnlyMyChannel) && byte(state.RaidKey>>16) != byte(session.channel.ID) {
			continue
		}
		if req.Mode == 0 && req.ExcludeProceeding && state.Started {
			continue
		}
		rows = append(rows, currentRaidDirectorySnapshot(key, state))
	}
	s.raidMu.Unlock()
	filterName := req.Mode == 0 && name != ""
	if filterName || req.SortColumn == 3 {
		filtered := rows[:0]
		for _, row := range rows {
			normalized, valid := currentRaidSearchName(row.name)
			if filterName && (!valid || !strings.Contains(normalized, name)) {
				continue
			}
			row.normalizedName = normalized
			filtered = append(filtered, row)
		}
		rows = filtered
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := &rows[i], &rows[j]
		cmp := 0
		switch req.SortColumn {
		case 2:
			cmp = int(byte(a.key>>16)) - int(byte(b.key>>16)) // SortChannel
		case 3:
			cmp = strings.Compare(a.normalizedName, b.normalizedName)
		case 4:
			cmp = int(a.phase) - int(b.phase) // Same phase field as NOTI591.
		case 5:
			cmp = a.memberCount - b.memberCount
		case 6:
			cmp = int(a.flags[0]) - int(b.flags[0]) // SortMode, verified single flag.
			// 0 is the unspecialized order. SortPcRoom=1 has no recovered
			// authoritative special-field owner, so it retains stable key order.
		}
		if cmp == 0 {
			return a.key < b.key
		}
		if req.Reverse {
			return cmp > 0
		}
		return cmp < 0
	})
	total := uint32(len(rows))
	var offset uint32
	if req.Mode == 0 {
		offset = min(req.Offset, total)
		rows = rows[offset : offset+min(total-offset, raid.CurrentRaidSearchPageSize)]
	}
	entries := make([]raid.CurrentDirectoryRow, len(rows))
	for i := range rows {
		entries[i] = rows[i].directoryRow(s)
	}
	return entries, total, offset
}

func (s *Service) handleCurrentRaidSearch(session *gameSession, op uint16, body []byte) error {
	req, err := raid.DecodeCurrentSearchRequest(body)
	name, valid := currentRaidSearchName(req.NameBytes)
	if err != nil || !valid || !s.currentRaidAuthenticated(session) {
		return s.sendRaidCommandFailure(session, op)
	}
	if _, supported := currentRaidRouteForChannel(int(session.channel.Type)); !supported {
		return s.sendRaidCommandFailure(session, op)
	}
	entries, total, offset := s.currentRaidSearchEntries(session, req, name)
	if req.Mode == 1 {
		response, err := raid.BuildCurrentDirectoryBody(entries)
		if err != nil {
			return err
		}
		return s.sendGameUpperRawClassCodec(session, 590, response, 0, true)
	}
	response, err := raid.BuildCurrentSearchPageBody(total, offset, entries)
	if err != nil {
		return err
	}
	s.logGameEvent(session, "game-current-raid-search-sent", "total", total, "offset", offset, "entries", len(entries), "sort_column", req.SortColumn, "only_my_channel", req.OnlyMyChannel, "exclude_proceeding", req.ExcludeProceeding, "msg_id", 753)
	return s.sendGameUpperRawClassCodec(session, 753, response, 0, true)
}
