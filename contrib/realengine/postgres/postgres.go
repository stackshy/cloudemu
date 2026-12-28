// Package postgres provides an opt-in real PostgreSQL engine that backs
// CloudEmu's relational-database instances, so clients can run actual SQL
// against the emulator instead of a synthetic endpoint.
//
// It lives in a separate module on purpose: its heavyweight dependency (a real
// Postgres binary, run without Docker via embedded-postgres) stays out of the
// core cloudemu module, preserving the in-memory, no-Docker default. Wire it in
// with config.WithDatabaseEngine(postgres.New(0)).
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/lib/pq"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/internal/rtaddr"
)

const (
	// defaultPort is the standard PostgreSQL port. Azure PostgreSQL Flexible
	// Server and GCP Cloud SQL never surface a port in their SDK responses;
	// clients always connect on 5432, so the engine must listen there for a
	// real client to connect using only the SDK response. (AWS RDS surfaces the
	// port explicitly and works on any port.) Only one Postgres server can bind
	// 5432 on a host; pass an explicit port to co-host more than one.
	defaultPort = 5432
	// adminUser is the engine's internal bootstrap superuser. It is deliberately
	// NOT "postgres": Cloud SQL's fixed root user is "postgres", so a provisioned
	// tenant role by that name must be free to be created (and given the caller's
	// rootPassword) without colliding with, or overwriting the password of, the
	// maintenance superuser the engine itself connects as. adminDB stays the
	// default "postgres" maintenance database, which initdb always creates.
	adminUser       = "cloudemu_superuser"
	adminPassword   = "cloudemu_superuser"
	adminDB         = "postgres"
	defaultRole     = "cloudemu"
	defaultPassword = "cloudemu"
)

// Postgres is a config.DatabaseEngine backed by one real embedded Postgres
// server. Each provisioned instance becomes its own database (and login role)
// inside that server. Safe for concurrent use within a process.
type Postgres struct {
	listen rtaddr.Listen
	port   int

	mu      sync.Mutex
	pg      *embeddedpostgres.EmbeddedPostgres
	started bool
	hbaFile string            // client rules of a server open to other hosts
	dbs     map[string]string // instanceID -> database name
}

// New returns a Postgres engine that listens on port (0 = default) of the
// loopback interface. The server starts lazily on the first Provision.
func New(port int) *Postgres { return NewOn("", port) }

// NewOn is New for a server that also listens on host: an address of this
// machine, or 0.0.0.0 for all of them, which a published container port needs.
// Clients from elsewhere log in with the credentials of their instance.
func NewOn(host string, port int) *Postgres {
	if port == 0 {
		port = defaultPort
	}

	return &Postgres{listen: rtaddr.New(host), port: port, dbs: map[string]string{}}
}

// Provision creates a login role and database for the instance (making its
// master credentials usable) and returns the address to connect to.
//
//nolint:gocritic // req is the by-value DTO defined by the DatabaseEngine contract
func (p *Postgres) Provision(ctx context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.ensureStarted(); err != nil {
		return config.ProvisionResult{}, err
	}

	db, err := p.adminConn()
	if err != nil {
		return config.ProvisionResult{}, err
	}
	defer db.Close()

	role := orDefault(req.Username, defaultRole)
	password := orDefault(req.Password, defaultPassword)
	dbName := orDefault(req.DBName, req.InstanceID)

	if err := ensureRole(ctx, db, role, password); err != nil {
		return config.ProvisionResult{}, err
	}

	if err := ensureDatabase(ctx, db, dbName, role); err != nil {
		return config.ProvisionResult{}, err
	}

	p.dbs[req.InstanceID] = dbName

	return config.ProvisionResult{Host: p.listen.Endpoint(), Port: p.port}, nil
}

// Deprovision drops the database backing the instance. No-op if unknown.
func (p *Postgres) Deprovision(ctx context.Context, instanceID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	dbName, ok := p.dbs[instanceID]
	if !ok || !p.started {
		return nil
	}

	db, err := p.adminConn()
	if err != nil {
		return err
	}
	defer db.Close()

	if err := dropDatabase(ctx, db, dbName); err != nil {
		return err
	}

	delete(p.dbs, instanceID)

	return nil
}

// ResetEngine drops the database of every provisioned instance and keeps the
// server running, so a reset starts empty without a slow restart.
func (p *Postgres) ResetEngine(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.started || len(p.dbs) == 0 {
		return nil
	}

	db, err := p.adminConn()
	if err != nil {
		return err
	}
	defer db.Close()

	var errs []error

	for id, dbName := range p.dbs {
		if err := dropDatabase(ctx, db, dbName); err != nil {
			errs = append(errs, fmt.Errorf("drop %q: %w", dbName, err))

			continue
		}

		delete(p.dbs, id)
	}

	return errors.Join(errs...)
}

