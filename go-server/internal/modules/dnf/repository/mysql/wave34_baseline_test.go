package mysql

import (
	"context"
	"database/sql"
	"longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"sort"
	"strings"
	"time"
)

// Baseline bodies from 22d929e8, retained only for same-fixture regression benchmarks.
func wave34LegacySqlFamily(q string) sqlFamilyObservation {
	table := wave34LegacySqlFamilyPrimaryTable(q)
	family := 0
	switch {
	case strings.Contains(q, "SHA2(v.entry_value, 256)"):
		family = 1
	case strings.Contains(table, "character_") || strings.HasSuffix(table, "characters"):
		family = 2
	case strings.Contains(table, "inventory_") || strings.HasSuffix(table, "inventories"):
		family = 3
	case strings.Contains(table, "equipment"):
		family = 4
	case strings.Contains(table, "quest_") || strings.HasSuffix(table, "quests"):
		family = 5
	case strings.Contains(table, "pet_") || strings.HasSuffix(table, "pets"):
		family = 6
	case strings.Contains(table, "auction"):
		family = 7
	case strings.Contains(table, "setting"):
		family = 8
	case strings.Contains(table, "account"):
		family = 9
	}
	return sqlFamilyObservation{family: family, bytes: len(q)}
}

// Repository templates have a fixed uppercase verb and quoted table names.
// Classify their first table, never a column, schema name or joined table.
func wave34LegacySqlFamilyPrimaryTable(q string) string {
	start := -1
	if strings.HasPrefix(q, "UPDATE ") {
		start = len("UPDATE ")
	}
	for _, marker := range []string{" FROM ", " INTO "} {
		if index := strings.Index(q, marker); index >= 0 && (start < 0 || index+len(marker) < start) {
			start = index + len(marker)
		}
	}
	if start < 0 {
		return ""
	}
	table := q[start:]
	if index := strings.IndexAny(table, " \t\n("); index >= 0 {
		table = table[:index]
	}
	if index := strings.LastIndexByte(table, '.'); index >= 0 {
		table = table[index+1:]
	}
	return strings.Trim(table, "`")
}
func wave34LegacyChangedAccountItemKeys(before, after map[string]repository.ItemStack) []string {
	keys := make([]string, 0)
	for key, previous := range before {
		current, found := after[key]
		if !found || !reflect.DeepEqual(previous, current) {
			keys = append(keys, key)
		}
	}
	for key := range after {
		if _, found := before[key]; !found {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}
func wave34LegacyLoadMailsWithShape(
	ctx context.Context,
	router mysqlRouter,
	mailsTable, metadataTable, attachmentsTable, attachmentExtraTable, characterID string,
	shape *mailStorageShape,
) (map[string]repository.MailRecord, error) {
	query := router.selectQuery("SELECT mail_id, sender_character_id, sender_name, recipient_character_id, recipient_name, title, body, gold, read_flag, claimed_flag, deleted_flag, created_at, expire_at FROM " + mailsTable + " WHERE character_id = ? ORDER BY mail_id")
	rows, err := router.db.QueryContext(ctx, query, characterID)
	if err != nil {
		return nil, err
	}
	var mails map[string]repository.MailRecord
	for rows.Next() {
		var mail repository.MailRecord
		var createdAt, expireAt sql.NullTime
		if err := rows.Scan(
			&mail.MailID,
			&mail.SenderCharacterID,
			&mail.SenderName,
			&mail.RecipientCharacterID,
			&mail.RecipientName,
			&mail.Title,
			&mail.Body,
			&mail.Gold,
			&mail.Read,
			&mail.Claimed,
			&mail.Deleted,
			&createdAt,
			&expireAt,
		); err != nil {
			rows.Close()
			return nil, err
		}
		mail.CreatedAt = scanTime(createdAt)
		mail.ExpireAt = scanTime(expireAt)
		if mails == nil {
			mails = make(map[string]repository.MailRecord)
		}
		mails[mail.MailID] = mail
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	metadata, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT mail_id, metadata_key, metadata_value FROM "+metadataTable+" WHERE character_id = ? ORDER BY mail_id, metadata_key"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	for metadata.Next() {
		var mailID, key, value string
		if err := metadata.Scan(&mailID, &key, &value); err != nil {
			metadata.Close()
			return nil, err
		}
		mail, ok := mails[mailID]
		if !ok {
			if shape != nil {
				shape.nonCanonical = true
			}
			continue
		}
		if mail.Metadata == nil {
			mail.Metadata = make(map[string]string)
		}
		mail.Metadata[key] = value
		mails[mailID] = mail
	}
	if err := metadata.Err(); err != nil {
		metadata.Close()
		return nil, err
	}
	if err := metadata.Close(); err != nil {
		return nil, err
	}

	attachments, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT mail_id, attachment_index, item_id, item_count, bind_flag, expire_at, raw_entry FROM "+attachmentsTable+" WHERE character_id = ? ORDER BY mail_id, attachment_index"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	for attachments.Next() {
		var mailID string
		var index int
		var attachment repository.MailAttachment
		var expireAt sql.NullTime
		var rawEntry []byte
		if err := attachments.Scan(&mailID, &index, &attachment.ItemID, &attachment.Count, &attachment.Bind, &expireAt, &rawEntry); err != nil {
			attachments.Close()
			return nil, err
		}
		mail, ok := mails[mailID]
		if !ok {
			if shape != nil {
				shape.nonCanonical = true
			}
			continue
		}
		if shape != nil && index != len(mail.Attachments) {
			shape.nonCanonical = true
			if index < 0 {
				continue
			}
		}
		attachment.ExpireAt = scanTime(expireAt)
		if shape != nil && rawEntry != nil && len(rawEntry) == 0 {
			// The public aggregate loader normalizes an empty BLOB to nil. A
			// replacement must still preserve its NULL-versus-empty behavior.
			shape.nonCanonical = true
		}
		attachment.RawEntry = append([]byte(nil), rawEntry...)
		for len(mail.Attachments) <= index {
			mail.Attachments = append(mail.Attachments, repository.MailAttachment{})
		}
		mail.Attachments[index] = attachment
		mails[mailID] = mail
	}
	if err := attachments.Err(); err != nil {
		attachments.Close()
		return nil, err
	}
	if err := attachments.Close(); err != nil {
		return nil, err
	}

	extras, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT mail_id, attachment_index, extra_key, extra_value FROM "+attachmentExtraTable+" WHERE character_id = ? ORDER BY mail_id, attachment_index, extra_key"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	defer extras.Close()
	for extras.Next() {
		var mailID, key, value string
		var index int
		if err := extras.Scan(&mailID, &index, &key, &value); err != nil {
			return nil, err
		}
		mail, ok := mails[mailID]
		if !ok || index < 0 || index >= len(mail.Attachments) {
			if shape != nil {
				shape.nonCanonical = true
			}
			continue
		}
		if mail.Attachments[index].Extra == nil {
			mail.Attachments[index].Extra = make(map[string]string)
		}
		mail.Attachments[index].Extra[key] = value
		mails[mailID] = mail
	}
	if err := extras.Err(); err != nil {
		return nil, err
	}
	return mails, nil
}
func wave34LegacyLoadSkillStates(ctx context.Context, router mysqlRouter, table, characterID string) (map[int64]repository.SkillState, error) {
	rows, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT skill_id, skill_level, enabled FROM "+table+" WHERE character_id = ? ORDER BY skill_id"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values map[int64]repository.SkillState
	for rows.Next() {
		var skillID int64
		var state repository.SkillState
		if err := rows.Scan(&skillID, &state.Level, &state.Enabled); err != nil {
			return nil, err
		}
		if values == nil {
			values = make(map[int64]repository.SkillState)
		}
		values[skillID] = state
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}
func wave34LegacyLoadSkillLayouts(ctx context.Context, router mysqlRouter, table, characterID string) (map[int]repository.SkillLayout, error) {
	rows, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT tree_id, slot_index, skill_id FROM "+table+" WHERE character_id = ? ORDER BY tree_id, slot_index"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var layouts map[int]repository.SkillLayout
	for rows.Next() {
		var treeID, slot int
		var skillID uint16
		if err := rows.Scan(&treeID, &slot, &skillID); err != nil {
			return nil, err
		}
		if layouts == nil {
			layouts = make(map[int]repository.SkillLayout)
		}
		layout := layouts[treeID]
		if layout == nil {
			layout = make(repository.SkillLayout)
		}
		layout[slot] = skillID
		layouts[treeID] = layout
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return layouts, nil
}
func wave34LegacyLoadSkillCooldowns(ctx context.Context, router mysqlRouter, table, characterID string) (map[int64]time.Time, error) {
	rows, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT skill_id, expires_at FROM "+table+" WHERE character_id = ? ORDER BY skill_id"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cooldowns map[int64]time.Time
	for rows.Next() {
		var skillID int64
		var expiresAt time.Time
		if err := rows.Scan(&skillID, &expiresAt); err != nil {
			return nil, err
		}
		if cooldowns == nil {
			cooldowns = make(map[int64]time.Time)
		}
		cooldowns[skillID] = expiresAt.UTC()
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cooldowns, nil
}
func wave34LegacyUpsert(table string, base, stats bool) string {
	columns := []string{"character_id", "updated_at"}
	updates := []string{updateValue("updated_at")}
	columns = append(columns, "account_id", "slot", "name", "job", "level", "created_at")
	for _, stat := range mysqlCharacterStatColumns {
		columns = append(columns, stat.column)
	}
	if base {
		updates = append(updates,
			updateValue("account_id"),
			updateValue("slot"),
			updateValue("name"),
			updateValue("job"),
			updateValue("level"),
			keepCreatedAt("created_at"),
		)
	}
	if stats {
		for _, stat := range mysqlCharacterStatColumns {
			if stat.key == repository.CharacterStoryDigestLastLevelStatKey || stat.key == repository.CharacterStoryDigestMigrationVersionStatKey {
				updates = append(updates, updateMonotonicValue(stat.column))
				continue
			}
			updates = append(updates, updateValue(stat.column))
		}
	}
	return buildUpsert(table, columns, updates)
}
func wave34LegacyChangedEquipmentEntryKeys(before, after map[string]repository.EquipmentEntry) []string {
	var keys []string
	for key, old := range before {
		if next, found := after[key]; !found || !reflect.DeepEqual(old, next) {
			keys = append(keys, key)
		}
	}
	for key := range after {
		if _, found := before[key]; !found {
			keys = append(keys, key)
		}
	}
	return sortedUniqueStrings(keys)
}
func (s *mysqlSkillStore) wave34LegacyLoad(ctx context.Context, characterID string) (repository.SkillRecord, bool, error) {
	table, err := s.router.readTable(mysqlSkillTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	statesTable, err := s.router.readTable(mysqlSkillStatesTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	layoutsTable, err := s.router.readTable(mysqlSkillLayoutsTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	cooldownsTable, err := s.router.readTable(mysqlSkillCooldownsTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	query := s.router.selectQuery("SELECT character_id, total_sp, remaining_sp, total_tp, remaining_tp, synced_level, updated_at FROM " + table + " WHERE character_id = ?")
	var record repository.SkillRecord
	var updatedAt sql.NullTime
	err = s.router.db.QueryRowContext(ctx, query, characterID).Scan(
		&record.CharacterID,
		&record.Points.TotalSP,
		&record.Points.RemainingSP,
		&record.Points.TotalTP,
		&record.Points.RemainingTP,
		&record.Points.SyncedLevel,
		&updatedAt,
	)
	if err != nil {
		ok, scanErr := scanErr(err)
		return repository.SkillRecord{}, ok, scanErr
	}
	record.Skills, err = wave34LegacyLoadSkillStates(ctx, s.router, statesTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	record.Layouts, err = wave34LegacyLoadSkillLayouts(ctx, s.router, layoutsTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	record.Cooldowns, err = wave34LegacyLoadSkillCooldowns(ctx, s.router, cooldownsTable, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	record.Trees, err = s.loadSkillTrees(ctx, characterID)
	if err != nil {
		return repository.SkillRecord{}, false, err
	}
	record.UpdatedAt = scanTime(updatedAt)
	return repository.CloneSkill(record), true, nil
}

// Save 保存完整 DNF 技能记录到 MySQL。
