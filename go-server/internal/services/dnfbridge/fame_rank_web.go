package dnfbridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	dnffame "longheng.io/server/internal/modules/dnf/fame"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	fameRankSyncTTL       = 30 * time.Second
	fameRankForceMinGap   = 5 * time.Second
	fameRankMaxRosterScan = 5000
	fameRankScanTimeout   = 12 * time.Second
)

func decodeFameRankWebRequest(body []byte) bool {
	return len(body) == 4 && string(body) == "FMRK"
}

func (s *Service) fameLeaderboardStore() *dnffame.Leaderboard {
	if s == nil {
		return nil
	}
	s.fameRankMu.Lock()
	defer s.fameRankMu.Unlock()
	if s.fameLeaderboard == nil {
		s.fameLeaderboard = dnffame.NewLeaderboard()
	}
	return s.fameLeaderboard
}

var fallbackBaseJobNames = map[int]string{
	0:  "鬼剑士(男)",
	1:  "格斗家(女)",
	2:  "神枪手(男)",
	3:  "魔法师(女)",
	4:  "圣职者(男)",
	5:  "神枪手(女)",
	6:  "暗夜使者",
	7:  "格斗家(男)",
	8:  "魔法师(男)",
	9:  "黑暗武士",
	10: "缔造者",
	11: "鬼剑士(女)",
	12: "守护者",
	13: "魔枪士",
	14: "圣职者(女)",
}

func (s *Service) fameProfessionDisplayName(ctx context.Context, jobStr string, growType int) string {
	jobVal, err := strconv.Atoi(strings.TrimSpace(jobStr))
	if err != nil || jobVal < 0 || jobVal > math.MaxUint8 {
		return "冒险家"
	}
	if s != nil {
		if profiles, _, profErr := s.currentProfessionResources(ctx); profErr == nil && profiles != nil {
			if name, ok := profiles.DisplayName(byte(jobVal), byte(growType)); ok && strings.TrimSpace(name) != "" {
				return strings.TrimSpace(name)
			}
		}
	}
	if name, ok := fallbackBaseJobNames[jobVal]; ok {
		return name
	}
	return "冒险家"
}

