package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/stackshy/cloudemu/v2/config"
	realpostgres "github.com/stackshy/cloudemu/v2/contrib/realengine/postgres"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

var (
	errOldDatabaseKept = errors.New("old database still exists after reset")
	errEngineRestarted = errors.New("engine closed by reset: the Postgres server was stopped and started again")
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

// TestResetKeepsSharedEnginesRunning checks that /_cloudemu/reset keeps the
// shared embedded Postgres running and drops what it held: a database created
// after the reset is reachable with lib/pq on the same running server, and
// the one created before is gone.
func TestResetKeepsSharedEnginesRunning(t *testing.T) {
	pgPort := freePort(t)
	engine := realpostgres.New(pgPort)

	t.Cleanup(func() { _ = engine.Close() })

	cfg := testConfig(t, engineSelection{db: dbPostgres})
	cfg.Admin = true

	awsURL, stop := startAWS(t, cfg, []config.Option{
		config.WithAccountID(cfg.AccountID),
		config.WithRegion(cfg.Region),
		config.WithProjectID(cfg.ProjectID),
		config.WithDatabaseEngine(engine),
	})
	defer stop()

	ctx := t.Context()
	client := rdsClient(t, awsURL)

	dsn := createAndDescribeDB(ctx, t, client)
	sqlRoundTrip(ctx, t, dsn)

	started, err := serverStart(ctx, dsn)
	if err != nil {
		t.Fatalf("server start time before reset: %v", err)
	}

	if code := post(t, awsURL+"/_cloudemu/reset", nil); code != http.StatusOK {
		t.Fatalf("reset status = %d, want 200", code)
	}

	servetest.Expect(t, nil, "reset keeps the shared engines", func() error {
		return freshDatabaseAfterReset(ctx, t, client, started)
	})
}

// serverStart returns when the Postgres server behind dsn started.
func serverStart(ctx context.Context, dsn string) (string, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return "", err
	}
	defer db.Close()

	var started string
	err = db.QueryRowContext(ctx, `SELECT pg_postmaster_start_time()::text`).Scan(&started)

	return started, err
}

// freshDatabaseAfterReset creates an RDS instance after a reset, connects to
// it and checks that the server is the one that ran before the reset and that
// the database of the instance created before is gone.
func freshDatabaseAfterReset(ctx context.Context, t *testing.T, client *rds.Client, started string) error {
	t.Helper()

	const (
		instanceID = "after-reset"
		dbName     = "afterreset"
		user       = "afteruser"
		password   = "after-secret-pw"
	)

	if _, err := client.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String(instanceID),
		Engine:               aws.String("postgres"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		AllocatedStorage:     aws.Int32(20),
		MasterUsername:       aws.String(user),
		MasterUserPassword:   aws.String(password),
		DBName:               aws.String(dbName),
	}); err != nil {
		return fmt.Errorf("CreateDBInstance after reset: %w", err)
	}

	desc, err := client.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{DBInstanceIdentifier: aws.String(instanceID)})
	if err != nil {
		return fmt.Errorf("DescribeDBInstances after reset: %w", err)
	}

	if len(desc.DBInstances) != 1 || desc.DBInstances[0].Endpoint == nil {
		return fmt.Errorf("no endpoint after reset: %+v", desc.DBInstances)
	}

	ep := desc.DBInstances[0].Endpoint

	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		aws.ToString(ep.Address), aws.ToInt32(ep.Port), user, password, dbName)

	now, err := serverStart(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect to the new instance after reset: %w", err)
	}

	if now != started {
		return fmt.Errorf("%w (started %s, now %s)", errEngineRestarted, started, now)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	var old int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_database WHERE datname = 'appdb'`).Scan(&old); err != nil {
		return fmt.Errorf("query the new instance after reset: %w", err)
	}

	if old != 0 {
		return errOldDatabaseKept
	}

	return nil
}

// slowTeardown delays the removal of a database, as a loaded machine does.
type slowTeardown struct {
	config.DatabaseEngine
	entered, release chan struct{}
}

func (e *slowTeardown) Deprovision(ctx context.Context, instanceID string) error {
	close(e.entered)
	<-e.release

	return e.DatabaseEngine.Deprovision(ctx, instanceID)
}

// TestSlowEngineDoesNotBlockDescribe: while the real Postgres takes long to
// drop a database, DescribeDBInstances of the real SDK still answers.
func TestSlowEngineDoesNotBlockDescribe(t *testing.T) {
	postgres := realpostgres.New(freePort(t))

	t.Cleanup(func() { _ = postgres.Close() })

	engine := &slowTeardown{DatabaseEngine: postgres, entered: make(chan struct{}), release: make(chan struct{})}
	cfg := testConfig(t, engineSelection{db: dbPostgres})

	awsURL, stop := startAWS(t, cfg, []config.Option{
		config.WithAccountID(cfg.AccountID),
		config.WithRegion(cfg.Region),
		config.WithProjectID(cfg.ProjectID),
		config.WithDatabaseEngine(engine),
	})
	defer stop()

	client := rdsClient(t, awsURL)
	createAndDescribeDB(t.Context(), t, client)

	deleted := make(chan error, 1)

	go func() {
		_, err := client.DeleteDBInstance(t.Context(), &rds.DeleteDBInstanceInput{
			DBInstanceIdentifier: aws.String("app-db"), SkipFinalSnapshot: aws.Bool(true),
		})
		deleted <- err
	}()

	<-engine.entered

	servetest.Expect(t, nil, "describe during a slow teardown", func() error {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		_, err := client.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{})

		return err
	})

	close(engine.release)

	if err := <-deleted; err != nil {
		t.Fatalf("DeleteDBInstance: %v", err)
	}
}
