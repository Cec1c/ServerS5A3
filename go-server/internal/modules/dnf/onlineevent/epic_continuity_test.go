package onlineevent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func continuityTestCampaign(now time.Time) EpicCampaign {
	starts := epicCampaignStart(now)
	return EpicCampaign{Version: EpicCampaignContinuousVersion, Starts: starts, Ends: starts.AddDate(0, 0, 28), CreatedAt: now.UTC()}
}

func continuityServiceDay(now time.Time) time.Time {
	d := now.In(ChinaCalendar).Add(-6 * time.Hour)
	return time.Date(d.Year(), d.Month(), d.Day(), 6, 0, 0, 0, ChinaCalendar)
}

func continuityDayMarker(key string, day time.Time) string {
	return key + ":day:" + day.In(ChinaCalendar).Format("20060102")
}

func seedLegacyEpic(stats map[string]int64, starts time.Time, invitations, claimed, observed int64) {
	key := "event_epic_road_v1:" + starts.UTC().Format("20060102T150405Z")
	stats[key+":invitations"] = invitations
	stats[key+":claimed"] = claimed
	stats[key+":observed"] = observed
}

func seedLegacySemester(stats map[string]int64, starts time.Time, bitmap, days, claimed, observed int64) {
	key := "event_new_semester_v1:" + starts.UTC().Format("20060102T150405Z")
	stats[key+":day_bitmap"] = bitmap
	stats[key+":qualified_days"] = days
	stats[key+":version"] = 1
	stats[key+":claim_bitmap"] = claimed
	stats[key+":claim_observed"] = observed
}

func TestEpicCampaignV2ContinuousFixedKeysAndNoEndBoundary(t *testing.T) {
	g := weeklyTestRepos(t)
	startsAt := time.Date(2026, 10, 10, 10, 0, 0, 0, ChinaCalendar)
	first, err := ActivateEpicCampaign(nil, g, "a", "1", startsAt, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != EpicCampaignContinuousVersion || first.Key() != EpicCampaignContinuousKey {
		t.Fatalf("initial activation is not continuous v2: %+v", first)
	}
	if SemesterJournalKey(first) != SemesterCampaignContinuousKey {
		t.Fatalf("semester key %q", SemesterJournalKey(first))
	}
	if !first.Active(first.Ends.AddDate(10, 0, 0)) {
		t.Fatal("continuous campaign stopped at its historical Ends field")
	}
	later, err := ActivateEpicCampaign(nil, g, "a", "1", first.Ends.AddDate(3, 0, 0), func() bool { return true })
	if err != nil || later.Key() != first.Key() || !later.Starts.Equal(first.Starts) || !later.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("activation changed continuous identity: first=%+v later=%+v err=%v", first, later, err)
	}
	if !containsString(EpicCharacterStatKeys(first), EpicContinuityMarkerKey) {
		t.Fatal("epic narrow reads omit continuity marker")
	}
	if !containsString(SemesterCharacterStatKeys(first), EpicContinuityMarkerKey) {
		t.Fatal("semester narrow reads omit continuity marker")
	}
}

