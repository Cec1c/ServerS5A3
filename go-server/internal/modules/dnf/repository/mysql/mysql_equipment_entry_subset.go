package mysql

import (
	"context"
	"database/sql"
	"longheng.io/server/internal/modules/dnf/repository"
)

func (s *mysqlEquipmentStore) LoadEquipmentEntrySubset(ctx context.Context, id string, keys []string, slots []int) (repository.EquipmentEntrySubset, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.EquipmentEntrySubset{}, false, err
	}
	if s.router.lockReads || s.trackEntryChanges {
		record, found, err := s.Load(ctx, id)
		return repository.SelectEquipmentEntrySubset(record, keys, slots), found, err
	}
	var result repository.EquipmentEntrySubset
	table, err := s.router.readTable(mysqlEquipmentTable, id)
	if err != nil {
		return result, false, err
	}
	if err = s.router.db.QueryRowContext(ctx, "SELECT character_id FROM "+table+" WHERE character_id = ?", id).Scan(&result.CharacterID); err != nil {
		found, e := scanErr(err)
		return result, found, e
	}
	if len(keys) == 0 && len(slots) == 0 {
		return result, true, nil
	}
	entries, err := s.router.readTable(mysqlEquipmentEntriesTable, id)
	if err != nil {
		return result, false, err
	}
	extra, err := s.router.readTable(mysqlEquipmentExtraTable, id)
	if err != nil {
		return result, false, err
	}
	result.Entries, err = loadEquipmentEntriesFiltered(ctx, s.router, entries, extra, id, keys, slots, true)
	if err != nil {
		return repository.EquipmentEntrySubset{}, false, err
	}
	return result, true, nil
}

// LoadEquipmentSlot locks the parent equipment row (when router.lockReads is
// true) and reads only the requested slot entry and its extra rows, without
// scanning unrelated worn slots or populating loadedSnapshot.
func (s *mysqlEquipmentStore) LoadEquipmentSlot(ctx context.Context, id string, slot int) (repository.EquipmentRecord, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.EquipmentRecord{}, false, err
	}
	table, err := s.router.readTable(mysqlEquipmentTable, id)
	if err != nil {
		return repository.EquipmentRecord{}, false, err
	}
	entriesTable, err := s.router.readTable(mysqlEquipmentEntriesTable, id)
	if err != nil {
		return repository.EquipmentRecord{}, false, err
	}
	extraTable, err := s.router.readTable(mysqlEquipmentExtraTable, id)
	if err != nil {
		return repository.EquipmentRecord{}, false, err
	}
	query := s.router.selectQuery("SELECT character_id, updated_at FROM " + table + " WHERE character_id = ?")
	var record repository.EquipmentRecord
	var updatedAt sql.NullTime
	if err = s.router.db.QueryRowContext(ctx, query, id).Scan(&record.CharacterID, &updatedAt); err != nil {
		found, scanE := scanErr(err)
		return repository.EquipmentRecord{}, found, scanE
	}
	record.Entries, err = loadEquipmentEntriesFiltered(ctx, s.router, entriesTable, extraTable, id, nil, []int{slot}, true)
	if err != nil {
		return repository.EquipmentRecord{}, false, err
	}
	record.UpdatedAt = scanTime(updatedAt)
	return record, true, nil
}
