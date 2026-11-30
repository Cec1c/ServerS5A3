package onlineevent

import (
	"fmt"
	"math"
	"math/bits"
	"strings"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	EpicCampaignContinuousVersion = 2
	EpicCampaignContinuousKey     = "event_epic_road_v2:cumulative"
	SemesterCampaignContinuousKey = "event_new_semester_v2:cumulative"
	EpicContinuityMarkerKey       = "event_epic_road_v2:cumulative:continuity"

	legacyEpicPrefix     = "event_epic_road_v1:"
	legacySemesterPrefix = "event_new_semester_v1:"
)

type legacyEpicSeason struct {
	invitations int64
	claimed     int64
	observed    int64
}

type legacySemesterSeason struct {
	bitmap   int64
	days     int64
	version  int64
	claimed  int64
	observed int64
}

// EpicContinuityReady performs the narrow marker check used after the one-time
// transition. It never scans historical statistics or writes character state.
func EpicContinuityReady(ch repo.CharacterRecord) bool {
	return ch.Stats[EpicContinuityMarkerKey] == EpicCampaignContinuousVersion
}

func isContinuousCampaign(c EpicCampaign) bool {
	return c.Version == EpicCampaignContinuousVersion
}

func semesterServiceDay(now time.Time) time.Time {
	d := now.In(ChinaCalendar).Add(-6 * time.Hour)
	return time.Date(d.Year(), d.Month(), d.Day(), 6, 0, 0, 0, ChinaCalendar)
}

func semesterContinuousDayKey(base string, day time.Time) string {
	return base + ":day:" + day.In(ChinaCalendar).Format("20060102")
}

// EnsureEpicContinuity stages all v1 history into the fixed v2 namespace. The
// marker is written last, and the caller's character state is replaced only
// after every historical record has validated.
func EnsureEpicContinuity(ch *repo.CharacterRecord, c EpicCampaign, now time.Time) error {
	_, err := ensureEpicContinuity(ch, c, now)
	return err
}

func ensureEpicContinuity(ch *repo.CharacterRecord, c EpicCampaign, now time.Time) (bool, error) {
	if ch == nil || now.IsZero() || !isContinuousCampaign(c) || c.Validate() != nil || strings.TrimSpace(ch.CharacterID) == "" || strings.TrimSpace(ch.AccountID) == "" {
		return false, ErrOwnerUnavailable
	}
	switch marker := ch.Stats[EpicContinuityMarkerKey]; marker {
	case EpicCampaignContinuousVersion:
		return false, nil
	case 0:
	default:
		return false, fmt.Errorf("epic continuity marker value %d is unknown", marker)
	}
	if hasNonzeroContinuousPayload(ch.Stats) {
		return false, fmt.Errorf("continuous epic data exists without continuity marker")
	}

	staged := repo.CloneCharacter(*ch)
	if staged.Stats == nil {
		staged.Stats = map[string]int64{}
	}
	currentDay := semesterServiceDay(now)

	legacyEpic := map[time.Time]*legacyEpicSeason{}
	legacySemester := map[time.Time]*legacySemesterSeason{}
	for key, value := range staged.Stats {
		if starts, field, ok, err := parseLegacyCampaignStat(key, legacyEpicPrefix); err != nil {
			return false, err
		} else if ok {
			if err := validateLegacySeasonStart(starts, now); err != nil {
				return false, err
			}
			season := legacyEpic[starts]
			if season == nil {
				season = &legacyEpicSeason{}
				legacyEpic[starts] = season
			}
			switch field {
			case "invitations":
				season.invitations = value
			case "claimed":
				season.claimed = value
			case "observed":
				season.observed = value
			default:
				return false, fmt.Errorf("epic legacy field %q is invalid", field)
			}
		}
		if starts, field, ok, err := parseLegacyCampaignStat(key, legacySemesterPrefix); err != nil {
			return false, err
		} else if ok {
			if err := validateLegacySeasonStart(starts, now); err != nil {
				return false, err
			}
			season := legacySemester[starts]
			if season == nil {
				season = &legacySemesterSeason{}
				legacySemester[starts] = season
			}
			switch field {
			case "day_bitmap":
				season.bitmap = value
			case "qualified_days":
				season.days = value
			case "version":
				season.version = value
			case "claim_bitmap":
				season.claimed = value
			case "claim_observed":
				season.observed = value
			default:
				return false, fmt.Errorf("semester legacy field %q is invalid", field)
			}
		}
	}

	invitations := int64(0)
	claimedEpic := int64(0)
	observedEpic := int64(0)
	for starts, season := range legacyEpic {
		if err := validateLegacyEpicSeason(starts, *season, now); err != nil {
			return false, err
		}
		if invitations > math.MaxUint32-season.invitations {
			return false, fmt.Errorf("epic continuity invitation overflow")
		}
		invitations += season.invitations
		claimedEpic |= season.claimed
		if season.observed > observedEpic {
			observedEpic = season.observed
		}
	}

	days := map[int64]time.Time{}
	claimedSemester := int64(0)
	observedSemester := int64(0)
	for starts, season := range legacySemester {
		seasonDays, err := validateLegacySemesterSeason(starts, *season, currentDay, now)
		if err != nil {
			return false, err
		}
		for _, day := range seasonDays {
			day = semesterServiceDay(day)
			days[day.Unix()] = day
		}
		claimedSemester |= season.claimed
		if season.observed > observedSemester {
			observedSemester = season.observed
		}
	}
	qualifiedDays := int64(len(days))

	semesterBase := SemesterJournalKey(c)
	staged.Stats[c.Key()+":invitations"] = invitations
	staged.Stats[c.Key()+":claimed"] = claimedEpic
	staged.Stats[c.Key()+":observed"] = observedEpic
	staged.Stats[semesterBase+":qualified_days"] = qualifiedDays
	staged.Stats[semesterBase+":version"] = EpicCampaignContinuousVersion
	staged.Stats[semesterBase+":claim_bitmap"] = claimedSemester
	staged.Stats[semesterBase+":claim_observed"] = observedSemester
	lastDay := int64(0)
	for day := range days {
		if day > lastDay {
			lastDay = day
		}
	}
	if lastDay != 0 {
		staged.Stats[semesterBase+":last_day"] = lastDay
	}
	for _, day := range days {
		staged.Stats[semesterContinuousDayKey(semesterBase, day)] = 1
	}
	staged.Stats[EpicContinuityMarkerKey] = EpicCampaignContinuousVersion
	*ch = staged
	return true, nil
}