func (s *Service) recordFameLeaderboardEntry(
	ctx context.Context,
	characterID string,
	breakdown dnffame.Breakdown,
	now time.Time,
) {
	if s == nil {
		return
	}
	characterID = strings.TrimSpace(characterID)
	if characterID == "" {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil {
		return
	}
	ch, found, err := repos.Character.Load(ctx, characterID)
	if err != nil || !found || ch.Stats["delete_flag"] != 0 {
		return
	}
	if s.currentFameRules().IsAccountExcluded(ch.AccountID) {
		return
	}
	jobVal, _ := strconv.Atoi(strings.TrimSpace(ch.Job))
	growType := int(characterGrowTypeByte(ch))
	prof := s.fameProfessionDisplayName(ctx, ch.Job, growType)
	lb := s.fameLeaderboardStore()
	lb.Upsert(dnffame.LeaderboardEntry{
		CharacterID: characterID,
		Name:        strings.TrimSpace(ch.Name),
		Job:         jobVal,
		Profession:  prof,
		Level:       ch.Level,
		Total:       breakdown.Total,
		Core:        breakdown.Core,
		Other:       breakdown.Other,
		RankIndex:   breakdown.RankIndex,
		RankName:    breakdown.RankName,
		Categories:  breakdown.Categories(),
		UpdatedAt:   now.Unix(),
	})
}

func (s *Service) refreshSingleCharacterFame(ctx context.Context, characterID string, now time.Time) {
	if s == nil {
		return
	}
	characterID = strings.TrimSpace(characterID)
	if characterID == "" {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil || repos.Equipment == nil {
		return
	}
	ch, found, err := repos.Character.Load(ctx, characterID)
	if err != nil || !found || ch.Stats["delete_flag"] != 0 {
		return
	}
	rules := s.currentFameRules()
	if rules.IsAccountExcluded(ch.AccountID) {
		return
	}
	eq, _, eqErr := repos.Equipment.Load(ctx, characterID)
	if eqErr != nil {
		return
	}
	input := s.buildCharacterFameInput(ctx, characterID, eq, now)
	bd := dnffame.Calculate(input, rules)
	jobVal, _ := strconv.Atoi(strings.TrimSpace(ch.Job))
	growType := int(characterGrowTypeByte(ch))
	prof := s.fameProfessionDisplayName(ctx, ch.Job, growType)
	lb := s.fameLeaderboardStore()
	lb.Upsert(dnffame.LeaderboardEntry{
		CharacterID: characterID,
		Name:        strings.TrimSpace(ch.Name),
		Job:         jobVal,
		Profession:  prof,
		Level:       ch.Level,
		Total:       bd.Total,
		Core:        bd.Core,
		Other:       bd.Other,
		RankIndex:   bd.RankIndex,
		RankName:    bd.RankName,
		Categories:  bd.Categories(),
		UpdatedAt:   now.Unix(),
	})
}

func (s *Service) ensureFameLeaderboardSynced(ctx context.Context, force bool) {
	if s == nil {
		return
	}
	lb := s.fameLeaderboardStore()
	now := s.gameplayNow()
	last := lb.LastSyncedAt()
	if !last.IsZero() {
		age := now.Sub(last)
		if !force && age < fameRankSyncTTL {
			return
		}
		if force && age < fameRankForceMinGap {
			return
		}
	}

	s.fameRankSyncMu.Lock()
	defer s.fameRankSyncMu.Unlock()

	now = s.gameplayNow()
	last = lb.LastSyncedAt()
	if !last.IsZero() {
		age := now.Sub(last)
		if !force && age < fameRankSyncTTL {
			return
		}
		if force && age < fameRankForceMinGap {
			return
		}
	}

	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil || repos.Equipment == nil {
		return
	}
	reader, ok := repos.Character.(dnfrepo.FameCharacterRosterReader)
	if !ok {
		return
	}

	scanCtx, cancel := context.WithTimeout(ctx, fameRankScanTimeout)
	defer cancel()

	roster, err := reader.ListActiveFameCharacters(scanCtx, fameRankMaxRosterScan)
	if err != nil {
		s.logWarn("fame leaderboard roster scan failed", "error", err)
		return
	}

	rules := s.currentFameRules()
	entries := make([]dnffame.LeaderboardEntry, 0, len(roster))
	for _, ch := range roster {
		if scanCtx.Err() != nil {
			break
		}
		if rules.IsAccountExcluded(ch.AccountID) {
			continue
		}
		eq, _, eqErr := repos.Equipment.Load(scanCtx, ch.CharacterID)
		if eqErr != nil {
			continue
		}
		input := s.buildCharacterFameInput(scanCtx, ch.CharacterID, eq, now)
		bd := dnffame.Calculate(input, rules)
		jobVal, _ := strconv.Atoi(strings.TrimSpace(ch.Job))
		prof := s.fameProfessionDisplayName(scanCtx, ch.Job, ch.GrowType)
		entries = append(entries, dnffame.LeaderboardEntry{
			CharacterID: ch.CharacterID,
			Name:        strings.TrimSpace(ch.Name),
			Job:         jobVal,
			Profession:  prof,
			Level:       ch.Level,
			Total:       bd.Total,
			Core:        bd.Core,
			Other:       bd.Other,
			RankIndex:   bd.RankIndex,
			RankName:    bd.RankName,
			Categories:  bd.Categories(),
			UpdatedAt:   now.Unix(),
		})
	}
	lb.ReplaceAll(entries, now)
}

func (s *Service) handleFameRankWebRequest(session *gameSession) error {
	if s == nil || session == nil {
		return nil
	}
	baseURL := s.fameWebBaseURL()
	if baseURL == "" {
		return nil
	}
	now := s.gameplayNow()
	if !session.fameWebLastRequest.IsZero() && now.Sub(session.fameWebLastRequest) < fameWebCooldown {
		return nil
	}
	session.fameWebLastRequest = now

	identity, bound, ok := s.playerStatsGameIdentity(session)
	if !ok {
		return nil
	}
	charName := ""
	if repos, avail := s.repositoryGroup(); avail && repos.Character != nil {
		ctx, cancel := context.WithTimeout(session.ctx, 2*time.Second)
		if ch, found, err := repos.Character.Load(ctx, identity.CharacterID); err == nil && found {
			charName = strings.TrimSpace(ch.Name)
		}
		cancel()
	}
	if session.loginRevoked.Load() || !s.boundGameSessionCharacterCurrent(bound) {
		return nil
	}

	pageURL := baseURL + "/fame-rank"
	if s.fameWebSigner != nil {
		if token, err := s.fameWebSigner.Sign(identity.AccountID, identity.CharacterID, charName, now); err == nil && token != "" {
			pageURL = pageURL + "?t=" + token
		} else if err != nil {
			s.logGameEvent(session, "fame-rank-web-sign-failed", "error", err)
		}
	}
	reply, err := encodeFameWebReply(pageURL)
	if err != nil {
		s.logGameEvent(session, "fame-rank-web-url-too-long", "len", len(pageURL), "error", err)
		return nil
	}
	return s.sendGameUpperFixed16Transport(session, fameWebOpcode, reply, 1, 0, false, "fame_rank_web_url_fixed16_plain")
}

type fameRankAPIResponse struct {
	OK      bool                     `json:"ok"`
	Message string                   `json:"message,omitempty"`
	Data    *dnffame.LeaderboardPage `json:"data,omitempty"`
}

func writeFameRankJSON(w http.ResponseWriter, status int, resp fameRankAPIResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *accountAPIServer) registerFameRankRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/fame-rank", a.handleFameRankPage)
	mux.HandleFunc("/fame-rank/badge/", a.handleFameRankBadge)
	mux.HandleFunc("/api/fame/leaderboard", a.handleFameRankAPI)
}

func (a *accountAPIServer) handleFameRankPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(dnffame.LeaderboardHTML)
	}
}

