package ocm_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	ocmprovider "github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/services/kubernetes"
)

// TestOCMHandler_RosaLifecycle drives the OCM REST API the way `rosa` does:
// login token -> create cluster -> describe -> list -> credentials (whose
// kubeconfig reaches a live OpenShift data plane) -> delete.
func TestOCMHandler_RosaLifecycle(t *testing.T) {
	api := kubernetes.NewAPIServer()
	dp := httptest.NewServer(api)
	t.Cleanup(dp.Close)
	api.SetBaseURL(dp.URL)

	mock := ocmprovider.New(config.NewOptions())
	mock.SetK8sAPI(api)
	ocm := httptest.NewServer(ocmserver.New(mock))
	t.Cleanup(ocm.Close)

	// rosa login -> SSO token.
	tok := do(t, http.MethodPost,
		ocm.URL+"/auth/realms/redhat-external/protocol/openid-connect/token", "grant_type=client_credentials")
	if tok.status != http.StatusOK {
		t.Fatalf("token: status %d, want 200\n%s", tok.status, tok.body)
	}

	var token struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}

	mustJSON(t, tok.body, &token)

	if token.AccessToken == "" || token.TokenType != "Bearer" {
		t.Fatalf("bad token response: %s", tok.body)
	}

	// rosa create cluster.
	create := do(t, http.MethodPost, ocm.URL+"/api/clusters_mgmt/v1/clusters",
		`{"name":"rosa1","region":{"id":"us-east-1"},"cloud_provider":{"id":"aws"},"product":{"id":"rosa"}}`)
	if create.status != http.StatusCreated {
		t.Fatalf("create: status %d, want 201\n%s", create.status, create.body)
	}

	var cluster struct {
		Kind  string `json:"kind"`
		ID    string `json:"id"`
		State string `json:"state"`
		API   struct {
			URL string `json:"url"`
		} `json:"api"`
	}

	mustJSON(t, create.body, &cluster)

	if cluster.Kind != "Cluster" || cluster.State != "ready" || cluster.ID == "" {
		t.Fatalf("unexpected cluster: %s", create.body)
	}

	clusterURL := ocm.URL + "/api/clusters_mgmt/v1/clusters/" + cluster.ID

	// rosa describe.
	if g := do(t, http.MethodGet, clusterURL, ""); g.status != http.StatusOK {
		t.Fatalf("describe: status %d, want 200\n%s", g.status, g.body)
	}

	// rosa list.
	list := do(t, http.MethodGet, ocm.URL+"/api/clusters_mgmt/v1/clusters", "")

	var cl struct {
		Kind  string `json:"kind"`
		Total int    `json:"total"`
	}

	mustJSON(t, list.body, &cl)

	if cl.Kind != "ClusterList" || cl.Total != 1 {
		t.Fatalf("list: kind=%q total=%d, want ClusterList/1", cl.Kind, cl.Total)
	}

	// credentials -> kubeconfig -> reach the OpenShift data plane.
	cred := do(t, http.MethodGet, clusterURL+"/credentials", "")
	if cred.status != http.StatusOK {
		t.Fatalf("credentials: status %d, want 200\n%s", cred.status, cred.body)
	}

	var creds struct {
		Kubeconfig string `json:"kubeconfig"`
	}

	mustJSON(t, cred.body, &creds)

	server := serverURL(t, []byte(creds.Kubeconfig))

	cv, err := http.Get(server + "/apis/config.openshift.io/v1/clusterversions/version") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET clusterversion via rosa kubeconfig: %v", err)
	}

	cv.Body.Close()

	if cv.StatusCode != http.StatusOK {
		t.Fatalf("clusterversion via rosa kubeconfig: status %d, want 200", cv.StatusCode)
	}

	// rosa delete.
	if d := do(t, http.MethodDelete, clusterURL, ""); d.status != http.StatusNoContent {
		t.Fatalf("delete: status %d, want 204\n%s", d.status, d.body)
	}

	g := do(t, http.MethodGet, clusterURL, "")
	if g.status != http.StatusNotFound {
		t.Fatalf("get after delete: status %d, want 404", g.status)
	}

	// The mapped not-found error uses OCM's numeric envelope, as real OCM does.
	var oerr struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
		Href string `json:"href"`
		Code string `json:"code"`
	}

	mustJSON(t, g.body, &oerr)

	if oerr.Kind != "Error" || oerr.ID != "404" || oerr.Code != "CLUSTERS-MGMT-404" ||
		oerr.Href != "/api/clusters_mgmt/v1/errors/404" {
		t.Errorf("not-found envelope: %s, want id 404, code CLUSTERS-MGMT-404, href .../errors/404", g.body)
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

func mustJSON(t *testing.T, body string, v any) {
	t.Helper()

	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("decode %T: %v\n%s", v, err, body)
	}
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

// searchTotals lists clusters with the given raw query and returns the OCM list
// envelope's total plus the item names, so a search test reads like rosa's call.
func searchTotals(t *testing.T, base, query string) (int, []string) {
	t.Helper()

	r := do(t, http.MethodGet, base+"/api/clusters_mgmt/v1/clusters?"+query, "")
	if r.status != http.StatusOK {
		t.Fatalf("list ?%s: status %d, want 200\n%s", query, r.status, r.body)
	}

	var list struct {
		Total int `json:"total"`
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}

	mustJSON(t, r.body, &list)

	names := make([]string, 0, len(list.Items))
	for _, it := range list.Items {
		names = append(names, it.Name)
	}

	return list.Total, names
}

// TestOCMHandler_ClusterSearchAndPaging drives the list call the way rosa's
// GetCluster does: search = product.id = 'rosa' AND (id = 'K' OR name = 'K' OR
// external_id = 'K'), page=1, size=1, then switches on total. A typo must give
// total 0 (not every cluster), and a real key must give total 1 even when other
// clusters exist.
func TestOCMHandler_ClusterSearchAndPaging(t *testing.T) {
	mock := ocmprovider.New(config.NewOptions())
	srv := httptest.NewServer(ocmserver.New(mock))
	t.Cleanup(srv.Close)

	ids := map[string]string{}

	for _, name := range []string{"alpha", "beta", "gamma"} {
		r := do(t, http.MethodPost, srv.URL+"/api/clusters_mgmt/v1/clusters", `{"name":"`+name+`","region":{"id":"us-east-1"}}`)
		if r.status != http.StatusCreated {
			t.Fatalf("create %s: status %d\n%s", name, r.status, r.body)
		}

		var c struct {
			ID string `json:"id"`
		}

		mustJSON(t, r.body, &c)
		ids[name] = c.ID
	}

	rosaLookup := func(key string) string {
		s := "product.id = 'rosa' AND (id = '" + key + "' OR name = '" + key + "' OR external_id = '" + key + "')"

		return url.Values{"search": {s}, "page": {"1"}, "size": {"1"}}.Encode()
	}

	if total, names := searchTotals(t, srv.URL, rosaLookup("nope")); total != 0 || len(names) != 0 {
		t.Errorf("typo lookup: total %d items %v, want 0 and none", total, names)
	}

	if total, names := searchTotals(t, srv.URL, rosaLookup("beta")); total != 1 || len(names) != 1 || names[0] != "beta" {
		t.Errorf("name lookup: total %d items %v, want 1 [beta]", total, names)
	}

	if total, names := searchTotals(t, srv.URL, rosaLookup(ids["gamma"])); total != 1 || len(names) != 1 || names[0] != "gamma" {
		t.Errorf("id lookup: total %d items %v, want 1 [gamma]", total, names)
	}

	or := url.Values{"search": {"name = 'alpha' OR name = 'gamma'"}}.Encode()
	if total, names := searchTotals(t, srv.URL, or); total != 2 || len(names) != 2 {
		t.Errorf("OR search: total %d items %v, want 2", total, names)
	}

	notRosa := url.Values{"search": {"product.id = 'osd'"}}.Encode()
	if total, _ := searchTotals(t, srv.URL, notRosa); total != 0 {
		t.Errorf("product.id = 'osd': total %d, want 0", total)
	}

	// Paging: total is the match count, items are one page.
	if total, names := searchTotals(t, srv.URL, "page=2&size=2"); total != 3 || len(names) != 1 {
		t.Errorf("page 2 size 2: total %d items %v, want total 3 with 1 item", total, names)
	}

	if total, names := searchTotals(t, srv.URL, ""); total != 3 || len(names) != 3 {
		t.Errorf("no query: total %d items %v, want 3", total, names)
	}

	// A search this handler cannot parse is a 400, not "return everything".
	bad := do(t, http.MethodGet, srv.URL+"/api/clusters_mgmt/v1/clusters?"+url.Values{"search": {"name ~~ 'x'"}}.Encode(), "")
	if bad.status != http.StatusBadRequest {
		t.Errorf("unparseable search: status %d, want 400\n%s", bad.status, bad.body)
	}
}

// TestOCMHandler_DuplicateNameRejected: OCM cluster names are unique, and a
// duplicate would make rosa's name lookup ambiguous.
func TestOCMHandler_DuplicateNameRejected(t *testing.T) {
	srv := httptest.NewServer(ocmserver.New(ocmprovider.New(config.NewOptions())))
	t.Cleanup(srv.Close)

	collection := srv.URL + "/api/clusters_mgmt/v1/clusters"

	if r := do(t, http.MethodPost, collection, `{"name":"alpha"}`); r.status != http.StatusCreated {
		t.Fatalf("first create: status %d\n%s", r.status, r.body)
	}

	dup := do(t, http.MethodPost, collection, `{"name":"alpha"}`)
	if dup.status != http.StatusConflict {
		t.Fatalf("duplicate create: status %d, want 409\n%s", dup.status, dup.body)
	}

	if !strings.Contains(dup.body, `"code":"CLUSTERS-MGMT-409"`) {
		t.Errorf("duplicate create: want an OCM error envelope, got %s", dup.body)
	}
}

// TestOCMHandler_UnhandledOCMPathsAreOCM404: other OCM paths (versions,
// accounts_mgmt) must answer with the OCM error envelope, not fall through to
// the S3 handler's NoSuchBucket XML.
func TestOCMHandler_UnhandledOCMPathsAreOCM404(t *testing.T) {
	srv := httptest.NewServer(ocmserver.New(ocmprovider.New(config.NewOptions())))
	t.Cleanup(srv.Close)

	h := ocmserver.New(ocmprovider.New(config.NewOptions()))

	for _, p := range []string{"/api/clusters_mgmt/v1/versions", "/api/accounts_mgmt/v1/current_account"} {
		if !h.Matches(httptest.NewRequest(http.MethodGet, p, nil)) {
			t.Errorf("Matches(%s) = false, want true so the S3 handler never sees it", p)
		}

		r := do(t, http.MethodGet, srv.URL+p, "")
		if r.status != http.StatusNotFound || !strings.Contains(r.body, `"kind":"Error"`) {
			t.Errorf("GET %s: status %d body %s, want 404 with an OCM error envelope", p, r.status, r.body)
		}
	}
}
