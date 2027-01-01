package main

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/stackshy/cloudemu/v2/config"
)

// noDocker is a socket probe that reports Docker as unavailable, so a
// Docker-backed selection is forced down its degrade path regardless of the test
// host, deterministic without requiring (or forbidding) a real docker socket.
func noDocker() bool { return false }

// withDocker is the opposite probe, so a test can exercise the real-selection
// path without a live socket.
func withDocker() bool { return true }

// modeFor returns the MODE row for a capability, failing if it is missing.
func modeFor(t *testing.T, modes []engineMode, capability string) engineMode {
	t.Helper()

	for _, m := range modes {
		if m.capability == capability {
			return m
		}
	}

	t.Fatalf("no MODE row for capability %q", capability)

	return engineMode{}
}

// TestDockerBackedEngineDegradesWithoutSocket asserts that every Docker-backed
// selection degrades to in-memory (a MODE row, not an error) when the socket is
// absent, and that the degraded capability wires no real engine option.
func TestDockerBackedEngineDegradesWithoutSocket(t *testing.T) {
	cases := []struct {
		name string
		sel  engineSelection
		cap  string
	}{
		{"db=mysql", engineSelection{db: dbMySQL}, capDB},
		{"db=both", engineSelection{db: dbBoth}, capDB},
		{"compute=docker", engineSelection{compute: backingDocker}, capCompute},
		{"containers=docker", engineSelection{containers: backingDocker}, capContainers},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, modes, err := tc.sel.buildEngineOptions(noDocker)
			if err != nil {
				t.Fatalf("buildEngineOptions returned error instead of degrading: %v", err)
			}

			m := modeFor(t, modes, tc.cap)
			if m.status != modeMemory {
				t.Fatalf("%s status = %q, want %q", tc.cap, m.status, modeMemory)
			}

			if m.detail != reasonNoDocker {
				t.Fatalf("%s detail = %q, want %q", tc.cap, m.detail, reasonNoDocker)
			}

			// The degraded capability must wire no real engine.
			o := config.NewOptions(opts...)

			switch tc.cap {
			case capDB:
				if o.DatabaseEngine != nil {
					t.Fatalf("db degraded but DatabaseEngine is wired")
				}
			case capCompute:
				if o.ComputeEngine != nil {
					t.Fatalf("compute degraded but ComputeEngine is wired")
				}
			case capContainers:
				if o.ContainerEngine != nil {
					t.Fatalf("containers degraded but ContainerEngine is wired")
				}
			}
		})
	}
}

// TestDegradedEngineStillBoots proves a Docker-backed selection with the socket
// absent still boots the full server and the degraded capability works in-memory:
// the db degrades to memory, yet an RDS instance can be created and describes with
// a (synthetic) endpoint. The probe is forced false, so the test never requires
// Docker.
func TestDegradedEngineStillBoots(t *testing.T) {
	cfg := testConfig(t, engineSelection{db: dbMySQL})

	opts, modes, err := buildOptions(&cfg, noDocker)
	if err != nil {
		t.Fatalf("buildOptions: %v", err)
	}

	if m := modeFor(t, modes, capDB); m.status != modeMemory {
		t.Fatalf("db status = %q, want %q", m.status, modeMemory)
	}

	awsURL, stop := startAWS(t, cfg, opts)
	defer stop()

	client := rdsClient(t, awsURL)
	ctx := context.Background()

	if _, err := client.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("degraded-db"),
		Engine:               aws.String("mysql"),
		DBInstanceClass:      aws.String("db.t3.micro"),
		AllocatedStorage:     aws.Int32(20),
		MasterUsername:       aws.String("u"),
		MasterUserPassword:   aws.String("password-123"),
	}); err != nil {
		t.Fatalf("CreateDBInstance on degraded (in-memory) db: %v", err)
	}

	desc, err := client.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
		DBInstanceIdentifier: aws.String("degraded-db"),
	})
	if err != nil {
		t.Fatalf("DescribeDBInstances: %v", err)
	}

	if len(desc.DBInstances) != 1 || desc.DBInstances[0].Endpoint == nil {
		t.Fatalf("degraded db reported no endpoint: %+v", desc.DBInstances)
	}
}

// TestStorageEngineWiresOption proves --storage=localfs wires a config.StorageEngine
// into the built options and records a real MODE row, a unit-level check that
// needs no S3 SDK.
func TestStorageEngineWiresOption(t *testing.T) {
	sel := engineSelection{storage: storageLocalFS, storageDir: t.TempDir()}

	opts, modes, err := sel.buildEngineOptions(withDocker)
	if err != nil {
		t.Fatalf("buildEngineOptions: %v", err)
	}

	if o := config.NewOptions(opts...); o.StorageEngine == nil {
		t.Fatalf("storage=localfs did not wire a StorageEngine into the options")
	}

	if m := modeFor(t, modes, capStorage); m.status != modeReal {
		t.Fatalf("storage status = %q, want %q", m.status, modeReal)
	}
}