func TestEnsureEpicContinuityProjectsAllV1SeasonsOnce(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, ChinaCalendar)
	startA := time.Date(2026, 10, 1, 6, 0, 0, 0, ChinaCalendar)
	startB := time.Date(2026, 10, 11, 6, 0, 0, 0, ChinaCalendar)
	c := continuityTestCampaign(now)
	ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90, Stats: map[string]int64{}}
	seedLegacyEpic(ch.Stats, startA, 3810, 1, now.Add(-3*time.Hour).Unix())
	seedLegacyEpic(ch.Stats, startB, 90, 0, now.Add(-2*time.Hour).Unix())
	seedLegacySemester(ch.Stats, startA, (1<<24)-1, 24, 1, now.Add(-3*time.Hour).Unix())
	seedLegacySemester(ch.Stats, startB, (1<<16)-1, 16, 2, now.Add(-2*time.Hour).Unix())
	legacySnapshot := cloneStats(ch.Stats)
	if EpicContinuityReady(ch) {
		t.Fatal("legacy state already reported ready")
	}
	if err := EnsureEpicContinuity(&ch, c, now); err != nil {
		t.Fatal(err)
	}
	if ch.Stats[c.Key()+":invitations"] != 3900 || ch.Stats[c.Key()+":claimed"] != 1 {
		t.Fatalf("epic migration invitations=%d claimed=%d", ch.Stats[c.Key()+":invitations"], ch.Stats[c.Key()+":claimed"])
	}
	if ch.Stats[c.Key()+":observed"] != now.Add(-2*time.Hour).Unix() {
		t.Fatalf("epic observed=%d", ch.Stats[c.Key()+":observed"])
	}
	semesterKey := SemesterJournalKey(c)
	if ch.Stats[semesterKey+":qualified_days"] != 26 || ch.Stats[semesterKey+":claim_bitmap"] != 3 {
		t.Fatalf("semester days=%d claimed=%d", ch.Stats[semesterKey+":qualified_days"], ch.Stats[semesterKey+":claim_bitmap"])
	}
	if ch.Stats[semesterKey+":last_day"] != continuityServiceDay(startB.AddDate(0, 0, 15)).Unix() {
		t.Fatalf("semester last_day=%d", ch.Stats[semesterKey+":last_day"])
	}
	for day := 0; day < 26; day++ {
		marker := continuityDayMarker(semesterKey, startA.AddDate(0, 0, day))
		if ch.Stats[marker] != 1 {
			t.Fatalf("missing projected day marker %s", marker)
		}
	}
	if !EpicContinuityReady(ch) {
		t.Fatal("continuity marker missing")
	}
	for key, value := range legacySnapshot {
		if ch.Stats[key] != value {
			t.Fatalf("legacy record changed %s=%d want=%d", key, ch.Stats[key], value)
		}
	}
	merged := cloneStats(ch.Stats)
	if err := EnsureEpicContinuity(&ch, c, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ch.Stats, merged) {
		t.Fatalf("repeat migration changed state:\nfirst=%v\nsecond=%v", merged, ch.Stats)
	}
}

func TestEnsureEpicContinuityRejectsInvalidLegacyWithoutMutation(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, ChinaCalendar)
	c := continuityTestCampaign(now)
	for _, tc := range []struct {
		name string
		seed func(map[string]int64)
	}{
		{"future", func(stats map[string]int64) {
			seedLegacyEpic(stats, epicCampaignStart(now.AddDate(0, 0, 1)), 1, 0, now.Unix())
		}},
		{"overflow", func(stats map[string]int64) {
			seedLegacyEpic(stats, epicCampaignStart(now.AddDate(0, 0, -40)), 1<<32-1, 0, now.Add(-time.Hour).Unix())
			seedLegacyEpic(stats, epicCampaignStart(now.AddDate(0, 0, -12)), 1, 0, now.Add(-time.Hour).Unix())
		}},
		{"qualified-mismatch", func(stats map[string]int64) {
			seedLegacySemester(stats, epicCampaignStart(now.AddDate(0, 0, -40)), 1, 2, 0, now.Add(-time.Hour).Unix())
		}},
		{"season-claim-mismatch", func(stats map[string]int64) {
			seedLegacyEpic(stats, epicCampaignStart(now.AddDate(0, 0, -40)), 1000, 1, now.Add(-time.Hour).Unix())
		}},
		{"unknown-marker", func(stats map[string]int64) {
			stats[EpicContinuityMarkerKey] = 3
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Stats: map[string]int64{}}
			tc.seed(ch.Stats)
			before := cloneStats(ch.Stats)
			if err := EnsureEpicContinuity(&ch, c, now); err == nil {
				t.Fatal("invalid legacy state accepted")
			}
			if !reflect.DeepEqual(ch.Stats, before) {
				t.Fatalf("failed migration mutated state: before=%v after=%v", before, ch.Stats)
			}
			if EpicContinuityReady(ch) {
				t.Fatal("failed migration wrote marker")
			}
		})
	}
}

func TestEnsureEpicContinuityRejectsCanonicalV2WithoutMarker(t *testing.T) {
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, ChinaCalendar)
	c := continuityTestCampaign(now)
	key := SemesterJournalKey(c)
	day := continuityServiceDay(now)
	for _, tc := range []struct {
		name   string
		fields map[string]int64
	}{
		{"epic", map[string]int64{c.Key() + ":invitations": 90}},
		{"semester", map[string]int64{
			key + ":qualified_days":            1,
			key + ":last_day":                  day.Unix(),
			key + ":version":                   EpicCampaignContinuousVersion,
			semesterContinuousDayKey(key, day): 1,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90, Stats: cloneStats(tc.fields)}
			before := cloneStats(ch.Stats)
			if err := EnsureEpicContinuity(&ch, c, now); err == nil {
				t.Fatal("canonical data without marker accepted")
			}
			if !reflect.DeepEqual(ch.Stats, before) || EpicContinuityReady(ch) {
				t.Fatalf("rejected canonical state changed: %v", ch.Stats)
			}
		})
	}
}

