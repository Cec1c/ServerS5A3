package mysql

import (
	"longheng.io/server/internal/modules/dnf/repository"
	"sync"
)

// mysqlSQLTemplates stores only SQL text derived from validated table names and
// fixed column lists. It never holds player rows, assets or request results.
type mysqlSQLTemplates struct {
	characterMirrorBase sync.Map
	characterJoined     sync.Map
	characterBase       sync.Map
	characterUpsert     sync.Map
}

func (r mysqlRouter) characterJoinedQuery(charTable, locationTable, rosterTable string) string {
	if r.sqlTemplates == nil {
		return buildMySQLCharacterJoinedQuery(charTable, locationTable, rosterTable)
	}
	key := charTable + "\x00" + locationTable + "\x00" + rosterTable
	if cached, ok := r.sqlTemplates.characterJoined.Load(key); ok {
		return cached.(string)
	}
	query := buildMySQLCharacterJoinedQuery(charTable, locationTable, rosterTable)
	actual, _ := r.sqlTemplates.characterJoined.LoadOrStore(key, query)
	return actual.(string)
}

func buildMySQLCharacterJoinedQuery(charTable, locationTable, rosterTable string) string {
	return "SELECT c.character_id, c.account_id, c.slot, c.name, c.job, c.level, " +
		mysqlCharacterStatSelectListC + ", c.created_at, c.updated_at, " +
		"l.channel_id, l.town_id, l.dungeon_id, l.room_id, " +
		"r.character_id, " + mysqlCharacterRosterSelectListR +
		" FROM " + charTable + " c" +
		" LEFT JOIN " + locationTable + " l ON l.character_id = c.character_id" +
		" LEFT JOIN " + rosterTable + " r ON r.character_id = c.character_id" +
		" WHERE c.character_id = ?"
}

func (r mysqlRouter) characterBaseQuery(table string) string {
	key := table
	if r.lockReads {
		key += "\x00FOR UPDATE"
	}
	if r.sqlTemplates != nil {
		if cached, ok := r.sqlTemplates.characterBase.Load(key); ok {
			return cached.(string)
		}
	}
	query := "SELECT character_id, account_id, slot, name, job, level, " + mysqlCharacterStatSelectList() + ", created_at, updated_at FROM " + table + " WHERE character_id = ?"
	if r.lockReads {
		query += " FOR UPDATE"
	}
	if r.sqlTemplates == nil {
		return query
	}
	actual, _ := r.sqlTemplates.characterBase.LoadOrStore(key, query)
	return actual.(string)
}

type characterUpsertTemplateKey struct {
	table       string
	base, stats bool
}

func (r mysqlRouter) characterUpsertQuery(table string, dirtyBase, dirtyStats bool) string {
	key := characterUpsertTemplateKey{table, dirtyBase, dirtyStats}
	if r.sqlTemplates != nil {
		if cached, ok := r.sqlTemplates.characterUpsert.Load(key); ok {
			return cached.(string)
		}
	}
	query := buildCharacterUpsertQuery(table, dirtyBase, dirtyStats)
	if r.sqlTemplates == nil {
		return query
	}
	actual, _ := r.sqlTemplates.characterUpsert.LoadOrStore(key, query)
	return actual.(string)
}
func buildCharacterUpsertQuery(table string, dirtyBase, dirtyStats bool) string {
	columns := []string{"character_id", "updated_at", "account_id", "slot", "name", "job", "level", "created_at"}
	updates := []string{updateValue("updated_at")}
	for _, stat := range mysqlCharacterStatColumns {
		columns = append(columns, stat.column)
	}
	if dirtyBase {
		updates = append(updates, updateValue("account_id"), updateValue("slot"), updateValue("name"), updateValue("job"), updateValue("level"), keepCreatedAt("created_at"))
	}
	if dirtyStats {
		for _, stat := range mysqlCharacterStatColumns {
			if stat.key == repository.CharacterStoryDigestLastLevelStatKey || stat.key == repository.CharacterStoryDigestMigrationVersionStatKey {
				updates = append(updates, updateMonotonicValue(stat.column))
			} else {
				updates = append(updates, updateValue(stat.column))
			}
		}
	}
	return buildUpsert(table, columns, updates)
}