// TestStorageEngineOffByDefault proves the default selection wires no storage
// engine, keeping object bytes in-memory.
func TestStorageEngineOffByDefault(t *testing.T) {
	sel := allEnginesOff()

	opts, modes, err := sel.buildEngineOptions(withDocker)
	if err != nil {
		t.Fatalf("buildEngineOptions: %v", err)
	}

	if o := config.NewOptions(opts...); o.StorageEngine != nil {
		t.Fatalf("storage engine wired with no --storage flag")
	}

	if m := modeFor(t, modes, capStorage); m.status != modeOff {
		t.Fatalf("storage status = %q, want %q", m.status, modeOff)
	}
}

// uidProbe returns an effective-uid probe fixed to uid, so the root degrade path
// runs the same on any host (a CI runner, a root container or a laptop).
func uidProbe(uid int) func() int { return func() int { return uid } }

// TestPostgresDegradesWhenRunningAsRoot covers #1819: initdb refuses to run as
// root, so --db=postgres under uid 0 must not claim "real". The db falls back to
// in-memory with the reason, and no database engine is wired.
func TestPostgresDegradesWhenRunningAsRoot(t *testing.T) {
	sel := engineSelection{db: dbPostgres, euid: uidProbe(0)}

	opts, modes, err := sel.buildEngineOptions(withDocker)
	if err != nil {
		t.Fatalf("buildEngineOptions returned error instead of degrading: %v", err)
	}

	m := modeFor(t, modes, capDB)
	if m.status != modeMemory || m.detail != reasonPostgresRoot {
		t.Fatalf("db mode = %q (%q), want %q (%q)", m.status, m.detail, modeMemory, reasonPostgresRoot)
	}

	if o := config.NewOptions(opts...); o.DatabaseEngine != nil {
		t.Fatalf("db degraded but DatabaseEngine is wired")
	}
}

// TestPostgresRealWhenNotRoot proves a non-root process keeps the embedded
// Postgres engine and the "real" MODE row.
func TestPostgresRealWhenNotRoot(t *testing.T) {
	sel := engineSelection{db: dbPostgres, euid: uidProbe(10001)}

	opts, modes, err := sel.buildEngineOptions(withDocker)
	if err != nil {
		t.Fatalf("buildEngineOptions: %v", err)
	}

	if m := modeFor(t, modes, capDB); m.status != modeReal {
		t.Fatalf("db status = %q, want %q", m.status, modeReal)
	}

	if o := config.NewOptions(opts...); o.DatabaseEngine == nil {
		t.Fatalf("db=postgres as non-root wired no DatabaseEngine")
	}
}

// TestEnginesListenOnTheServerHost: the embedded Redis listens where --host
// says, so a published container port reaches it.
func TestEnginesListenOnTheServerHost(t *testing.T) {
	cfg, err := parseFlags([]string{"--host", "0.0.0.0", "--cache", "redis"}, noEnv, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}

	opts, _, err := buildOptions(&cfg, noDocker)
	if err != nil {
		t.Fatalf("buildOptions: %v", err)
	}

	eng := config.NewOptions(opts...).CacheEngine
	t.Cleanup(func() { _ = eng.(io.Closer).Close() })

	res, err := eng.Provision(t.Context(), config.CacheProvisionRequest{CacheID: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}

	if res.Host != "127.0.0.1" || res.Port < 6379 || res.Port > 6478 {
		t.Errorf("endpoint = %s:%d, want 127.0.0.1 and a port from 6379", res.Host, res.Port)
	}
}

// TestBothKeepsMySQLWhenRunningAsRoot proves --db=both under uid 0 keeps the
// Docker MySQL half real and reports the Postgres half as in-memory, instead of
// dropping MySQL too or claiming both are real.
func TestBothKeepsMySQLWhenRunningAsRoot(t *testing.T) {
	sel := engineSelection{db: dbBoth, euid: uidProbe(0)}

	opts, modes, err := sel.buildEngineOptions(withDocker)
	if err != nil {
		t.Fatalf("buildEngineOptions: %v", err)
	}

	m := modeFor(t, modes, capDB)
	if m.status != modeReal || m.detail != detailMySQLOnlyRoot {
		t.Fatalf("db mode = %q (%q), want %q (%q)", m.status, m.detail, modeReal, detailMySQLOnlyRoot)
	}

	if o := config.NewOptions(opts...); o.DatabaseEngine == nil {
		t.Fatalf("db=both as root wired no DatabaseEngine for the MySQL half")
	}
}

// TestWarnDegradedNamesRootReason proves the stderr warning (shown even under
// --quiet) carries the root reason, so a user sees why Postgres is not real.
func TestWarnDegradedNamesRootReason(t *testing.T) {
	var buf strings.Builder

	warnDegraded(&buf, []engineMode{{capDB, modeMemory, reasonPostgresRoot}})

	want := "warning: db engine fell back to in-memory (" + reasonPostgresRoot + ")\n"
	if buf.String() != want {
		t.Fatalf("warning = %q, want %q", buf.String(), want)
	}
}