func TestRecordSemesterQualifiedDayExactServiceDaysAndClockRollback(t *testing.T) {
	dayOne := time.Date(2026, 12, 1, 7, 0, 0, 0, ChinaCalendar)
	dayTwo := dayOne.AddDate(0, 0, 1)
	c := continuityTestCampaign(dayOne)
	key := SemesterJournalKey(c)
	ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90, Stats: map[string]int64{
		EpicContinuityMarkerKey: EpicCampaignContinuousVersion,
		key + ":version":        EpicCampaignContinuousVersion,
	}}
	for i := 0; i < 2; i++ {
		if err := RecordSemesterQualifiedDay(&ch, c, dayOne); err != nil {
			t.Fatal(err)
		}
	}
	if ch.Stats[key+":qualified_days"] != 1 || ch.Stats[key+":last_day"] != continuityServiceDay(dayOne).Unix() {
		t.Fatalf("day-one state: %v", ch.Stats)
	}
	if ch.Stats[continuityDayMarker(key, dayOne)] != 1 {
		t.Fatal("exact day marker missing")
	}
	if err := RecordSemesterQualifiedDay(&ch, c, dayOne.AddDate(0, 0, -1)); err == nil {
		t.Fatal("clock rollback accepted")
	}
	for i := 0; i < 2; i++ {
		if err := RecordSemesterQualifiedDay(&ch, c, dayTwo); err != nil {
			t.Fatal(err)
		}
	}
	if ch.Stats[key+":qualified_days"] != 2 || ch.Stats[key+":last_day"] != continuityServiceDay(dayTwo).Unix() {
		t.Fatalf("day-two state: %v", ch.Stats)
	}
	state, err := SemesterCharacterSnapshot(ch, c, dayTwo)
	if err != nil || ch.Stats[key+":qualified_days"] != 2 || state.Qualified != 2 || state.Today != 1 {
		t.Fatalf("snapshot=%+v err=%v", state, err)
	}
}

func TestRecordSemesterQualifiedDayKeepsExpiredV1Noop(t *testing.T) {
	created := time.Date(2026, 10, 10, 10, 0, 0, 0, ChinaCalendar)
	starts := epicCampaignStart(created)
	c := EpicCampaign{Version: EpicCampaignVersion, Starts: starts, Ends: starts.AddDate(0, 0, 28), CreatedAt: created.UTC()}
	ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90}
	if err := RecordSemesterQualifiedDay(&ch, c, c.Ends); err != nil {
		t.Fatal(err)
	}
	if len(ch.Stats) != 0 {
		t.Fatalf("expired v1 record changed: %v", ch.Stats)
	}
}

func TestRecordSemesterQualifiedDayReceiptOutOfOrderReplay(t *testing.T) {
	dayOne := time.Date(2026, 12, 1, 7, 0, 0, 0, ChinaCalendar)
	dayTwo := dayOne.AddDate(0, 0, 1)
	observedAt := dayTwo.Add(8 * time.Hour)
	c := continuityTestCampaign(dayOne)
	key := SemesterJournalKey(c)
	ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90, Stats: map[string]int64{
		EpicContinuityMarkerKey: EpicCampaignContinuousVersion,
		key + ":version":        EpicCampaignContinuousVersion,
	}}
	for _, completedAt := range []time.Time{dayTwo.Add(time.Hour), dayOne.Add(time.Hour)} {
		if err := RecordSemesterQualifiedDayReceipt(&ch, c, completedAt, observedAt); err != nil {
			t.Fatal(err)
		}
	}
	if ch.Stats[key+":qualified_days"] != 2 || ch.Stats[key+":last_day"] != continuityServiceDay(dayTwo).Unix() {
		t.Fatalf("out-of-order state: %v", ch.Stats)
	}
	for _, day := range []time.Time{dayOne, dayTwo} {
		if ch.Stats[continuityDayMarker(key, day)] != 1 {
			t.Fatalf("missing receipt day marker %s", day)
		}
	}
	before := cloneStats(ch.Stats)
	for _, completedAt := range []time.Time{dayOne.Add(time.Hour), dayTwo.Add(time.Hour)} {
		if err := RecordSemesterQualifiedDayReceipt(&ch, c, completedAt, observedAt); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(ch.Stats, before) {
		t.Fatalf("receipt replay changed state: before=%v after=%v", before, ch.Stats)
	}
	state, err := SemesterCharacterSnapshot(ch, c, observedAt)
	if err != nil || state.Qualified != 2 || state.Today != 1 {
		t.Fatalf("snapshot=%+v err=%v", state, err)
	}
	if err := RecordSemesterQualifiedDay(&ch, c, dayOne.Add(time.Hour)); err == nil {
		t.Fatal("v2 Record with stale now accepted")
	}
	if !reflect.DeepEqual(ch.Stats, before) {
		t.Fatal("stale Record mutated receipt state")
	}
	if err := RecordSemesterQualifiedDayReceipt(&ch, c, observedAt.Add(time.Second), observedAt); err == nil {
		t.Fatal("future completion accepted")
	}
}

