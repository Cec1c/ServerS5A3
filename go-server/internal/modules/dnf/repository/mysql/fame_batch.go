package mysql

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"longheng.io/server/internal/modules/dnf/repository"
)

const fameBatchSize = 200

func (s *mysqlCharStore) LoadFameInputsBatch(ctx context.Context, ids []string) (map[string]repository.FameCharacterInputs, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make(map[string]repository.FameCharacterInputs, len(ids))
	groups := make([][]string, len(s.router.writeDBs))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := out[id]; ok {
			continue
		}
		if len(groups) == 0 {
			return nil, ErrMySQLConfigInvalid
		}
		shard := pickDatabase(id, len(groups))
		groups[shard] = append(groups[shard], id)
		out[id] = repository.FameCharacterInputs{Equipment: repository.EquipmentRecord{CharacterID: id}}
	}
	for _, group := range groups {
		for chunk := range slices.Chunk(group, fameBatchSize) {
			if err := s.loadFameChunk(ctx, chunk, out); err != nil {
				return nil, err
			}
		}
	}
	return out, ctx.Err()
}

// All keys in a chunk have the same write shard. Materialize one result set
// at a time so the queries never require a second pool connection.
func (s *mysqlCharStore) loadFameChunk(ctx context.Context, ids []string, out map[string]repository.FameCharacterInputs) error {
	read := func(keys []string, table, columns, filter string, scan func(SQLRows) error) error {
		if len(keys) == 0 {
			return nil
		}
		name, err := s.router.writeTable(table, keys[0])
		if err != nil {
			return err
		}
		args := make([]any, len(keys))
		for i, k := range keys {
			args[i] = k
		}
		rows, err := s.router.db.QueryContext(ctx, "SELECT character_id, "+columns+" FROM "+name+" WHERE character_id IN ("+placeholders(len(keys))+")"+filter, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	err := read(ids, mysqlEquipmentEntriesTable, "entry_key, slot_index, item_id, bind_flag, expire_at, raw_entry", "", func(r SQLRows) error {
		var id, k string
		var e repository.EquipmentEntry
		var expire sql.NullTime
		if err := r.Scan(&id, &k, &e.SlotIndex, &e.ItemID, &e.Bind, &expire, &e.RawEntry); err != nil {
			return err
		}
		e.ExpireAt = scanTime(expire)
		b := out[id]
		if b.Equipment.Entries == nil {
			b.Equipment.Entries = make(map[string]repository.EquipmentEntry)
			out[id] = b
		}
		b.Equipment.Entries[k] = e
		return nil
	})
	if err != nil {
		return err
	}
	err = read(ids, mysqlEquipmentExtraTable, "entry_key, extra_key, extra_value", "", func(r SQLRows) error {
		var id, k, attr, v string
		if err := r.Scan(&id, &k, &attr, &v); err != nil {
			return err
		}
		entries := out[id].Equipment.Entries
		e, ok := entries[k]
		if !ok {
			return nil
		}
		if e.Extra == nil {
			e.Extra = make(map[string]string)
			entries[k] = e
		}
		e.Extra[attr] = v
		return nil
	})
	if err != nil {
		return err
	}
	equipped := make(map[string]string)
	var petIDs, matched []string
	err = read(ids, mysqlPetTable, "equipped_key", " AND equipped_key <> ''", func(r SQLRows) error {
		var id, k string
		if err := r.Scan(&id, &k); err != nil {
			return err
		}
		equipped[id] = k
		petIDs = append(petIDs, id)
		return nil
	})
	if err != nil {
		return err
	}
	err = read(petIDs, mysqlPetEntriesTable, "pet_key, item_id, pet_level", "", func(r SQLRows) error {
		var id string
		var pet repository.PetEntry
		if err := r.Scan(&id, &pet.PetKey, &pet.ItemID, &pet.Level); err != nil {
			return err
		}
		if equipped[id] == pet.PetKey {
			b := out[id]
			b.EquippedPet = &pet
			out[id] = b
			matched = append(matched, id)
		}
		return nil
	})
	if err != nil {
		return err
	}
	const enchantKeys = " AND extra_key IN ('pet_enchant_card_item_id','enchant_card_id','value_a','pet_enchant_upgrade_count','byte_12','value_12')"
	err = read(matched, mysqlPetExtraTable, "entry_key, extra_key, extra_value", enchantKeys, func(r SQLRows) error {
		var id, k, attr, v string
		if err := r.Scan(&id, &k, &attr, &v); err != nil {
			return err
		}
		pet := out[id].EquippedPet
		if pet != nil && pet.PetKey == k {
			if pet.Extra == nil {
				pet.Extra = make(map[string]string)
			}
			pet.Extra[attr] = v
		}
		return nil
	})
	if err != nil {
		return err
	}
	err = read(ids, mysqlPetArtifactsTable, "entry_key, item_id, expire_at", "", func(r SQLRows) error {
		var id, k string
		var item repository.ItemStack
		var expire sql.NullTime
		if err := r.Scan(&id, &k, &item.ItemID, &expire); err != nil {
			return err
		}
		item.ExpireAt = scanTime(expire)
		b := out[id]
		if b.PetArtifacts == nil {
			b.PetArtifacts = make(map[string]repository.ItemStack)
			out[id] = b
		}
		b.PetArtifacts[k] = item
		return nil
	})
	if err != nil {
		return err
	}
	return read(ids, mysqlInventoryItemsTable, "entry_key, item_id", " AND collection_name = 'slots' AND entry_key LIKE '101:%'", func(r SQLRows) error {
		var id, k string
		var item repository.ItemStack
		if err := r.Scan(&id, &k, &item.ItemID); err != nil {
			return err
		}
		b := out[id]
		if b.CollectBoxSlots == nil {
			b.CollectBoxSlots = make(map[string]repository.ItemStack)
			out[id] = b
		}
		b.CollectBoxSlots[k] = item
		return nil
	})
}