func parseLegacyCampaignStat(key, prefix string) (time.Time, string, bool, error) {
	if !strings.HasPrefix(key, prefix) {
		return time.Time{}, "", false, nil
	}
	rest := strings.TrimPrefix(key, prefix)
	separator := strings.IndexByte(rest, ':')
	if separator <= 0 || separator == len(rest)-1 {
		return time.Time{}, "", true, fmt.Errorf("malformed legacy campaign key %q", key)
	}
	starts, err := time.Parse("20060102T150405Z", rest[:separator])
	if err != nil {
		return time.Time{}, "", true, fmt.Errorf("malformed legacy campaign start %q", rest[:separator])
	}
	return starts, rest[separator+1:], true, nil
}

func hasNonzeroContinuousPayload(stats map[string]int64) bool {
	for key, value := range stats {
		if value == 0 {
			continue
		}
		if strings.HasPrefix(key, EpicCampaignContinuousKey+":") || strings.HasPrefix(key, SemesterCampaignContinuousKey+":") {
			return true
		}
	}
	return false
}

func validateLegacySeasonStart(starts, now time.Time) error {
	if starts.IsZero() || !starts.Equal(epicCampaignStart(starts)) || starts.After(now) {
		return fmt.Errorf("legacy campaign start is invalid or in the future")
	}
	return nil
}

func validateLegacyEpicSeason(starts time.Time, season legacyEpicSeason, now time.Time) error {
	if err := validateLegacySeasonStart(starts, now); err != nil {
		return err
	}
	if err := validateEpicValues(season.invitations, season.claimed, season.observed, now); err != nil {
		return fmt.Errorf("legacy epic season %s: %w", starts.Format(time.RFC3339), err)
	}
	return nil
}

func validateEpicValues(invitations, claimed, observed int64, now time.Time) error {
	if invitations < 0 || invitations > math.MaxUint32 || claimed < 0 || claimed > 7 || observed < 0 || observed > now.Unix() {
		return fmt.Errorf("epic persisted state invalid or clock rollback")
	}
	thresholds := [3]int64{1800, 9000, 18000}
	for i, threshold := range thresholds {
		if claimed&(1<<i) != 0 && invitations < threshold {
			return fmt.Errorf("epic claim mask exceeds source progress")
		}
	}
	return nil
}

func validateLegacySemesterSeason(starts time.Time, season legacySemesterSeason, currentDay, now time.Time) ([]time.Time, error) {
	if err := validateLegacySeasonStart(starts, now); err != nil {
		return nil, err
	}
	if season.bitmap < 0 || season.bitmap >= 1<<28 || season.days < 0 || season.days > 28 || season.days != int64(bits.OnesCount32(uint32(season.bitmap))) {
		return nil, fmt.Errorf("semester legacy day state invalid")
	}
	if season.version != 0 && season.version != 1 {
		return nil, fmt.Errorf("semester legacy version invalid")
	}
	if season.version == 0 && (season.bitmap != 0 || season.days != 0 || season.claimed != 0 || season.observed != 0) {
		return nil, fmt.Errorf("semester legacy version missing")
	}
	if season.claimed < 0 || season.claimed > 7 || season.observed < 0 || season.observed > now.Unix() {
		return nil, fmt.Errorf("semester legacy claim state invalid")
	}
	for i, threshold := range []int64{8, 16, 24} {
		if season.claimed&(1<<i) != 0 && season.days < threshold {
			return nil, fmt.Errorf("semester legacy claim mask exceeds source progress")
		}
	}
	days := make([]time.Time, 0, season.days)
	for ordinal := 0; ordinal < 28; ordinal++ {
		if season.bitmap&(1<<ordinal) == 0 {
			continue
		}
		day := starts.AddDate(0, 0, ordinal)
		if day.After(currentDay) {
			return nil, fmt.Errorf("semester legacy future day")
		}
		days = append(days, day)
	}
	return days, nil
}

