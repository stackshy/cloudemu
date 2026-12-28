package postgres_test

import (
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/internal/rtest"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/postgres"
)

// TestPostgresUserStaysInTheDatabase: whoever has the password of an instance
// can work in its database but can't reach the files and programs of the
// machine, also not through roles that the user creates or grants.
func TestPostgresUserStaysInTheDatabase(t *testing.T) {
	for _, host := range []string{"", "0.0.0.0"} {
		t.Run("host="+host, func(t *testing.T) {
			eng := postgres.NewOn(host, rtest.FreePort(t))
			t.Cleanup(func() { _ = eng.Close() })

			res := provision(t, eng, config.ProvisionRequest{InstanceID: "db1", DBName: "app", Username: "admin", Password: "secret"})
			// A second provision, as a password change does, keeps the limits.
			provision(t, eng, config.ProvisionRequest{InstanceID: "db1", DBName: "app", Username: "admin", Password: "secret"})

			db := openDSN(t, dsnOf(res.Host, res.Port, "admin", "secret", "app"))
			defer db.Close()

			db.SetMaxOpenConns(1)

			for _, allowed := range []string{
				"CREATE TABLE lines (line text)",
				"CREATE SCHEMA sales",
				"CREATE EXTENSION pgcrypto",
				"CREATE EXTENSION pg_stat_statements",
				"SELECT query FROM pg_stat_statements",
				"CREATE EXTENSION moddatetime",
				"CREATE EXTENSION pg_prewarm",
				"SELECT pg_prewarm('lines')",
				"CREATE EXTENSION pgrowlocks",
				"SELECT * FROM pgrowlocks('lines')",
				"CREATE DATABASE other",
				"CREATE ROLE helper LOGIN CREATEROLE PASSWORD 'pw'",
				"GRANT ALL ON lines TO helper",
			} {
				if _, err := db.ExecContext(t.Context(), allowed); err != nil {
					t.Errorf("%s: %v", allowed, err)
				}
			}

			helper := openDSN(t, dsnOf(res.Host, res.Port, "helper", "pw", "app"))
			defer helper.Close()

			refused := []string{
				"COPY lines FROM PROGRAM 'id'",
				"COPY lines TO PROGRAM 'cat'",
				"COPY lines FROM '/etc/passwd'",
				"COPY lines TO '/tmp/cloudemu-never-written'",
				"SELECT pg_read_file('/etc/passwd')",
				"SELECT pg_ls_dir('/')",
				"SELECT lo_import('/etc/passwd')",
				"SELECT rolpassword FROM pg_authid",
				"CREATE ROLE boss SUPERUSER",
				"ALTER SYSTEM SET archive_command = 'id'",
				"SET ROLE cloudemu_superuser",
				"GRANT cloudemu_superuser TO CURRENT_USER",
				"ALTER ROLE cloudemu_superuser PASSWORD 'mine'",
				"ALTER ROLE CURRENT_USER SUPERUSER",
				"CREATE EXTENSION dblink",
				"CREATE EXTENSION postgres_fdw",
				"CREATE EXTENSION file_fdw",
				"CREATE PUBLICATION everything FOR ALL TABLES",
				"SET session_replication_role = replica",
			}
			for _, role := range []string{"pg_execute_server_program", "pg_read_server_files", "pg_write_server_files"} {
				refused = append(refused, "GRANT "+role+" TO CURRENT_USER", "CREATE ROLE sneaky IN ROLE "+role, "SET ROLE "+role)
			}

			for _, stmt := range refused {
				if _, err := db.ExecContext(t.Context(), stmt); err == nil {
					t.Errorf("admin may run %s", stmt)
				}

				if _, err := helper.ExecContext(t.Context(), stmt); err == nil {
					t.Errorf("a role that admin created may run %s", stmt)
				}
			}
		})
	}
}

