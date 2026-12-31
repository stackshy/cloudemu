package serverkit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/stackshy/cloudemu/v2/config"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/pricing"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// allClouds are the clouds serve can run.
var allClouds = []string{providerAWS, providerAzure, providerGCP, providerOCI}

func newAllCloudsApp(t *testing.T, cfg Config) *App {
	t.Helper()

	cfg.Providers = allClouds
	cfg.Host = "127.0.0.1"
	cfg.Ports = map[string]string{}
	cfg.Admin = true
	cfg.TickInterval = time.Second

	for _, p := range allClouds {
		cfg.Ports[p] = "0"
	}

	return newTestApp(t, cfg)
}

// TestBackendCapabilitiesPerCloud pins which capabilities each backend has.
// A new cloud declares its row here, and says so when it leaves one out.
func TestBackendCapabilitiesPerCloud(t *testing.T) {
	type caps struct{ topology, inventory, ticks, closer, seed bool }

	want := map[string]caps{
		providerAWS:   {topology: true, inventory: true, ticks: true, closer: true, seed: true},
		providerAzure: {topology: true, inventory: true, ticks: true, closer: true, seed: true},
		providerGCP:   {topology: true, inventory: true, ticks: true, closer: true, seed: true},
		providerOCI:   {topology: true, inventory: true, ticks: true, closer: true, seed: true},
		backendK8s:    {ticks: true},
	}

	diskSKU := map[string]string{providerAWS: "gp3", providerAzure: "Premium_LRS", providerGCP: "pd-ssd"}

	app := newAllCloudsApp(t, Config{K8sPort: "0"})
	seen := map[string]bool{}

	for _, b := range app.currentBackends() {
		seen[b.Name] = true

		got := caps{
			topology: b.Topology != nil, inventory: b.Inventory != nil, ticks: len(b.Ticks) > 0,
			closer: b.Closer != nil, seed: b.Seed != nil,
		}
		if w, ok := want[b.Name]; !ok || got != w {
			t.Errorf("%s capabilities = %+v, want %+v (declared: %v)", b.Name, got, w, ok)
		}

		// A backend with an inventory needs a price table, or cost reads 0.
		if b.Inventory != nil {
			for _, r := range []*resourcediscovery.Resource{
				{Service: "storage", Type: "Bucket", StoredBytes: map[string]int64{"": 1 << 30}},
				{Service: "compute", Type: "Volume", SKU: diskSKU[b.Name], Properties: map[string]any{"diskSizeGB": 1}},
				{Service: "loadbalancer", Type: "LoadBalancer"},
			} {
				r.Provider = b.Name
				if pricing.MonthlyResource(r) <= 0 {
					t.Errorf("services/pricing has no %s/%s price for %s", r.Service, r.Type, b.Name)
				}
			}
		}

		if b.Handler == nil {
			t.Errorf("%s has no handler", b.Name)
		}

		for i, src := range b.Ticks {
			// No OCI service does time-driven work yet.
			if src.Interval <= 0 || (len(src.List()) == 0 && b.Name != providerOCI) {
				t.Errorf("%s tick source %d: interval %v, %d tickables", b.Name, i, src.Interval, len(src.List()))
			}
		}
	}

	for name := range want {
		if !seen[name] {
			t.Errorf("%s did not run", name)
		}
	}
}

// TestK8sTicksIndependent: a tick interval of 0 stops the services' ticks and
// leaves the Kubernetes one, which advances a Pod on the fake clock and
// follows a reset to the new data plane.
func TestK8sTicksIndependent(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	app := newTestApp(t, Config{
		Providers: []string{providerAWS}, Host: "127.0.0.1", Ports: map[string]string{providerAWS: "0"},
		K8sPort: "0", K8sProgression: true, BaseOptions: []config.Option{config.WithClock(clock)},
	})

	if n := len(app.ticker.entries); n != 1 {
		t.Fatalf("entries = %d, want only the Kubernetes one", n)
	}

	entry := app.ticker.entries[0]
	if entry.Interval != defaultK8sProgressionInterval {
		t.Fatalf("interval = %v, want %v", entry.Interval, defaultK8sProgressionInterval)
	}

	for _, round := range []string{"first set", "after a reset"} {
		// The data plane has a clock of its own.
		app.k8s.SetClock(clock)

		uid, _ := seedK8sCluster(t, app)
		pods := "/k8s/" + uid + "/api/v1/namespaces/default/pods"

		k8sCall(t, app, http.MethodPost, pods,
			`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"ticked"},"spec":{"containers":[{"name":"app","image":"nginx"}]}}`)

		if got := podPhase(t, app, pods+"/ticked"); got != corev1.PodPending {
			t.Fatalf("%s: a new pod is %s, want Pending", round, got)
		}

		for range 5 {
			clock.Advance(time.Minute)
			app.ticker.runOnce(t.Context(), entry.List)
		}

		if got := podPhase(t, app, pods+"/ticked"); got != corev1.PodRunning {
			t.Fatalf("%s: the ticked pod is %s, want Running", round, got)
		}

		if _, err := app.Rebuild(); err != nil {
			t.Fatal(err)
		}
	}
}

func k8sCall(t *testing.T, app *App, method, path, body string) []byte {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	app.k8sBackend.ServeHTTP(rec, req)

	if rec.Code >= http.StatusBadRequest {
		t.Fatalf("%s %s = %d: %s", method, path, rec.Code, rec.Body)
	}

	return rec.Body.Bytes()
}