// dropDatabase ends the sessions open on name, then drops it.
func dropDatabase(ctx context.Context, db *sql.DB, name string) error {
	// Terminate open connections so DROP DATABASE isn't blocked.
	if _, err := db.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1`, name); err != nil {
		return err
	}

	_, err := db.ExecContext(ctx, "DROP DATABASE IF EXISTS "+pq.QuoteIdentifier(name))

	return err
}

// Close stops the embedded Postgres server. Safe to call more than once.
func (p *Postgres) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.started {
		return nil
	}

	p.started = false

	return errors.Join(p.pg.Stop(), p.removeHBA())
}

// hbaRules are the client rules of a server open to other hosts. The defaults
// admit only loopback. The engine's own superuser has a well-known password, so
// it stays local.
const hbaRules = `local all all password
host all all 127.0.0.1/32 password
host all all ::1/128 password
host all ` + adminUser + ` all reject
host all all all scram-sha-256
`

// startParameters opens the server to the hosts of p.listen. It returns nil for
// a loopback server, which runs with the defaults.
func (p *Postgres) startParameters() (map[string]string, error) {
	if p.listen.Loopback() {
		return nil, nil
	}

	f, err := os.CreateTemp("", "cloudemu-pg-hba-*.conf")
	if err != nil {
		return nil, err
	}

	p.hbaFile = f.Name()
	_, err = f.WriteString(hbaRules)

	if err = errors.Join(err, f.Close()); err != nil {
		return nil, errors.Join(err, p.removeHBA())
	}

	addresses := "*"
	if !p.listen.All() {
		addresses = "127.0.0.1," + p.listen.Endpoint()
	}

	return map[string]string{"listen_addresses": addresses, "hba_file": p.hbaFile}, nil
}

func (p *Postgres) removeHBA() error {
	if p.hbaFile == "" {
		return nil
	}

	name := p.hbaFile
	p.hbaFile = ""

	return os.Remove(name)
}

func (p *Postgres) ensureStarted() error {
	if p.started {
		return nil
	}

	params, err := p.startParameters()
	if err != nil {
		return fmt.Errorf("start embedded postgres: %w", err)
	}

	pg := embeddedpostgres.NewDatabase(
		embeddedpostgres.DefaultConfig().
			Port(uint32(p.port)). //nolint:gosec // port is a small in-range int
			Username(adminUser).
			Password(adminPassword).
			Database(adminDB).
			StartParameters(params),
	)
	if err := pg.Start(); err != nil {
		return fmt.Errorf("start embedded postgres: %w", errors.Join(err, p.removeHBA()))
	}

	p.pg = pg
	p.started = true

	return nil
}

func (p *Postgres) adminConn() (*sql.DB, error) {
	dsn := fmt.Sprintf("host=127.0.0.1 port=%d user=%s password=%s dbname=%s sslmode=disable",
		p.port, adminUser, adminPassword, adminDB)

	return sql.Open("postgres", dsn)
}

// errReservedRole is returned when a tenant master username collides with the
// engine's internal maintenance superuser.
var errReservedRole = errors.New("realengine: master username is reserved")

func ensureRole(ctx context.Context, db *sql.DB, role, password string) error {
	// Reject the engine's own maintenance superuser: silently honoring it would
	// report success while the caller's password never authenticates (the role
	// keeps the internal admin password). Fail loudly, matching how the MySQL
	// engine rejects "root".
	if strings.EqualFold(role, adminUser) {
		return fmt.Errorf("%q: %w", role, errReservedRole)
	}

	// Upsert the password on every provision, not just create: providers that
	// pin a fixed master username (e.g. Cloud SQL's "postgres") reuse one role
	// across instances on this shared server, so the role must adopt the
	// most-recently-provisioned instance's password, otherwise a second or a
	// re-created instance's credentials, which the API told the caller to use,
	// would silently fail to authenticate. (Concurrent instances that pin the
	// same username therefore share one password: last writer wins. Distinct
	// usernames, the common RDS/Azure case, are fully independent.)
	//
	// CREATE/ALTER ROLE cannot be parameterized; identifiers and the literal
	// password are quoted/escaped via lib/pq helpers, not user-formatted SQL.
	//nolint:gosec // G201: values are quoted via pq.QuoteLiteral/QuoteIdentifier
	stmt := fmt.Sprintf(
		`DO $$ BEGIN `+
			`IF EXISTS (SELECT FROM pg_roles WHERE rolname = %[1]s) `+
			`THEN ALTER ROLE %[2]s LOGIN SUPERUSER PASSWORD %[3]s; `+
			`ELSE CREATE ROLE %[2]s LOGIN SUPERUSER PASSWORD %[3]s; END IF; END $$;`,
		pq.QuoteLiteral(role), pq.QuoteIdentifier(role), pq.QuoteLiteral(password),
	)

	_, err := db.ExecContext(ctx, stmt)

	return err
}

func ensureDatabase(ctx context.Context, db *sql.DB, name, owner string) error {
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		return err
	}

	if exists {
		return nil
	}

	_, err := db.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(name)+" OWNER "+pq.QuoteIdentifier(owner))

	return err
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}

	return v
}

// staticEngineCheck asserts Postgres satisfies the config.DatabaseEngine
// contract at compile time.
var (
	_ config.DatabaseEngine = (*Postgres)(nil)
	_ config.EngineResetter = (*Postgres)(nil)
)