func TestRecordSemesterQualifiedDayReceiptBeforeSixUsesCompletionDay(t *testing.T) {
	dayOne := time.Date(2026, 12, 1, 7, 0, 0, 0, ChinaCalendar)
	dayTwo := dayOne.AddDate(0, 0, 1)
	completedAt := dayTwo.Add(-time.Hour - time.Minute) // 05:59, prior service day.
	observedAt := dayTwo.Add(time.Minute)               // 06:01, next service day.
	c := continuityTestCampaign(dayOne)
	key := SemesterJournalKey(c)
	ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90, Stats: map[string]int64{
		EpicContinuityMarkerKey: EpicCampaignContinuousVersion,
		key + ":version":        EpicCampaignContinuousVersion,
	}}
	if err := RecordSemesterQualifiedDayReceipt(&ch, c, completedAt, observedAt); err != nil {
		t.Fatal(err)
	}
	if ch.Stats[key+":qualified_days"] != 1 || ch.Stats[key+":last_day"] != continuityServiceDay(dayOne).Unix() {
		t.Fatalf("delayed receipt state: %v", ch.Stats)
	}
	if ch.Stats[continuityDayMarker(key, dayOne)] != 1 {
		t.Fatal("completion day marker missing")
	}
	state, err := SemesterCharacterSnapshot(ch, c, observedAt)
	if err != nil || state.Today != 0 {
		t.Fatalf("cross-boundary snapshot=%+v err=%v", state, err)
	}
}

func TestSemesterContinuousSnapshotKeepsRealTotalAndCapsWireAt28(t *testing.T) {
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, ChinaCalendar)
	c := continuityTestCampaign(now)
	key := SemesterJournalKey(c)
	ch := repo.CharacterRecord{CharacterID: "1", AccountID: "a", Level: 90, Stats: map[string]int64{
		EpicContinuityMarkerKey: EpicCampaignContinuousVersion,
		key + ":qualified_days": 31,
		key + ":last_day":       continuityServiceDay(now).Unix(),
		key + ":version":        EpicCampaignContinuousVersion,
		key + ":claim_bitmap":   7,
		key + ":claim_observed": now.Add(-time.Minute).Unix(),
	}}
	state, err := SemesterCharacterSnapshot(ch, c, now)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Stats[key+":qualified_days"] != 31 || state.Qualified != 28 || state.Eligible != 7 || state.Claimed != 7 || state.Today != 1 {
		t.Fatalf("continuous snapshot=%+v", state)
	}
	body, err := BuildSemesterNotification(state)
	if err != nil || len(body) != 11 || body[0] != 28 {
		t.Fatalf("wire body=%x err=%v", body, err)
	}
}