func podPhase(t *testing.T, app *App, path string) corev1.PodPhase {
	t.Helper()

	var pod corev1.Pod
	if err := json.Unmarshal(k8sCall(t, app, http.MethodGet, path, ""), &pod); err != nil {
		t.Fatal(err)
	}

	return pod.Status.Phase
}

// netGet calls a net endpoint of app and returns the status and body.
func netGet(app *App, endpoint string, query url.Values) (int, string) {
	rec := httptest.NewRecorder()
	app.extraHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_cloudemu/"+endpoint+"?"+query.Encode(), nil))

	return rec.Code, rec.Body.String()
}

// launchIn runs one instance in the backend called name and returns its id.
func launchIn(t *testing.T, app *App, name string) string {
	t.Helper()

	run, err := app.backend(name).Seed.Compute.RunInstances(t.Context(), computedriver.InstanceConfig{ImageID: "img-1"}, 1)
	if err != nil {
		t.Fatalf("launch in %s: %v", name, err)
	}

	return run[0].ID
}

// TestNetInfersProvider: the ids pick the backend that answers.
func TestNetInfersProvider(t *testing.T) {
	app := newAllCloudsApp(t, Config{})

	awsID, azureID, gcpID := launchIn(t, app, providerAWS), launchIn(t, app, providerAzure), launchIn(t, app, providerGCP)

	cases := []struct {
		name, endpoint, from, to, provider string
		status                             int
		body                               string
	}{
		{"aws", netCanConnectPath, awsID, awsID, "", http.StatusOK, `"Allowed"`},
		{"azure", netCanConnectPath, azureID, azureID, "", http.StatusOK, `"Allowed"`},
		{"gcp", netCanConnectPath, gcpID, gcpID, providerGCP, http.StatusOK, `"Allowed"`},
		{"unknown id", netCanConnectPath, awsID, "i-nope", "", http.StatusNotFound, `"instance i-nope not found in any running provider"`},
		{"two clouds", netCanConnectPath, awsID, gcpID, "", http.StatusBadRequest, "belong to different providers"},
		{"wrong provider", netCanConnectPath, awsID, awsID, providerGCP, http.StatusNotFound, awsID},
		{"provider not running", netCanConnectPath, awsID, awsID, "ibm", http.StatusNotFound, "provider ibm is not running"},
		{"trace unknown", netTracePath, "i-nope", "10.0.0.1", "", http.StatusNotFound, `"instance i-nope not found`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := url.Values{"from": {tc.from}, "to": {tc.to}}
			if tc.provider != "" {
				q.Set("provider", tc.provider)
			}

			status, body := netGet(app, tc.endpoint, q)
			if status != tc.status || !strings.Contains(strings.ToLower(body), strings.ToLower(tc.body)) {
				t.Fatalf("got %d %s, want %d with %s", status, body, tc.status, tc.body)
			}
		})
	}
}

// TestNetAmbiguousID: two backends that hold the id need the provider.
func TestNetAmbiguousID(t *testing.T) {
	app := newAllCloudsApp(t, Config{})
	id := launchIn(t, app, providerAWS)

	twin := *app.backend(providerAWS)
	twin.Name = "twin"
	backends := append(slices.Clone(app.currentBackends()), &twin)

	for query, want := range map[string]int{"": http.StatusBadRequest, "&provider=twin": http.StatusOK} {
		rec := httptest.NewRecorder()
		serveCanConnect(rec, httptest.NewRequest(http.MethodGet, "/?from="+id+"&to="+id+query, nil), backends)

		if rec.Code != want {
			t.Errorf("query %q = %d %s, want %d", query, rec.Code, rec.Body, want)
		}
	}
}

// TestNetErrorsHaveNoInternalPrefix: a stopped instance is refused in the
// words of the error, without its code.
func TestNetErrorsHaveNoInternalPrefix(t *testing.T) {
	app := newAllCloudsApp(t, Config{})
	id := launchIn(t, app, providerAWS)

	if err := app.backend(providerAWS).Seed.Compute.StopInstances(t.Context(), []string{id}); err != nil {
		t.Fatal(err)
	}

	status, body := netGet(app, netCanConnectPath, url.Values{"from": {id}, "to": {id}})
	if status != http.StatusBadRequest || !strings.Contains(body, `{"error":"instance `+id+` is not running`) {
		t.Fatalf("got %d %s", status, body)
	}
}

// TestBackendRebuildWhileInUse resets while net, cost and tick reads run.
func TestBackendRebuildWhileInUse(t *testing.T) {
	const rounds = 5

	app := newAllCloudsApp(t, Config{K8sPort: "0"})

	var wg sync.WaitGroup

	for _, read := range []func(){
		func() { netGet(app, netCanConnectPath, url.Values{"from": {"i-a"}, "to": {"i-b"}}) },
		func() { netGet(app, "cost", nil) },
		func() {
			for _, e := range app.ticker.entries {
				app.ticker.runOnce(t.Context(), e.List)
			}
		},
	} {
		wg.Go(func() {
			for range rounds * rounds {
				read()
			}
		})
	}

	for range rounds {
		if _, err := app.Rebuild(); err != nil {
			t.Error(err)
		}
	}

	wg.Wait()
}
