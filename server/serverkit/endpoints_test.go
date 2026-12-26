package serverkit

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestGuardServeListsEveryListener checks the servers buildServers makes with
// every listener on match the endpoints serve advertises, and that a listener
// without its own endpoint, or an endpoint without a listener, is refused.
func TestGuardServeListsEveryListener(t *testing.T) {
	app := newTestApp(t, Config{
		Providers:   []string{providerAWS, providerAzure, providerGCP, providerOCI},
		Host:        "127.0.0.1",
		Ports:       map[string]string{},
		K8sPort:     "0",
		GCPGRPCPort: "0",
		Out:         io.Discard,
	})

	servers, eps, err := app.buildServers()
	if err != nil {
		t.Fatal(err)
	}

	open := func(name string) listenerServer {
		return &httpServer{label: name, srv: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}}
	}

	for _, tc := range []struct {
		name    string
		servers []listenerServer
		want    string // "" when they match
	}{
		{"as built", servers, ""},
		{"a listener with no endpoint", append([]listenerServer{open("extra")}, servers...), `listener "extra"`},
		{"two listeners behind one endpoint", append([]listenerServer{open(providerAWS)}, servers...), `listener "aws"`},
		{"an endpoint with no listener", servers[1:], `endpoints ["aws"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := eps.matchServers(tc.servers)

			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}

				return
			}

			if !errors.Is(err, errUnlistedListener) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want errUnlistedListener naming %s", err, tc.want)
			}
		})
	}
}