func TestAccumulateAndClaimEnsureContinuityWithoutActivation(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, ChinaCalendar)
	legacyStart := epicCampaignStart(now.AddDate(0, 0, -40))
	c := continuityTestCampaign(now)
	g := weeklyTestRepos(t)
	ch, found, err := g.Character.Load(nil, "1")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	ch.Level = 90
	if ch.Stats == nil {
		ch.Stats = map[string]int64{}
	}
	seedLegacyEpic(ch.Stats, legacyStart, 1800, 0, now.Add(-time.Hour).Unix())
	if err := g.Character.Save(nil, ch); err != nil {
		t.Fatal(err)
	}
	if err := AccumulateEpicInvitations(&ch, c, now, 10); err != nil {
		t.Fatal(err)
	}
	if !EpicContinuityReady(ch) || ch.Stats[c.Key()+":invitations"] != 1810 {
		t.Fatalf("accumulate did not ensure continuity: %v", ch.Stats)
	}
	if err := g.Character.Save(nil, ch); err != nil {
		t.Fatal(err)
	}
	cat := &EpicCatalog{Thresholds: [3]uint32{1800, 9000, 18000}, Rewards: [3]AttendancePVFItemReward{{ItemID: 42, Count: 1}, {ItemID: 43, Count: 1}, {ItemID: 44, Count: 1}}}
	cmd := EpicClaimCommand{AccountID: "a", CharacterID: "1", Campaign: c, Now: now, Index: 0, Validate: func() bool { return true }}
	cmd.Deliver = func(m repo.MailboxRepository, r AttendancePVFItemReward, source string) (string, error) {
		if !strings.Contains(source, c.Key()) {
			t.Fatalf("claim source=%q", source)
		}
		return repo.AppendSystemMail(nil, m, repo.SystemMailDelivery{RecipientCharacterID: "1", Source: source, CreatedAt: now, Attachments: []repo.MailAttachment{{ItemID: r.ItemID, Count: r.Count}}})
	}
	if _, err := ClaimEpicReward(nil, g, cat, cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimEpicReward(nil, g, cat, cmd); err != nil {
		t.Fatal(err)
	}
	mailbox, found, err := g.Mailbox.Load(nil, "1")
	if err != nil || !found || len(mailbox.Mails) != 1 {
		t.Fatalf("claim replay mails=%d found=%v err=%v", len(mailbox.Mails), found, err)
	}
	ch, _, _ = g.Character.Load(nil, "1")
	if ch.Stats[c.Key()+":claimed"] != 1 {
		t.Fatalf("claim did not persist on continuous key: %v", ch.Stats)
	}
}

type epicFaultCeraShop struct {
	repo.CeraShopAssetUnitOfWork
	fault error
}

func (f epicFaultCeraShop) WithinCeraShopAssets(ctx context.Context, accountID, characterID, settingsScope string, apply func(repo.AccountRepository, repo.CharacterRepository, repo.InventoryRepository, repo.EquipmentRepository, repo.SettingsRepository) error) error {
	return f.CeraShopAssetUnitOfWork.WithinCeraShopAssets(ctx, accountID, characterID, settingsScope, func(accounts repo.AccountRepository, characters repo.CharacterRepository, inventory repo.InventoryRepository, equipment repo.EquipmentRepository, settings repo.SettingsRepository) error {
		if err := apply(accounts, characters, inventory, equipment, settings); err != nil {
			return err
		}
		return f.fault
	})
}

func TestActivateEpicCampaignMigrationRollsBackCampaignAndCharacter(t *testing.T) {
	g := weeklyTestRepos(t)
	c := legacyEpicTestCampaign(t, g)
	now := c.CreatedAt.Add(time.Hour)
	previousStart := c.Starts.AddDate(0, 0, -28)
	ch, found, err := g.Character.Load(nil, "1")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	ch.Level = 90
	if ch.Stats == nil {
		ch.Stats = map[string]int64{}
	}
	seedLegacyEpic(ch.Stats, previousStart, 3810, 1, now.Add(-2*time.Hour).Unix())
	seedLegacyEpic(ch.Stats, c.Starts, 90, 0, now.Add(-time.Hour).Unix())
	if err := g.Character.Save(nil, ch); err != nil {
		t.Fatal(err)
	}
	beforeCharacter := cloneStats(ch.Stats)
	settingsBefore, found, err := g.Settings.Load(nil, EpicCampaignScope)
	if err != nil || !found {
		t.Fatal(found, err)
	}

	under := g.CeraShopAssets
	fault := errors.New("after campaign and character writes")
	g.CeraShopAssets = epicFaultCeraShop{CeraShopAssetUnitOfWork: under, fault: fault}
	if _, err := ActivateEpicCampaign(nil, g, "a", "1", now, func() bool { return true }); !errors.Is(err, fault) {
		t.Fatalf("activation error=%v", err)
	}
	stored, found, err := LoadEpicCampaign(nil, g.Settings)
	if err != nil || !found || stored.Version != EpicCampaignVersion || stored.Key() != c.Key() {
		t.Fatalf("campaign committed after fault: found=%v stored=%+v err=%v", found, stored, err)
	}
	settingsAfter, found, err := g.Settings.Load(nil, EpicCampaignScope)
	if err != nil || !found || !reflect.DeepEqual(settingsAfter.Values, settingsBefore.Values) {
		t.Fatalf("campaign settings changed after fault: before=%v after=%v err=%v", settingsBefore.Values, settingsAfter.Values, err)
	}
	ch, found, err = g.Character.Load(nil, "1")
	if err != nil || !found || !reflect.DeepEqual(ch.Stats, beforeCharacter) || EpicContinuityReady(ch) {
		t.Fatalf("character migration committed after fault: found=%v stats=%v err=%v", found, ch.Stats, err)
	}

	g.CeraShopAssets = under
	migrated, err := ActivateEpicCampaign(nil, g, "a", "1", now, func() bool { return true })
	if err != nil || migrated.Version != EpicCampaignContinuousVersion || migrated.Key() != EpicCampaignContinuousKey {
		t.Fatalf("retry migration campaign=%+v err=%v", migrated, err)
	}
	ch, _, _ = g.Character.Load(nil, "1")
	if !EpicContinuityReady(ch) || ch.Stats[migrated.Key()+":invitations"] != 3900 || ch.Stats[migrated.Key()+":claimed"] != 1 {
		t.Fatalf("retry migration stats=%v", ch.Stats)
	}
}

