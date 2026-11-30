package mysql

import (
	"longheng.io/server/internal/platform/metrics"
	"strings"
	"sync/atomic"
	"time"
)

var sqlFamilyNames = [...]string{"other", "guild_snapshot", "character", "inventory", "equipment", "quest", "pet", "auction", "settings", "account"}

type sqlFamilySeries struct {
	count          atomic.Int64
	nanos          atomic.Int64
	rows           atomic.Int64
	statementBytes atomic.Int64
}
type sqlFamilyObservation struct {
	family int
	bytes  int
}

func sqlFamily(q string) sqlFamilyObservation {
	if strings.HasPrefix(q, "SELECT SHA2(v.entry_value, 256)") {
		return sqlFamilyObservation{family: 1, bytes: len(q)}
	}
	table := sqlFamilyPrimaryTable(q)
	family := 0
	switch {
	case (strings.Contains(table, "setting") || table == "") && strings.Contains(q, "SHA2(v.entry_value, 256)"):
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
func sqlFamilyPrimaryTable(q string) string {
	start := -1
	switch {
	case strings.HasPrefix(q, "INSERT INTO "):
		start = len("INSERT INTO ")
	case strings.HasPrefix(q, "UPDATE "):
		start = len("UPDATE ")
	case strings.HasPrefix(q, "DELETE FROM "):
		start = len("DELETE FROM ")
	default:
		// FROM locates SELECT's table. Only search the preceding prefix for INTO,
		// retaining SELECT ... INTO compatibility without scanning the SQL tail twice.
		prefix := q
		if index := strings.Index(q, " FROM "); index >= 0 {
			start = index + len(" FROM ")
			prefix = q[:index]
		}
		if index := strings.Index(prefix, " INTO "); index >= 0 {
			start = index + len(" INTO ")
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
func (o *SQLObservation) finishFamily(kind int, duration time.Duration, rows int64, d sqlFamilyObservation) {
	if o == nil {
		return
	}
	if d.family < 0 || d.family >= len(sqlFamilyNames) {
		return
	}
	s := &o.families[d.family][kind]
	s.count.Add(1)
	s.nanos.Add(int64(duration))
	s.rows.Add(rows)
	s.statementBytes.Add(int64(d.bytes))
}
func (o *SQLObservation) observeFamilies(registry *metrics.Registry) {
	for family, name := range sqlFamilyNames {
		for kind, operation := range sqlObserveNames {
			s := &o.families[family][kind]
			labels := map[string]string{"family": name, "operation": operation}
			registry.SetCounter("dnf_mysql_family_calls_total", labels, s.count.Load())
			registry.SetCounter("dnf_mysql_family_nanoseconds_total", labels, s.nanos.Load())
			registry.SetCounter("dnf_mysql_family_rows_read_total", labels, s.rows.Load())
			registry.SetCounter("dnf_mysql_family_statement_bytes_total", labels, s.statementBytes.Load())
		}
	}
}
