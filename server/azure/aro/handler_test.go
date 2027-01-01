package aro_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	aroprovider "github.com/stackshy/cloudemu/v2/providers/azure/aro"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	aroserver "github.com/stackshy/cloudemu/v2/server/azure/aro"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

// TestAROHandler_ARMLifecycle drives the ARO control plane over the real ARM
// JSON wire: PUT create -> GET -> listAdminCredentials (whose kubeconfig reaches
// a live OpenShift data plane) -> DELETE.
func TestAROHandler_ARMLifecycle(t *testing.T) {
	// Data plane.
	api := kubernetes.NewAPIServer()
	dp := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(dp.Close)
	api.SetBaseURL(dp.URL)

	// ARO ARM control plane.
	mock := aroprovider.New(config.NewOptions())
	mock.SetK8sAPI(api)
	arm := httptest.NewServer(aroserver.New(mock))
	t.Cleanup(arm.Close)

	const clusterPath = "/subscriptions/sub-1/resourceGroups/rg-1/providers/" +
		"Microsoft.RedHatOpenShift/openShiftClusters/ocp1"
	base := arm.URL + clusterPath + "?api-version=2023-09-04"

	// PUT — create.
	putBody := `{"location":"eastus","properties":{"clusterProfile":{"version":"4.16.0"}}}`
	put := do(t, http.MethodPut, base, putBody)

	// ARM PUT of a new resource is 201 Created; the same PUT again is an update, 200.
	if put.status != http.StatusCreated {
		t.Fatalf("PUT create: status %d, want 201\n%s", put.status, put.body)
	}

	if again := do(t, http.MethodPut, base, putBody); again.status != http.StatusOK {
		t.Fatalf("PUT update: status %d, want 200\n%s", again.status, again.body)
	}

	var cluster struct {
		Type       string `json:"type"`
		Properties struct {
			ProvisioningState string `json:"provisioningState"`
			ClusterProfile    struct {
				Version string `json:"version"`
			} `json:"clusterProfile"`
		} `json:"properties"`
	}

	if err := json.Unmarshal([]byte(put.body), &cluster); err != nil {
		t.Fatalf("decode PUT response: %v\n%s", err, put.body)
	}

	if cluster.Properties.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState: got %q, want Succeeded", cluster.Properties.ProvisioningState)
	}

	if cluster.Type != "Microsoft.RedHatOpenShift/openShiftClusters" {
		t.Errorf("type: got %q", cluster.Type)
	}

	// GET.
	if g := do(t, http.MethodGet, base, ""); g.status != http.StatusOK {
		t.Fatalf("GET: status %d, want 200\n%s", g.status, g.body)
	}

	// listAdminCredentials -> kubeconfig -> reach the OpenShift data plane.
	cred := do(t, http.MethodPost, arm.URL+clusterPath+"/listAdminCredentials?api-version=2023-09-04", "")
	if cred.status != http.StatusOK {
		t.Fatalf("listAdminCredentials: status %d, want 200\n%s", cred.status, cred.body)
	}

	var creds struct {
		Kubeconfig []byte `json:"kubeconfig"`
	}

	if err := json.Unmarshal([]byte(cred.body), &creds); err != nil {
		t.Fatalf("decode credentials: %v", err)
	}

	server := serverURL(t, creds.Kubeconfig)

	cv, err := http.Get(server + "/apis/config.openshift.io/v1/clusterversions/version") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET clusterversion via ARO kubeconfig: %v", err)
	}

	cv.Body.Close()

	if cv.StatusCode != http.StatusOK {
		t.Fatalf("clusterversion via ARO kubeconfig: status %d, want 200", cv.StatusCode)
	}

	// DELETE.
	if d := do(t, http.MethodDelete, base, ""); d.status != http.StatusNoContent {
		t.Fatalf("DELETE: status %d, want 204\n%s", d.status, d.body)
	}

	// ARM DELETE is idempotent: a cluster that is already gone is 204 too.
	if d := do(t, http.MethodDelete, base, ""); d.status != http.StatusNoContent {
		t.Fatalf("DELETE missing: status %d, want 204\n%s", d.status, d.body)
	}

	if g := do(t, http.MethodGet, base, ""); g.status == http.StatusOK {
		t.Error("GET after delete returned 200, want error")
	}
}

type resp struct {
	status int
	body   string
}

func do(t *testing.T, method, url, body string) resp {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = bytes.NewReader([]byte(body))
	}

	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}

	defer r.Body.Close()

	b, _ := io.ReadAll(r.Body)

	return resp{status: r.StatusCode, body: string(b)}
}

