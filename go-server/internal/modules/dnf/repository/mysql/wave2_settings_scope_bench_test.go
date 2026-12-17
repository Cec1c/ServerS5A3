package mysql

import (
	"context"
	"testing"
)

// Each operation represents a new transaction scope; no cache survives an operation.
func BenchmarkWave2SettingsScope(b *testing.B) {
	for _, cached := range []bool{false, true} {
		b.Run(boolBenchmarkName(cached), func(b *testing.B) {
			group := benchmarkMySQLGroup(b, benchmarkSettingsDatabase())
			prototype := group.Settings.(*mysqlSettingsStore)
			prototype.router.lockReads = true
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				store := &mysqlSettingsStore{mysqlStoreBase: prototype.mysqlStoreBase, cacheLockedReads: cached}
				for n := 0; n < 4; n++ {
					record, found, err := store.Load(ctx, "scope-bench")
					if err != nil || !found {
						b.Fatal(found, err)
					}
					benchmarkSettingsSink = record
				}
			}
		})
	}
}
