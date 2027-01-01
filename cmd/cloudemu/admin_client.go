//go:build unix

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// adminTokenFileName is where `cloudemu start` asks serve to write the admin
// token, next to endpoints.json in the run dir.
const adminTokenFileName = "admin-token"

// azureCertFileName is where `cloudemu start` asks serve to write the
// certificate of the Azure listener, so the verbs can reach the control plane
// over HTTPS when no plain-HTTP listener runs.
const azureCertFileName = "azure-cert.pem"

// adminTokenEnv overrides the token file, e.g. for a server started by hand
// with --admin-token.
const adminTokenEnv = "CLOUDEMU_ADMIN_TOKEN" //nolint:gosec // G101 false positive: an env var name, not a credential

var errAdminUnauthorized = errors.New("the server requires the admin token (it runs with --enforce-auth): " +
	"set CLOUDEMU_ADMIN_TOKEN, or start it with `cloudemu start` so the token is written to the run dir")

func adminTokenPath(dir string) string { return filepath.Join(dir, adminTokenFileName) }
func azureCertPath(dir string) string  { return filepath.Join(dir, azureCertFileName) }

// adminAPI is a running daemon's control plane: the base URL of a listener
// that serves it, the client for that listener and the admin token to send
// ("" when there is none, i.e. auth is off).
type adminAPI struct {
	base   string
	client *http.Client
	token  string
}

// newAdminAPI resolves the daemon's control plane from the run dir. The token
// comes from CLOUDEMU_ADMIN_TOKEN, else the run dir's admin-token file.
func newAdminAPI(dir string) (adminAPI, error) {
	base, client, err := adminEndpoint(dir)
	if err != nil {
		return adminAPI{}, err
	}

	return adminAPI{base: base, client: client, token: adminToken(dir)}, nil
}

func adminToken(dir string) string {
	if t := strings.TrimSpace(os.Getenv(adminTokenEnv)); t != "" {
		return t
	}

	b, err := os.ReadFile(adminTokenPath(dir))
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(b))
}

// adminEndpoint reads the daemon's endpoints file and returns a listener that
// serves the control plane, with the client to call it: a plain-HTTP one
// (AWS, GCP or OCI), else the Azure HTTPS one, trusting the certificate serve
// wrote to the run dir. Every cloud listener serves /_cloudemu.
func adminEndpoint(dir string) (string, *http.Client, error) {
	eps, err := readEndpoints(endpointsPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, errSnapDaemonDown
	}

	if err != nil {
		return "", nil, err
	}

	// Azure and Kubernetes are HTTPS, so this picks aws, gcp, then oci.
	for _, k := range endpointOrder() {
		if ep := eps[k]; strings.HasPrefix(ep, "http://") {
			return strings.TrimRight(ep, "/"), http.DefaultClient, nil
		}
	}

	if ep := eps[provAzure]; strings.HasPrefix(ep, "https://") {
		if client, ok := trustingClient(azureCertPath(dir)); ok {
			return strings.TrimRight(ep, "/"), client, nil
		}
	}

	return "", nil, errSnapNoEndpoint
}

// trustingClient is an HTTPS client that trusts only the PEM certificates in
// path, or false when path holds none.
func trustingClient(path string) (*http.Client, bool) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, false
	}

	transport := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // the standard library's own type
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}

	return &http.Client{Transport: transport}, true
}

// do calls /_cloudemu/<path> with the admin token and returns the status and
// body. A 401 (missing or wrong token) and a 501 (control plane off) map to
// clear errors here so every subcommand reports them the same way.
func (a adminAPI) do(method, path string, body io.Reader, contentType string) (status int, respBody []byte, err error) {
	err = a.stream(snapHTTPTimeout, method, path, body, contentType, func(resp *http.Response) error {
		status = resp.StatusCode
		respBody, _ = io.ReadAll(resp.Body)

		return nil
	})

	return status, respBody, err
}

// stream is do for a body and an answer of any size. answer reads the latter,
// unless it is a 401 or 501. The whole call may take limit.
func (a adminAPI) stream(
	limit time.Duration, method, path string, body io.Reader, contentType string, answer func(*http.Response) error,
) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()

	if body == nil {
		body = http.NoBody
	}

	req, err := http.NewRequestWithContext(ctx, method, a.base+"/_cloudemu/"+path, body)
	if err != nil {
		return err
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", errSnapDaemonDown, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errAdminUnauthorized
	case http.StatusNotImplemented:
		return errSnapAdminOff
	default:
		return answer(resp)
	}
}
