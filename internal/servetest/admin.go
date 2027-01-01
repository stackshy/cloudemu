//go:build unix

package servetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const adminPrefix = "/_cloudemu/"

// ErrStatus means an admin call answered with a status other than 200.
var ErrStatus = errors.New("servetest: unexpected status")

// Admin calls the /_cloudemu control plane over plain HTTP, as curl does. It
// reads the instance's listeners, token and client on every call, so it keeps
// working across restarts.
type Admin struct {
	inst *Instance
}

// Admin returns the control-plane client. It talks to the first listener of
// AWS, GCP, OCI and Azure that runs; reset and snapshot act on every provider
// whichever listener receives them.
func (i *Instance) Admin() *Admin {
	if i.adminBase() == "" {
		i.tb.Fatalf("servetest: no listener serves the admin API")
	}

	return &Admin{inst: i}
}

func (i *Instance) adminBase() string {
	for _, c := range []Cloud{AWS, GCP, OCI, Azure} {
		if u := i.URL[c]; u != "" {
			return u
		}
	}

	return ""
}

// Health returns the status and body of GET /_cloudemu/health.
func (a *Admin) Health(ctx context.Context) (status int, body []byte, err error) {
	return a.do(ctx, http.MethodGet, "health", nil)
}

// Reset clears every provider.
func (a *Admin) Reset(ctx context.Context) error {
	return a.post(ctx, "reset", nil)
}

// Export returns the whole-emulator snapshot.
func (a *Admin) Export(ctx context.Context) ([]byte, error) {
	code, body, err := a.do(ctx, http.MethodGet, "snapshot", nil)
	if err != nil {
		return nil, err
	}

	if code != http.StatusOK {
		return nil, statusError(http.MethodGet, "snapshot", code, body)
	}

	return body, nil
}

// Restore replaces the whole-emulator state with b and returns the answer as is.
func (a *Admin) Restore(ctx context.Context, b []byte) (status int, body []byte, err error) {
	return a.do(ctx, http.MethodPost, "snapshot", b)
}

// Save captures the live state as the named snapshot.
func (a *Admin) Save(ctx context.Context, name string) error {
	return a.post(ctx, "snapshot/"+url.PathEscape(name), nil)
}

// Rewind sets the live state back to the named snapshot.
func (a *Admin) Rewind(ctx context.Context, name string) error {
	return a.post(ctx, "snapshot/"+url.PathEscape(name)+"/rewind", nil)
}

// Seed posts a fixture: a string or []byte is sent as is, anything else as JSON.
func (a *Admin) Seed(ctx context.Context, fixture any) error {
	var body []byte

	switch f := fixture.(type) {
	case string:
		body = []byte(f)
	case []byte:
		body = f
	default:
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}

		body = b
	}

	return a.post(ctx, "seed", body)
}

// Fault is the body of POST /_cloudemu/inject: the calls to fail and the
// error they get. A nil Policy fails every call.
type Fault struct {
	Cloud     string       `json:"cloud,omitempty"`
	Service   string       `json:"service,omitempty"`
	Native    string       `json:"native,omitempty"`
	Operation string       `json:"operation,omitempty"`
	Code      string       `json:"code"`
	Message   string       `json:"message,omitempty"`
	Policy    *FaultPolicy `json:"policy,omitempty"`
}

// FaultPolicy says which calls of a Fault fail: "always", "nth", "countdown"
// (both with N) or "probabilistic" (with P).
type FaultPolicy struct {
	Type string  `json:"type"`
	N    int     `json:"n,omitempty"`
	P    float64 `json:"p,omitempty"`
}

// Scenario is the body of POST /_cloudemu/chaos. Durations are Go duration
// strings.
type Scenario struct {
	Scenario  string  `json:"scenario"`
	Cloud     string  `json:"cloud,omitempty"`
	Service   string  `json:"service,omitempty"`
	Native    string  `json:"native,omitempty"`
	Operation string  `json:"operation,omitempty"`
	Duration  string  `json:"duration"`
	Latency   string  `json:"latency,omitempty"`
	Rate      float64 `json:"rate,omitempty"`
	RPS       int     `json:"rps,omitempty"`
}

// Inject makes the provider calls f selects fail with its code.
func (a *Admin) Inject(ctx context.Context, f *Fault) error {
	_, err := a.fault(ctx, http.MethodPost, "inject", "", f)

	return err
}

// ClearInject removes the rules f selects, by its cloud, service, native and
// operation; an empty f removes them all.
func (a *Admin) ClearInject(ctx context.Context, f *Fault) error {
	q := url.Values{}

	for k, v := range map[string]string{"cloud": f.Cloud, "service": f.Service, "native": f.Native, "operation": f.Operation} {
		if v != "" {
			q.Set(k, v)
		}
	}

	_, err := a.fault(ctx, http.MethodDelete, "inject", "?"+q.Encode(), nil)

	return err
}

// Chaos starts a chaos scenario and returns its id.
func (a *Admin) Chaos(ctx context.Context, s *Scenario) (id string, err error) {
	b, err := a.fault(ctx, http.MethodPost, "chaos", "", s)
	if err != nil {
		return "", err
	}

	var out struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(b, &out); err != nil {
		return "", fmt.Errorf("chaos: %w: %s", err, b)
	}

	return out.ID, nil
}

// StopChaos stops the scenario Chaos returned id for.
func (a *Admin) StopChaos(ctx context.Context, id string) error {
	_, err := a.fault(ctx, http.MethodDelete, "chaos", "/"+url.PathEscape(id), nil)

	return err
}

// fault calls the inject or chaos endpoint. Its error names the endpoint and
// the status, such as "inject: 404 ...".
func (a *Admin) fault(ctx context.Context, method, endpoint, rest string, in any) ([]byte, error) {
	var body []byte

	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}

		body = b
	}

	code, b, err := a.do(ctx, method, endpoint+rest, body)
	if err != nil {
		return nil, err
	}

	if code != http.StatusOK {
		return nil, fmt.Errorf("%w: %s: %d %s", ErrStatus, endpoint, code, bytes.TrimSpace(b))
	}

	return b, nil
}

// post sends a POST that must answer 200.
func (a *Admin) post(ctx context.Context, endpoint string, body []byte) error {
	code, b, err := a.do(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return err
	}

	if code != http.StatusOK {
		return statusError(http.MethodPost, endpoint, code, b)
	}

	return nil
}

func (a *Admin) do(ctx context.Context, method, endpoint string, body []byte) (status int, respBody []byte, err error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, a.inst.adminBase()+adminPrefix+endpoint, rdr)
	if err != nil {
		return 0, nil, err
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	if a.inst.AdminToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.inst.AdminToken)
	}

	resp, err := a.inst.HTTPClient().Do(req)
	if err != nil {
		return 0, nil, err
	}

	defer resp.Body.Close()

	respBody, err = io.ReadAll(resp.Body)

	return resp.StatusCode, respBody, err
}

func statusError(method, endpoint string, code int, body []byte) error {
	return fmt.Errorf("%w: %s %s%s = %d: %s", ErrStatus, method, adminPrefix, endpoint, code, body)
}