func TestActivateMigratedClaimedBitsDoNotResendUnderConcurrentClaims(t *testing.T) {
	g := weeklyTestRepos(t)
	c := legacyEpicTestCampaign(t, g)
	now := c.CreatedAt.Add(time.Hour)
	previousStart := c.Starts.AddDate(0, 0, -28)
	ch, found, err := g.Character.Load(nil, "1")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	ch.Level = 90
	if ch.Stats == nil {
		ch.Stats = map[string]int64{}
	}
	seedLegacyEpic(ch.Stats, previousStart, 18000, 7, now.Add(-2*time.Hour).Unix())
	seedLegacyEpic(ch.Stats, c.Starts, 0, 0, now.Add(-time.Hour).Unix())
	if err := g.Character.Save(nil, ch); err != nil {
		t.Fatal(err)
	}
	migrated, err := ActivateEpicCampaign(nil, g, "a", "1", now, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	cat := &EpicCatalog{Thresholds: [3]uint32{1800, 9000, 18000}, Rewards: [3]AttendancePVFItemReward{{ItemID: 42, Count: 1}, {ItemID: 43, Count: 1}, {ItemID: 44, Count: 1}}}
	var deliveries int64
	cmd := EpicClaimCommand{AccountID: "a", CharacterID: "1", Campaign: migrated, Now: now, Validate: func() bool { return true }}
	cmd.Deliver = func(m repo.MailboxRepository, reward AttendancePVFItemReward, source string) (string, error) {
		atomic.AddInt64(&deliveries, 1)
		return repo.AppendSystemMail(nil, m, repo.SystemMailDelivery{RecipientCharacterID: "1", Source: source, CreatedAt: now, Attachments: []repo.MailAttachment{{ItemID: reward.ItemID, Count: reward.Count}}})
	}
	var wg sync.WaitGroup
	errs := make(chan error, 96)
	for i := 0; i < 96; i++ {
		wg.Add(1)
		go func(index uint32) {
			defer wg.Done()
			claim := cmd
			claim.Index = index % 3
			if _, err := ClaimEpicReward(nil, g, cat, claim); err != nil {
				errs <- err
			}
		}(uint32(i))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := atomic.LoadInt64(&deliveries); got != 0 {
		t.Fatalf("claimed migration delivered %d rewards", got)
	}
	mailbox, found, err := g.Mailbox.Load(nil, "1")
	if err != nil || len(mailbox.Mails) != 0 {
		t.Fatalf("mailbox found=%v mails=%d err=%v", found, len(mailbox.Mails), err)
	}
	ch, _, _ = g.Character.Load(nil, "1")
	if ch.Stats[migrated.Key()+":invitations"] != 18000 || ch.Stats[migrated.Key()+":claimed"] != 7 {
		t.Fatalf("migrated claim state=%v", ch.Stats)
	}
}

func cloneStats(stats map[string]int64) map[string]int64 {
	copied := make(map[string]int64, len(stats))
	for key, value := range stats {
		copied[key] = value
	}
	return copied
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
