package main

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	realpostgres "github.com/stackshy/cloudemu/v2/contrib/realengine/postgres"
)

// rdsRoundTripBudget bounds the whole row, the embedded Postgres start
// included.
const rdsRoundTripBudget = 5 * time.Minute

// TestRDSEmbeddedPostgresRoundTrip: an RDS instance created with the real SDK
// is a real Postgres database that lib/pq can write to and read from, and
// stopping the server stops the engine. The engine binds a free port so the
// row never meets another Postgres on 5432.
func TestRDSEmbeddedPostgresRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), rdsRoundTripBudget)
	defer cancel()

	pgPort := freePort(t)
	cfg := testConfig(t, engineSelection{db: dbPostgres})

	awsURL, stop := startAWS(t, cfg, []config.Option{
		config.WithAccountID(cfg.AccountID),
		config.WithRegion(cfg.Region),
		config.WithProjectID(cfg.ProjectID),
		config.WithDatabaseEngine(realpostgres.New(pgPort)),
	})
	defer stop()

	dsn := createAndDescribeDB(ctx, t, rdsClient(t, awsURL))
	sqlRoundTrip(ctx, t, dsn)

	stop()
	assertPortReleased(t, pgPort)
}