// TestPostgresLoginFromElsewhere connects through the address this machine has
// in its network, which the server can't tell from another machine.
func TestPostgresLoginFromElsewhere(t *testing.T) {
	addr := networkAddress(t)
	eng := postgres.NewOn("0.0.0.0", rtest.FreePort(t))
	t.Cleanup(func() { _ = eng.Close() })

	res := provision(t, eng, config.ProvisionRequest{InstanceID: "open", Username: "admin", Password: "secret"})
	provision(t, eng, config.ProvisionRequest{InstanceID: "bare"})
	provision(t, eng, config.ProvisionRequest{InstanceID: "bare2", Username: "second"})

	const refused = "pg_hba.conf rejects connection"

	for _, tc := range []struct{ host, user, password, db, want string }{
		{addr, "admin", "secret", "open", ""},
		{addr, "admin", "wrong", "open", "password authentication failed"},
		{addr, "cloudemu", "cloudemu", "bare", refused},
		{addr, "second", "cloudemu", "bare2", refused},
		{addr, "cloudemu_superuser", "cloudemu_superuser", "postgres", refused},
		{"127.0.0.1", "cloudemu", "cloudemu", "bare", ""},
		{"127.0.0.1", "cloudemu_superuser", "cloudemu_superuser", "postgres", "password authentication failed"},
	} {
		checkLogin(t, dsnOf(tc.host, res.Port, tc.user, tc.password, tc.db), tc.want)
	}

	// With a password of its own, the user gets in from elsewhere.
	provision(t, eng, config.ProvisionRequest{InstanceID: "bare2", Username: "second", Password: "own"})
	checkLogin(t, dsnOf(addr, res.Port, "second", "own", "bare2"), "")
}

// TestPostgresSharedDatabase: an instance whose database is already there can
// create tables in it.
func TestPostgresSharedDatabase(t *testing.T) {
	eng := postgres.New(rtest.FreePort(t))
	t.Cleanup(func() { _ = eng.Close() })

	provision(t, eng, config.ProvisionRequest{InstanceID: "a", DBName: "app", Username: "first", Password: "pw"})

	for _, name := range []string{"app", "postgres"} {
		res := provision(t, eng, config.ProvisionRequest{InstanceID: "b", DBName: name, Username: "second", Password: "pw"})

		db := openDSN(t, dsnOf(res.Host, res.Port, "second", "pw", name))
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE mine (id int)"); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		_ = db.Close()
	}
}

func TestPostgresReservedUsers(t *testing.T) {
	eng := postgres.New(rtest.FreePort(t))
	t.Cleanup(func() { _ = eng.Close() })

	for _, user := range []string{"cloudemu_superuser", "CloudEmu_Local_Only", "pg_execute_server_program"} {
		if _, err := eng.Provision(t.Context(), config.ProvisionRequest{InstanceID: "a", Username: user, Password: "pw"}); err == nil {
			t.Errorf("an instance may have the user %s", user)
		}
	}
}

// TestPostgresPortInUse: the engine doesn't start when another server answers at
// the address that clients are told.
func TestPostgresPortInUse(t *testing.T) {
	addr := networkAddress(t)

	for _, tc := range []struct{ host, taken string }{
		{"", "127.0.0.1"},
		{"0.0.0.0", "127.0.0.1"},
		{addr, "127.0.0.1"},
		{addr, addr},
	} {
		other, err := net.Listen("tcp", net.JoinHostPort(tc.taken, "0"))
		if err != nil {
			t.Fatal(err)
		}

		eng := postgres.NewOn(tc.host, other.Addr().(*net.TCPAddr).Port)
		if _, err := eng.Provision(t.Context(), config.ProvisionRequest{InstanceID: "db1", Username: "admin", Password: "pw"}); err == nil {
			t.Errorf("listening on %q while another server has the port on %s", tc.host, tc.taken)
		}

		_ = eng.Close()
		_ = other.Close()
	}
}

func provision(t *testing.T, eng *postgres.Postgres, req config.ProvisionRequest) config.ProvisionResult {
	t.Helper()

	req.Engine = "postgres"

	res, err := eng.Provision(t.Context(), req)
	if err != nil {
		t.Fatalf("Provision %s: %v", req.InstanceID, err)
	}

	return res
}

func dsnOf(host string, port int, user, password, db string) string {
	return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", host, port, user, password, db)
}

// checkLogin expects a login to work, or to fail with want in the error.
func checkLogin(t *testing.T, dsn, want string) {
	t.Helper()

	db := openDSN(t, dsn)
	defer db.Close()

	switch err := db.PingContext(t.Context()); {
	case want == "" && err != nil:
		t.Errorf("%s: %v", dsn, err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Errorf("%s: error %v, want %q", dsn, err, want)
	}
}

func networkAddress(t *testing.T) string {
	t.Helper()

	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}

	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			return n.IP.String()
		}
	}

	t.Fatal("this test needs a network address, and this machine has none")

	return ""
}