func serverURL(t *testing.T, kubeconfig []byte) string {
	t.Helper()

	for _, line := range strings.Split(string(kubeconfig), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "server:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "server:"))
		}
	}

	t.Fatalf("no server URL in kubeconfig:\n%s", kubeconfig)

	return ""
}

// TestAROHandler_PatchAndImmutableLocation: PATCH updates tags, a PATCH or PUT
// that changes the version or moves the location is refused with 400
// PropertyChangeNotAllowed (the ARO RP update policy), and the resource names
// in the URL are case-insensitive.
func TestAROHandler_PatchAndImmutableLocation(t *testing.T) {
	arm := httptest.NewServer(aroserver.New(aroprovider.New(config.NewOptions())))
	t.Cleanup(arm.Close)

	const path = "/subscriptions/sub-1/resourceGroups/rg-1/providers/" +
		"Microsoft.RedHatOpenShift/openShiftClusters/ocp1?api-version=2023-09-04"

	if r := do(t, http.MethodPut, arm.URL+path,
		`{"location":"eastus","tags":{"env":"dev"},"properties":{"clusterProfile":{"version":"4.14.16"},`+
			`"apiserverProfile":{"visibility":"Private"}}}`); r.status != http.StatusCreated {
		t.Fatalf("PUT create: status %d, want 201\n%s", r.status, r.body)
	}

	patch := do(t, http.MethodPatch, arm.URL+path,
		`{"tags":{"env":"prod"},"properties":{"clusterProfile":{"version":"4.14.16"}}}`)
	if patch.status != http.StatusOK {
		t.Fatalf("PATCH: status %d, want 200\n%s", patch.status, patch.body)
	}

	for _, want := range []string{`"env":"prod"`, `"version":"4.14.16"`, `"location":"eastus"`, `"visibility":"Private"`} {
		if !strings.Contains(patch.body, want) {
			t.Errorf("PATCH response lacks %s\n%s", want, patch.body)
		}
	}

	for _, c := range []struct{ method, body, property string }{
		{http.MethodPatch, `{"properties":{"clusterProfile":{"version":"4.12.1"}}}`, "properties.clusterProfile.version"},
		{http.MethodPut, `{"location":"eastus","properties":{"clusterProfile":{"version":"4.16.0"}}}`, "properties.clusterProfile.version"},
		{http.MethodPut, `{"location":"westus"}`, "location"},
		{http.MethodPatch, `{"properties":{"apiserverProfile":{"visibility":"Public"}}}`, "properties.apiserverProfile.visibility"},
	} {
		r := do(t, c.method, arm.URL+path, c.body)
		if r.status != http.StatusBadRequest || !strings.Contains(r.body, `"PropertyChangeNotAllowed"`) ||
			!strings.Contains(r.body, "'"+c.property+"'") {
			t.Errorf("%s %s: status %d body %s, want 400 PropertyChangeNotAllowed on %s", c.method, c.body, r.status, r.body, c.property)
		}
	}

	if r := do(t, http.MethodGet, arm.URL+path, ""); !strings.Contains(r.body, `"version":"4.14.16"`) {
		t.Errorf("version changed after refused requests:\n%s", r.body)
	}

	if r := do(t, http.MethodPatch, strings.Replace(arm.URL+path, "ocp1", "missing", 1), `{}`); r.status != http.StatusNotFound {
		t.Errorf("PATCH missing cluster: status %d, want 404", r.status)
	}

	upper := strings.Replace(strings.Replace(arm.URL+path, "rg-1", "RG-1", 1), "ocp1", "OCP1", 1)
	if r := do(t, http.MethodGet, upper, ""); r.status != http.StatusOK {
		t.Errorf("GET with upper-case names: status %d, want 200\n%s", r.status, r.body)
	}
}

// az aro get-versions lists the OpenShift versions available in a location.
func TestAROHandler_ListVersions(t *testing.T) {
	mock := aroprovider.New(config.NewOptions())
	arm := httptest.NewServer(aroserver.New(mock))
	t.Cleanup(arm.Close)

	resp, err := http.Get(arm.URL + "/subscriptions/sub-1/providers/Microsoft.RedHatOpenShift" +
		"/locations/eastus/openShiftVersions?api-version=2023-11-22")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, body)
	}

	var got struct {
		Value []struct {
			Version string `json:"version"`
		} `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if len(got.Value) == 0 || got.Value[0].Version == "" {
		t.Fatalf("versions = %+v, want a non-empty list", got.Value)
	}
}
