//go:build unix

package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/server/serverkit"
)

// startEnforceAuthServer runs an in-process --enforce-auth server wired like
// `cloudemu start` does it: endpoints and admin token land in dir.
func startEnforceAuthServer(t *testing.T, dir string) {
	t.Helper()

	app, err := serverkit.New(&serverkit.Config{
		Providers:      []string{"aws"},
		Host:           "127.0.0.1",
		Ports:          map[string]string{"aws": servetest.Port(t)},
		Admin:          true,
		EnforceAuth:    true,
		AdminTokenFile: adminTokenPath(dir),
		EndpointsFile:  endpointsPath(dir),
		Quiet:          true,
		Out:            io.Discard,
	})
	if err != nil {
		t.Fatalf("serverkit.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- app.Serve(ctx) }()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	if _, err := waitForEndpoints(endpointsPath(dir), 10*time.Second, nil); err != nil {
		t.Fatalf("server not ready: %v", err)
	}
}

// TestCLIAdminCommandsUnderEnforceAuth drives snapshot save/load and cost
// against an --enforce-auth server: they work with the run-dir token or
// CLOUDEMU_ADMIN_TOKEN, and fail with a clear error without one.
func TestCLIAdminCommandsUnderEnforceAuth(t *testing.T) {
	t.Setenv(adminTokenEnv, "")

	dir := t.TempDir()
	startEnforceAuthServer(t, dir)

	if err := snapshotSave(dir, "s1", false); err != nil {
		t.Fatalf("snapshot save with the run-dir token: %v", err)
	}

	if err := snapshotLoad(dir, "s1"); err != nil {
		t.Fatalf("snapshot load with the run-dir token: %v", err)
	}

	if err := runCost([]string{"--home", dir, "--json"}); err != nil {
		t.Fatalf("cost with the run-dir token: %v", err)
	}

	token := adminToken(dir)
	if token == "" {
		t.Fatal("serve did not write the admin token to the run dir")
	}

	if err := os.Remove(adminTokenPath(dir)); err != nil {
		t.Fatal(err)
	}

	if err := snapshotSave(dir, "s2", false); !errors.Is(err, errAdminUnauthorized) {
		t.Fatalf("snapshot save without a token = %v, want errAdminUnauthorized", err)
	}

	if err := runCost([]string{"--home", dir}); !errors.Is(err, errAdminUnauthorized) {
		t.Fatalf("cost without a token = %v, want errAdminUnauthorized", err)
	}

	t.Setenv(adminTokenEnv, "wrong")

	if err := snapshotLoad(dir, "s1"); !errors.Is(err, errAdminUnauthorized) {
		t.Fatalf("snapshot load with a wrong token = %v, want errAdminUnauthorized", err)
	}

	t.Setenv(adminTokenEnv, token)

	if err := snapshotSave(dir, "s2", false); err != nil {
		t.Fatalf("snapshot save with CLOUDEMU_ADMIN_TOKEN: %v", err)
	}
}

// TestAdminEndpointOnEveryListener: the snapshot verbs reach the control
// plane on whichever listener the daemon runs: a plain-HTTP one (AWS, GCP or
// OCI), else the Azure HTTPS one, trusting the certificate serve wrote to the
// run dir. Without that certificate there is no endpoint to use.
func TestAdminEndpointOnEveryListener(t *testing.T) {
	t.Setenv(adminTokenEnv, "")

	bundle, err := persisttest.Bundle(t.Context(), &persist.Capture{})
	if err != nil {
		t.Fatal(err)
	}

	control := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/_cloudemu/snapshot":
			http.NotFound(w, r)
		case r.Method == http.MethodGet:
			_, _ = w.Write(bundle)
		default:
			_, _ = w.Write([]byte(`{"status":"restored"}`))
		}
	})

	plain := httptest.NewServer(control)
	t.Cleanup(plain.Close)

	secure := httptest.NewTLSServer(control)
	t.Cleanup(secure.Close)

	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw})

	for name, c := range map[string]struct {
		endpoints map[string]string
		cert      []byte
		want      error
	}{
		"oci only":                         {map[string]string{"oci": plain.URL}, nil, nil},
		"azure only, with its certificate": {map[string]string{"azure": secure.URL}, cert, nil},
		"azure only, no certificate":       {map[string]string{"azure": secure.URL}, nil, errSnapNoEndpoint},
		"kubernetes only":                  {map[string]string{"kubernetes": secure.URL}, cert, errSnapNoEndpoint},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()

			b, err := json.Marshal(c.endpoints)
			if err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(endpointsPath(dir), b, 0o600); err != nil {
				t.Fatal(err)
			}

			if c.cert != nil {
				if err := os.WriteFile(filepath.Join(dir, "azure-cert.pem"), c.cert, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if err := snapshotSave(dir, "s1", false); !errors.Is(err, c.want) {
				t.Fatalf("snapshot save = %v, want %v", err, c.want)
			}

			if c.want != nil {
				return
			}

			if err := snapshotLoad(dir, "s1"); err != nil {
				t.Fatalf("snapshot load: %v", err)
			}
		})
	}
}
