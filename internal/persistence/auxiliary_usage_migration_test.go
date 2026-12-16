package persistence

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

func checkAuxiliaryUsageSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	var withoutRowID, required, rows int
	var primaryKey, timeIndex string
	err := db.QueryRow(`SELECT
		(SELECT wr FROM pragma_table_list WHERE name='auxiliary_usage'),
		(SELECT count(*) FROM pragma_table_info('auxiliary_usage') WHERE "notnull"=1),
		(SELECT group_concat(name) FROM (SELECT name FROM pragma_table_info('auxiliary_usage') WHERE pk>0 ORDER BY pk)),
		(SELECT group_concat(name) FROM pragma_index_info('auxiliary_usage_time')),
		(SELECT count(*) FROM auxiliary_usage)`).Scan(&withoutRowID, &required, &primaryKey, &timeIndex, &rows)
	if err != nil {
		t.Fatal(err)
	}
	if withoutRowID != 1 || required != 13 || primaryKey != "session_id,slot,profile_id,provider_id,model_id,purpose" || timeIndex != "slot" || rows != 0 {
		t.Fatalf("unexpected usage schema: wr=%d required=%d pk=%q index=%q rows=%d", withoutRowID, required, primaryKey, timeIndex, rows)
	}
}

func TestAuxiliaryUsageMigrationFrom6AndFreshDatabase(t *testing.T) {
	_, fresh := currentMigrationFixture(t)
	checkAuxiliaryUsageSchema(t, fresh)
	dir, db := migrationFixtureAt(t, 6)
	insertMigrationDocument(t, db, "sessions", "s", 9, `{"id":"s","revision":9,"counter":9007199254740993}`)
	docs, history := migrationRecords(t, db, "documents"), migrationRecords(t, db, "versions")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	status, err := InspectMigration(t.Context(), dir)
	if err != nil || status.Current != 6 || !status.NeedsMigration || status.Target != FormatVersion {
		t.Fatalf("unexpected source status: %+v %v", status, err)
	}
	for range 2 {
		if err := Migrate(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
	}
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkAuxiliaryUsageSchema(t, store.readDB)
	if !reflect.DeepEqual(docs, migrationRecords(t, store.readDB, "documents")) ||
		!reflect.DeepEqual(history, migrationRecords(t, store.readDB, "versions")) {
		t.Fatal("usage migration changed existing session records")
	}
}

func TestAuxiliaryUsageMigrationRollsBackIndexConflict(t *testing.T) {
	dir, db := migrationFixtureAt(t, 6)
	execMigrationSQL(t, db, "CREATE INDEX auxiliary_usage_time ON documents(id)")
	if err := Migrate(t.Context(), dir); err == nil {
		t.Fatal("migration accepted a conflicting index")
	}
	status, err := InspectMigration(t.Context(), dir)
	if err != nil || status.Current != 6 || !status.NeedsMigration {
		t.Fatalf("failed step advanced migration history: %+v %v", status, err)
	}
	// A successful retry also proves the failed step rolled back CREATE TABLE.
	execMigrationSQL(t, db, "DROP INDEX auxiliary_usage_time")
	if err := Migrate(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	checkAuxiliaryUsageSchema(t, db)
	execMigrationSQL(t, db, "DROP TABLE auxiliary_usage")
	if _, err := InspectMigration(t.Context(), dir); !errors.Is(err, errMigrationFormat) {
		t.Fatalf("inspection accepted an incomplete schema: %v", err)
	}
}