// RecordSemesterQualifiedDay preserves the v1 bitmap path and uses an exact
// service-day marker for v2. Repeating the same day never increments the total.
func RecordSemesterQualifiedDay(ch *repo.CharacterRecord, c EpicCampaign, now time.Time) error {
	return RecordSemesterQualifiedDayReceipt(ch, c, now, now)
}

// RecordSemesterQualifiedDayReceipt separates the trusted completion time from
// observation time so a delayed receipt remains attributable to its real day.
func RecordSemesterQualifiedDayReceipt(ch *repo.CharacterRecord, c EpicCampaign, completedAt, observedAt time.Time) error {
	if ch == nil || completedAt.IsZero() || observedAt.IsZero() || completedAt.After(observedAt) || c.Validate() != nil {
		return ErrOwnerUnavailable
	}
	if !c.Active(completedAt) {
		if c.Version == EpicCampaignContinuousVersion {
			return ErrOwnerUnavailable
		}
		return nil
	}
	if c.Version == EpicCampaignVersion {
		return recordSemesterLegacyDay(ch, c, completedAt)
	}
	if err := EnsureEpicContinuity(ch, c, observedAt); err != nil {
		return err
	}
	return recordSemesterContinuousDay(ch, c, completedAt, observedAt)
}

func recordSemesterLegacyDay(ch *repo.CharacterRecord, c EpicCampaign, now time.Time) error {
	key := SemesterJournalKey(c)
	bitmap := ch.Stats[key+":day_bitmap"]
	qualified := ch.Stats[key+":qualified_days"]
	version := ch.Stats[key+":version"]
	if bitmap < 0 || bitmap >= 1<<28 || qualified < 0 || qualified > 28 || qualified != int64(bits.OnesCount32(uint32(bitmap))) || (version != 0 && version != 1) {
		return fmt.Errorf("semester legacy durable state invalid")
	}
	day := now.In(ChinaCalendar).Add(-6 * time.Hour)
	start := c.Starts.In(ChinaCalendar).Add(-6 * time.Hour)
	ordinal := int(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, ChinaCalendar).Sub(time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, ChinaCalendar)) / (24 * time.Hour))
	if ordinal < 0 || ordinal >= 28 || uint32(bitmap)>>uint(ordinal+1) != 0 {
		return fmt.Errorf("semester legacy future journal bit")
	}
	staged := repo.CloneCharacter(*ch)
	if staged.Stats == nil {
		staged.Stats = map[string]int64{}
	}
	mask := bitmap | (int64(1) << uint(ordinal))
	staged.Stats[key+":day_bitmap"] = mask
	staged.Stats[key+":qualified_days"] = int64(bits.OnesCount32(uint32(mask)))
	staged.Stats[key+":version"] = 1
	*ch = staged
	return nil
}

func recordSemesterContinuousDay(ch *repo.CharacterRecord, c EpicCampaign, completedAt, observedAt time.Time) error {
	if !EpicContinuityReady(*ch) {
		return fmt.Errorf("semester continuity marker missing")
	}
	if _, err := SemesterCharacterSnapshot(*ch, c, observedAt); err != nil {
		return err
	}
	base := SemesterJournalKey(c)
	day := semesterServiceDay(completedAt)
	observedDay := semesterServiceDay(observedAt)
	if day.After(observedDay) {
		return fmt.Errorf("semester receipt completion is after observation")
	}
	lastDay := ch.Stats[base+":last_day"]
	qualified := ch.Stats[base+":qualified_days"]
	if qualified < 0 || lastDay < 0 || lastDay > observedDay.Unix() {
		return fmt.Errorf("semester continuous state invalid or clock rollback")
	}
	marker := semesterContinuousDayKey(base, day)
	if value := ch.Stats[marker]; value < 0 || value > 1 {
		return fmt.Errorf("semester continuous day marker invalid")
	}
	staged := repo.CloneCharacter(*ch)
	if staged.Stats == nil {
		staged.Stats = map[string]int64{}
	}
	if staged.Stats[marker] == 0 {
		if qualified == math.MaxInt64 {
			return fmt.Errorf("semester continuous day overflow")
		}
		qualified++
		staged.Stats[marker] = 1
	}
	staged.Stats[base+":qualified_days"] = qualified
	if day.Unix() > lastDay {
		staged.Stats[base+":last_day"] = day.Unix()
	}
	staged.Stats[base+":version"] = EpicCampaignContinuousVersion
	*ch = staged
	return nil
}