func (a *accountAPIServer) handleFameRankBadge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/fame-rank/badge/")
	if !strings.HasSuffix(name, ".png") {
		http.NotFound(w, r)
		return
	}
	idxStr := strings.TrimSuffix(name, ".png")
	idx, err := strconv.Atoi(idxStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var png []byte
	var ok bool
	if jobStr := strings.TrimSpace(r.URL.Query().Get("job")); jobStr != "" {
		if jobVal, jerr := strconv.Atoi(jobStr); jerr == nil {
			png, ok = dnffame.BadgePNGForJob(idx, jobVal)
		}
	}
	if !ok {
		png, ok = dnffame.BadgePNG(idx)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(png)
	}
}

func (a *accountAPIServer) handleFameRankAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFameRankJSON(w, http.StatusMethodNotAllowed, fameRankAPIResponse{OK: false, Message: "只支持 GET"})
		return
	}
	if a == nil || a.service == nil {
		writeFameRankJSON(w, http.StatusServiceUnavailable, fameRankAPIResponse{OK: false, Message: "名望榜服务暂未就绪"})
		return
	}

	q := r.URL.Query()
	now := a.service.gameplayNow()
	selfCharID := ""
	if token := strings.TrimSpace(q.Get("t")); token != "" && a.service.fameWebSigner != nil {
		if payload, err := a.service.fameWebSigner.Verify(token, now); err == nil {
			selfCharID = strings.TrimSpace(payload.CharacterID)
		}
	}

	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("size"))
	if size <= 0 {
		size = 10
	}
	tier := -1
	if tierStr := strings.TrimSpace(q.Get("tier")); tierStr != "" && tierStr != "-1" && tierStr != "all" {
		if v, err := strconv.Atoi(tierStr); err == nil && v >= 0 && v < 7 {
			tier = v
		}
	}
	force := q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true")

	ctx, cancel := context.WithTimeout(r.Context(), fameRankScanTimeout)
	defer cancel()

	a.service.ensureFameLeaderboardSynced(ctx, force)
	if selfCharID != "" {
		a.service.refreshSingleCharacterFame(ctx, selfCharID, now)
	}

	lb := a.service.fameLeaderboardStore()
	result := lb.Query(dnffame.LeaderboardQuery{
		SelfCharacterID: selfCharID,
		Search:          q.Get("q"),
		Profession:      q.Get("prof"),
		RankIndex:       tier,
		Page:            page,
		PageSize:        size,
	}, a.service.currentFameRules())

	writeFameRankJSON(w, http.StatusOK, fameRankAPIResponse{
		OK:   true,
		Data: &result,
	})
}

const fameWebOpcode uint16 = 0x7f05
const fameWebCooldown = 300 * time.Millisecond
const fameWebMaxURLLen = 480

func fameRankWebGameplayModule() gameplayModuleDefinition {
	handler := func(s *Service, session *gameSession, request gameplayRequest) error {
		if request.Classification != 1 || !decodeFameRankWebRequest(request.Body) {
			return nil
		}
		return s.handleFameRankWebRequest(session)
	}
	return gameplayModuleDefinition{Name: "fame-rank-web", LegacyHandlers: map[uint16]gameplayHandler{fameWebOpcode: handler}, UpperHandlers: map[uint16]gameplayHandler{fameWebOpcode: handler}}
}

func encodeFameWebReply(pageURL string) ([]byte, error) {
	if len(pageURL) == 0 || len(pageURL) > fameWebMaxURLLen {
		return nil, fmt.Errorf("fame web URL length %d out of range", len(pageURL))
	}
	body := make([]byte, 6+len(pageURL))
	copy(body, "INVR")
	binary.LittleEndian.PutUint16(body[4:6], uint16(len(pageURL)))
	copy(body[6:], pageURL)
	return body, nil
}

func (s *Service) fameWebBaseURL() string {
	if s == nil {
		return ""
	}
	if configured := strings.TrimRight(strings.TrimSpace(s.options.fameWebBaseURL), "/"); configured != "" {
		return configured
	}
	listen := strings.TrimSpace(s.options.webviewPublicListen)
	if listen == "" {
		listen = strings.TrimSpace(s.options.accountAPIListen)
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return ""
	}
	host := strings.TrimSpace(s.options.serverIP)
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
