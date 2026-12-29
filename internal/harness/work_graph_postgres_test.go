package harness

import (
	"context"
	"crypto/rand"
	"database/sql"
	"os"
	"testing"

	"github.com/oines/astral-core/store/postgres"
	"github.com/oines/astral/internal/persistence"
)

func TestPostgresWorkGraphDelegationAndContext(t *testing.T) {
	dsn := os.Getenv("ASTRAL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set ASTRAL_TEST_POSTGRES to run PostgreSQL contract tests")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	if err = postgres.Initialize(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = persistence.MigratePostgres(ctx, db); err != nil {
		t.Fatal(err)
	}
	ns := "harness-work-test/" + rand.Text()
	t.Cleanup(func() {
		if err := postgres.DeleteNamespace(context.Background(), db, ns); err != nil {
			t.Error(err)
		}
		if err := persistence.DeletePostgresNamespace(context.Background(), db, ns); err != nil {
			t.Error(err)
		}
	})
	host, err := persistence.OpenPostgres(ctx, db, ns, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	history, err := postgres.Open(ctx, db, ns)
	if err != nil {
		_ = host.Close()
		t.Fatal(err)
	}
	f := newFixtureWithStores(t, 0, func(context.Context, int, map[string]any) any { return textReply("Agent report.") }, host, history)
	exerciseWorkGraphDelegations(t, f)
}
