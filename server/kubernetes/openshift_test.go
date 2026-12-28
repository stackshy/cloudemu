package kubernetes_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
)

// openshiftBase registers an OpenShift-flavored cluster on a fresh httptest
// server and returns the per-cluster base URL (<server>/k8s/<uid>).
func openshiftBase(t *testing.T) string {
	t.Helper()

	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	addUsers(t, api, uid, "any-password", "developer", "alice")

	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	return ts.URL + "/k8s/" + uid
}

// addUsers gives cluster uid an htpasswd identity provider with these users.
func addUsers(t *testing.T, api *kubernetes.APIServer, uid, password string, users ...string) {
	t.Helper()

	hash, err := kubernetes.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}

	hashes := map[string]string{}
	for _, u := range users {
		hashes[u] = hash
	}

	api.PutHTPasswdProvider(uid, "test-users", "", hashes)
}

// TestOpenShift_ConfigGroupInDiscovery asserts an OpenShift cluster advertises
// config.openshift.io in /apis discovery and lists its singleton kinds under
// the group-version — the surface `oc` negotiates before any config read.
func TestOpenShift_ConfigGroupInDiscovery(t *testing.T) {
	base := openshiftBase(t)

	resp := do(t, http.MethodGet, base+"/apis", nil)
	defer resp.Body.Close()

	var groups struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
	}

	mustDecode(t, resp.Body, &groups)

	if !hasGroup(groups.Groups, "config.openshift.io") {
		t.Fatalf("config.openshift.io not advertised in /apis; groups=%+v", groups.Groups)
	}

	gv := do(t, http.MethodGet, base+"/apis/config.openshift.io/v1", nil)
	defer gv.Body.Close()

	var rl struct {
		Resources []struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"resources"`
	}

	mustDecode(t, gv.Body, &rl)

	for _, want := range []string{"clusterversions", "infrastructures"} {
		if !hasResource(rl.Resources, want) {
			t.Fatalf("resource %q missing from config.openshift.io/v1 discovery", want)
		}
	}
}

// TestOpenShift_IdentitySingletonsSeeded asserts a fresh OpenShift cluster boots
// with the ClusterVersion "version" and Infrastructure "cluster" objects, at the
// wire shapes captured from a live OCP cluster.
func TestOpenShift_IdentitySingletonsSeeded(t *testing.T) {
	base := openshiftBase(t)

	cv := do(t, http.MethodGet, base+"/apis/config.openshift.io/v1/clusterversions/version", nil)
	defer cv.Body.Close()

	if cv.StatusCode != http.StatusOK {
		t.Fatalf("GET clusterversion/version: status %d, want 200", cv.StatusCode)
	}

	var cvObj struct {
		Spec struct {
			Channel   string `json:"channel"`
			ClusterID string `json:"clusterID"`
		} `json:"spec"`
		Status struct {
			Desired struct {
				Version string `json:"version"`
			} `json:"desired"`
		} `json:"status"`
	}

	mustDecode(t, cv.Body, &cvObj)

	if cvObj.Spec.Channel != "stable-4.16" {
		t.Errorf("clusterversion channel: got %q, want stable-4.16", cvObj.Spec.Channel)
	}

	if cvObj.Status.Desired.Version != "4.16.0" {
		t.Errorf("clusterversion desired version: got %q, want 4.16.0", cvObj.Status.Desired.Version)
	}

	if cvObj.Spec.ClusterID == "" {
		t.Error("clusterversion spec.clusterID is empty")
	}

	infra := do(t, http.MethodGet, base+"/apis/config.openshift.io/v1/infrastructures/cluster", nil)
	defer infra.Body.Close()

	if infra.StatusCode != http.StatusOK {
		t.Fatalf("GET infrastructure/cluster: status %d, want 200", infra.StatusCode)
	}

	var infraObj struct {
		Status struct {
			InfrastructureName string `json:"infrastructureName"`
			Platform           string `json:"platform"`
		} `json:"status"`
	}

	mustDecode(t, infra.Body, &infraObj)

	if infraObj.Status.InfrastructureName == "" {
		t.Error("infrastructure status.infrastructureName is empty")
	}
}

// TestKubernetes_FlavorHidesOpenShiftGroups asserts flavor gating: a vanilla
// (EKS/AKS/GKE-style) cluster must NOT advertise or serve the *.openshift.io
// groups, and must not carry the identity singletons.
func TestKubernetes_FlavorHidesOpenShiftGroups(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster() // FlavorKubernetes
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	base := ts.URL + "/k8s/" + uid

	resp := do(t, http.MethodGet, base+"/apis", nil)
	defer resp.Body.Close()

	var groups struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
	}

	mustDecode(t, resp.Body, &groups)

	if hasGroup(groups.Groups, "config.openshift.io") {
		t.Fatal("Kubernetes-flavored cluster leaked config.openshift.io into discovery")
	}

	cv := do(t, http.MethodGet, base+"/apis/config.openshift.io/v1/clusterversions/version", nil)
	defer cv.Body.Close()

	if cv.StatusCode != http.StatusNotFound {
		t.Fatalf("GET clusterversion on Kubernetes cluster: status %d, want 404", cv.StatusCode)
	}
}

// TestOpenShift_AllBaseGroupsAdvertised asserts every base OKD group the PR
// registers surfaces in /apis discovery on an OpenShift cluster.
func TestOpenShift_AllBaseGroupsAdvertised(t *testing.T) {
	base := openshiftBase(t)

	resp := do(t, http.MethodGet, base+"/apis", nil)
	defer resp.Body.Close()

	var groups struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
	}

	mustDecode(t, resp.Body, &groups)

	want := []string{
		"config.openshift.io", "apps.openshift.io", "route.openshift.io",
		"build.openshift.io", "image.openshift.io", "project.openshift.io",
		"user.openshift.io", "oauth.openshift.io", "security.openshift.io",
		"quota.openshift.io", "authorization.openshift.io", "template.openshift.io",
	}

	for _, g := range want {
		if !hasGroup(groups.Groups, g) {
			t.Errorf("group %q not advertised in /apis discovery", g)
		}
	}
}

// TestOpenShift_RouteCRUD round-trips a namespaced Route through the generic
// store: create, get, list.
func TestOpenShift_RouteCRUD(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/route.openshift.io/v1/namespaces/default/routes"

	body := []byte(`{
		"apiVersion":"route.openshift.io/v1","kind":"Route",
		"metadata":{"name":"web"},
		"spec":{"host":"web.example.com","to":{"kind":"Service","name":"web","weight":100},"wildcardPolicy":"None"}
	}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create Route: status %d, want 201", create.StatusCode)
	}

	get := do(t, http.MethodGet, col+"/web", nil)
	defer get.Body.Close()

	if get.StatusCode != http.StatusOK {
		t.Fatalf("get Route: status %d, want 200", get.StatusCode)
	}

	var route struct {
		Spec struct {
			Host string `json:"host"`
		} `json:"spec"`
	}

	mustDecode(t, get.Body, &route)

	if route.Spec.Host != "web.example.com" {
		t.Errorf("route spec.host: got %q, want web.example.com", route.Spec.Host)
	}
}

// TestOpenShift_UserCRUD round-trips a cluster-scoped User.
func TestOpenShift_UserCRUD(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/user.openshift.io/v1/users"

	body := []byte(`{"apiVersion":"user.openshift.io/v1","kind":"User","metadata":{"name":"alice"},"fullName":"Alice"}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create User: status %d, want 201", create.StatusCode)
	}

	get := do(t, http.MethodGet, col+"/alice", nil)
	defer get.Body.Close()

	if get.StatusCode != http.StatusOK {
		t.Fatalf("get User: status %d, want 200", get.StatusCode)
	}
}

// TestOpenShift_RouteAdmission asserts the Route reconcile synthesizes a host
// when none is given and publishes an Admitted status.ingress entry.
func TestOpenShift_RouteAdmission(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/route.openshift.io/v1/namespaces/default/routes"

	// No spec.host — the router must synthesize one.
	body := []byte(`{
		"apiVersion":"route.openshift.io/v1","kind":"Route",
		"metadata":{"name":"api"},
		"spec":{"to":{"kind":"Service","name":"api","weight":100}}
	}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create Route: status %d, want 201", create.StatusCode)
	}

	var route struct {
		Spec struct {
			Host string `json:"host"`
		} `json:"spec"`
		Status struct {
			Ingress []struct {
				Host       string `json:"host"`
				RouterName string `json:"routerName"`
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"ingress"`
		} `json:"status"`
	}

	mustDecode(t, create.Body, &route)

	wantHost := "api-default." + "apps.cloudemu.local"
	if route.Spec.Host != wantHost {
		t.Errorf("synthesized spec.host: got %q, want %q", route.Spec.Host, wantHost)
	}

	if len(route.Status.Ingress) != 1 {
		t.Fatalf("status.ingress: got %d entries, want 1", len(route.Status.Ingress))
	}

	ing := route.Status.Ingress[0]
	if ing.Host != wantHost {
		t.Errorf("status.ingress[0].host: got %q, want %q", ing.Host, wantHost)
	}

	if ing.RouterName != "default" {
		t.Errorf("status.ingress[0].routerName: got %q, want default", ing.RouterName)
	}

	if len(ing.Conditions) != 1 || ing.Conditions[0].Type != "Admitted" || ing.Conditions[0].Status != "True" {
		t.Errorf("status.ingress[0].conditions: got %+v, want [Admitted=True]", ing.Conditions)
	}
}

// TestOpenShift_ImageStreamStatus asserts the ImageStream reconcile synthesizes
// the integrated-registry repositories at the captured shape.
func TestOpenShift_ImageStreamStatus(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/image.openshift.io/v1/namespaces/default/imagestreams"

	body := []byte(`{"apiVersion":"image.openshift.io/v1","kind":"ImageStream","metadata":{"name":"app"}}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create ImageStream: status %d, want 201", create.StatusCode)
	}

	var is struct {
		Status struct {
			DockerImageRepository       string `json:"dockerImageRepository"`
			PublicDockerImageRepository string `json:"publicDockerImageRepository"`
		} `json:"status"`
	}

	mustDecode(t, create.Body, &is)

	wantInternal := "image-registry.openshift-image-registry.svc:5000/default/app"
	if is.Status.DockerImageRepository != wantInternal {
		t.Errorf("dockerImageRepository: got %q, want %q", is.Status.DockerImageRepository, wantInternal)
	}

	wantPublic := "default-route-openshift-image-registry.apps.cloudemu.local/default/app"
	if is.Status.PublicDockerImageRepository != wantPublic {
		t.Errorf("publicDockerImageRepository: got %q, want %q", is.Status.PublicDockerImageRepository, wantPublic)
	}
}

// TestOpenShift_ProjectAnnotations asserts the Project reconcile stamps the
// openshift.io/sa.scc.* annotations OpenShift's project controller injects.
func TestOpenShift_ProjectAnnotations(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/project.openshift.io/v1/projects"

	body := []byte(`{"apiVersion":"project.openshift.io/v1","kind":"Project","metadata":{"name":"team-a"}}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create Project: status %d, want 201", create.StatusCode)
	}

	var proj struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}

	mustDecode(t, create.Body, &proj)

	for _, key := range []string{
		"openshift.io/sa.scc.uid-range",
		"openshift.io/sa.scc.supplemental-groups",
		"openshift.io/sa.scc.mcs",
	} {
		if proj.Metadata.Annotations[key] == "" {
			t.Errorf("project missing annotation %q; got %+v", key, proj.Metadata.Annotations)
		}
	}
}

// TestOpenShift_ProjectCreateMakesNamespace: on a real cluster a Project is a
// view of its Namespace, so a Project created directly (oc create -f
// project.yaml, or a Project inside a template) has a namespace at once, with
// the sa.scc.* annotations pod admission reads, and namespaced objects can be
// created in it.
func TestOpenShift_ProjectCreateMakesNamespace(t *testing.T) {
	base := openshiftBase(t)

	body := []byte(`{"apiVersion":"project.openshift.io/v1","kind":"Project","metadata":{"name":"team-b"}}`)

	create := do(t, http.MethodPost, base+"/apis/project.openshift.io/v1/projects", body)
	create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create Project: status %d, want 201", create.StatusCode)
	}

	nsResp := do(t, http.MethodGet, base+"/api/v1/namespaces/team-b", nil)
	defer nsResp.Body.Close()

	if nsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET namespace team-b: status %d, want 200", nsResp.StatusCode)
	}

	var ns struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}

	mustDecode(t, nsResp.Body, &ns)

	for _, key := range []string{
		"openshift.io/sa.scc.uid-range",
		"openshift.io/sa.scc.supplemental-groups",
		"openshift.io/sa.scc.mcs",
	} {
		if ns.Metadata.Annotations[key] == "" {
			t.Errorf("namespace missing annotation %q; got %+v", key, ns.Metadata.Annotations)
		}
	}

	cm := []byte(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cfg"},"data":{"k":"v"}}`)

	cmResp := do(t, http.MethodPost, base+"/api/v1/namespaces/team-b/configmaps", cm)
	cmResp.Body.Close()

	if cmResp.StatusCode != http.StatusCreated {
		t.Errorf("create ConfigMap in project namespace: status %d, want 201", cmResp.StatusCode)
	}
}

// TestOpenShift_DeploymentConfigRollout asserts a DeploymentConfig materializes
// Running Pods and reports rollout status (replicas + latestVersion).
func TestOpenShift_DeploymentConfigRollout(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/apps.openshift.io/v1/namespaces/default/deploymentconfigs"

	body := []byte(`{
		"apiVersion":"apps.openshift.io/v1","kind":"DeploymentConfig",
		"metadata":{"name":"web"},
		"spec":{"replicas":3,"selector":{"app":"web"},
			"template":{"metadata":{"labels":{"app":"web"}},
				"spec":{"containers":[{"name":"web","image":"nginx"}]}}}
	}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create DeploymentConfig: status %d, want 201", create.StatusCode)
	}

	var dc struct {
		Status struct {
			Replicas      int64 `json:"replicas"`
			ReadyReplicas int64 `json:"readyReplicas"`
			LatestVersion int64 `json:"latestVersion"`
		} `json:"status"`
	}

	mustDecode(t, create.Body, &dc)

	if dc.Status.Replicas != 3 {
		t.Errorf("dc status.replicas: got %d, want 3", dc.Status.Replicas)
	}

	if dc.Status.LatestVersion != 1 {
		t.Errorf("dc status.latestVersion: got %d, want 1", dc.Status.LatestVersion)
	}

	// The DC's Pods must exist in the namespace.
	pods := do(t, http.MethodGet, base+"/api/v1/namespaces/default/pods", nil)
	defer pods.Body.Close()

	var podList struct {
		Items []struct {
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}

	mustDecode(t, pods.Body, &podList)

	if len(podList.Items) != 3 {
		t.Fatalf("materialized pods: got %d, want 3", len(podList.Items))
	}

	for i, p := range podList.Items {
		if p.Status.Phase != "Running" {
			t.Errorf("pod[%d] phase: got %q, want Running", i, p.Status.Phase)
		}
	}
}

// TestOpenShift_BuildRunsToComplete asserts a Build reconciles to Complete and
// materializes its builder Pod.
func TestOpenShift_BuildRunsToComplete(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/build.openshift.io/v1/namespaces/default/builds"

	body := []byte(`{"apiVersion":"build.openshift.io/v1","kind":"Build","metadata":{"name":"app-1"},
		"spec":{"strategy":{"type":"Docker"}}}`)

	create := do(t, http.MethodPost, col, body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create Build: status %d, want 201", create.StatusCode)
	}

	var build struct {
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	}

	mustDecode(t, create.Body, &build)

	if build.Status.Phase != "Complete" {
		t.Errorf("build status.phase: got %q, want Complete", build.Status.Phase)
	}

	pods := do(t, http.MethodGet, base+"/api/v1/namespaces/default/pods/app-1-build", nil)
	defer pods.Body.Close()

	if pods.StatusCode != http.StatusOK {
		t.Fatalf("builder pod app-1-build: status %d, want 200", pods.StatusCode)
	}
}

// TestOpenShift_StartBuild asserts `oc start-build` (BuildConfig instantiate)
// mints a Build named <bc>-<n> that runs to completion.
func TestOpenShift_StartBuild(t *testing.T) {
	base := openshiftBase(t)

	bc := []byte(`{"apiVersion":"build.openshift.io/v1","kind":"BuildConfig","metadata":{"name":"api"},
		"spec":{"strategy":{"type":"Source"}}}`)

	mkBC := do(t, http.MethodPost, base+"/apis/build.openshift.io/v1/namespaces/default/buildconfigs", bc)
	if mkBC.StatusCode != http.StatusCreated {
		mkBC.Body.Close()
		t.Fatalf("create BuildConfig: status %d, want 201", mkBC.StatusCode)
	}

	mkBC.Body.Close()

	inst := do(t, http.MethodPost,
		base+"/apis/build.openshift.io/v1/namespaces/default/buildconfigs/api/instantiate", []byte(`{}`))
	defer inst.Body.Close()

	if inst.StatusCode != http.StatusCreated {
		t.Fatalf("start-build: status %d, want 201", inst.StatusCode)
	}

	var build struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	}

	mustDecode(t, inst.Body, &build)

	if build.Metadata.Name != "api-1" {
		t.Errorf("started build name: got %q, want api-1", build.Metadata.Name)
	}

	if build.Status.Phase != "Complete" {
		t.Errorf("started build phase: got %q, want Complete", build.Status.Phase)
	}
}

// TestOpenShift_NewProject asserts `oc new-project` (ProjectRequest) creates
// both the Project and its backing Namespace.
func TestOpenShift_NewProject(t *testing.T) {
	base := openshiftBase(t)

	body := []byte(`{"apiVersion":"project.openshift.io/v1","kind":"ProjectRequest",
		"metadata":{"name":"team-x"},"displayName":"Team X","description":"x team"}`)

	create := do(t, http.MethodPost, base+"/apis/project.openshift.io/v1/projectrequests", body)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("projectrequest: status %d, want 201", create.StatusCode)
	}

	var proj struct {
		Metadata struct {
			Name        string            `json:"name"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}

	mustDecode(t, create.Body, &proj)

	if proj.Metadata.Name != "team-x" {
		t.Errorf("project name: got %q, want team-x", proj.Metadata.Name)
	}

	if proj.Metadata.Annotations["openshift.io/display-name"] != "Team X" {
		t.Errorf("display-name annotation: got %q, want Team X", proj.Metadata.Annotations["openshift.io/display-name"])
	}

	if proj.Metadata.Annotations["openshift.io/sa.scc.uid-range"] == "" {
		t.Error("project missing sa.scc.uid-range annotation from reconcile")
	}

	// The backing namespace must exist (so the project is usable).
	ns := do(t, http.MethodGet, base+"/api/v1/namespaces/team-x", nil)
	defer ns.Body.Close()

	if ns.StatusCode != http.StatusOK {
		t.Fatalf("backing namespace team-x: status %d, want 200", ns.StatusCode)
	}
}

// TestOpenShift_ProjectRequestsGET asserts the projectrequests collection
// answers GET with a metav1.Status(Success) — the "may I request projects?"
// pre-flight `oc new-project` issues. It must be a kind oc's scheme can decode
// (Status is universal; ProjectRequestList is NOT registered in oc), else the
// CLI aborts before POSTing.
func TestOpenShift_ProjectRequestsGET(t *testing.T) {
	base := openshiftBase(t)

	resp := do(t, http.MethodGet, base+"/apis/project.openshift.io/v1/projectrequests", nil)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET projectrequests: status %d, want 200", resp.StatusCode)
	}

	var status struct {
		Kind   string `json:"kind"`
		Status string `json:"status"`
	}

	mustDecode(t, resp.Body, &status)

	if status.Kind != "Status" || status.Status != "Success" {
		t.Errorf("got kind=%q status=%q, want Status/Success", status.Kind, status.Status)
	}
}

// TestOpenShift_ConfigGroupOmitsShadowingKinds asserts the config.openshift.io
// group does NOT register the plurals that would shadow a primary resource
// (projects/builds/images/nodes/ingresses), so `oc get project` etc. resolve to
// the tenancy/primary group.
func TestOpenShift_ConfigGroupOmitsShadowingKinds(t *testing.T) {
	base := openshiftBase(t)

	resp := do(t, http.MethodGet, base+"/apis/config.openshift.io/v1", nil)
	defer resp.Body.Close()

	var rl struct {
		Resources []struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"resources"`
	}

	mustDecode(t, resp.Body, &rl)

	for _, shadow := range []string{"projects", "builds", "images", "nodes", "ingresses"} {
		if hasResource(rl.Resources, shadow) {
			t.Errorf("config.openshift.io must not register %q (shadows the primary resource)", shadow)
		}
	}

	// The identity singletons it DOES own must still be there.
	for _, want := range []string{"clusterversions", "infrastructures"} {
		if !hasResource(rl.Resources, want) {
			t.Errorf("config.openshift.io missing %q", want)
		}
	}
}

// TestOpenShift_ProcessTemplate asserts `oc process` (processedtemplates) fills
// parameters (provided + generated) and substitutes ${PARAM} into the objects.
func TestOpenShift_ProcessTemplate(t *testing.T) {
	base := openshiftBase(t)

	body := []byte(`{
		"apiVersion":"template.openshift.io/v1","kind":"Template","metadata":{"name":"tmpl"},
		"parameters":[
			{"name":"NAME","value":"myapp"},
			{"name":"SECRET","generate":"expression","from":"[a-z0-9]{12}"}
		],
		"objects":[
			{"apiVersion":"v1","kind":"Service","metadata":{"name":"${NAME}"},
			 "data":{"token":"${SECRET}"}}
		]
	}`)

	resp := do(t, http.MethodPost,
		base+"/apis/template.openshift.io/v1/namespaces/default/processedtemplates", body)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("processedtemplates: status %d, want 200", resp.StatusCode)
	}

	var processed struct {
		Parameters []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"parameters"`
		Objects []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		} `json:"objects"`
	}

	mustDecode(t, resp.Body, &processed)

	if len(processed.Objects) != 1 {
		t.Fatalf("processed objects: got %d, want 1", len(processed.Objects))
	}

	if processed.Objects[0].Metadata.Name != "myapp" {
		t.Errorf("${NAME} not substituted: got %q, want myapp", processed.Objects[0].Metadata.Name)
	}

	var secret string

	for _, p := range processed.Parameters {
		if p.Name == "SECRET" {
			secret = p.Value
		}
	}

	if len(secret) != 12 {
		t.Errorf("generated SECRET length: got %d (%q), want 12", len(secret), secret)
	}

	if processed.Objects[0].Data.Token != secret {
		t.Errorf("${SECRET} substitution mismatch: object=%q param=%q",
			processed.Objects[0].Data.Token, secret)
	}
}

// TestOpenShift_ProcessTemplateCountCapped asserts a huge {n} quantifier in a
// generated parameter is clamped (1024 characters), so `oc process` on a hostile
// template cannot drive an unbounded allocation.
func TestOpenShift_ProcessTemplateCountCapped(t *testing.T) {
	base := openshiftBase(t)

	body := []byte(`{
		"apiVersion":"template.openshift.io/v1","kind":"Template","metadata":{"name":"big"},
		"parameters":[{"name":"HUGE","generate":"expression","from":"[a-z]{999999999}"}],
		"objects":[]
	}`)

	resp := do(t, http.MethodPost,
		base+"/apis/template.openshift.io/v1/namespaces/default/processedtemplates", body)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("processedtemplates: status %d, want 200", resp.StatusCode)
	}

	var processed struct {
		Parameters []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"parameters"`
	}

	mustDecode(t, resp.Body, &processed)

	if len(processed.Parameters) != 1 || len(processed.Parameters[0].Value) != 1024 {
		t.Fatalf("generated HUGE length: got %v, want one value of 1024 characters", processed.Parameters)
	}
}

// TestOpenShift_RemainingGroupsAdvertised asserts the console/operator/machine/
// autoscaling groups surface in discovery and round-trip a representative kind.
func TestOpenShift_RemainingGroupsAdvertised(t *testing.T) {
	base := openshiftBase(t)

	resp := do(t, http.MethodGet, base+"/apis", nil)
	defer resp.Body.Close()

	var groups struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
	}

	mustDecode(t, resp.Body, &groups)

	for _, g := range []string{
		"console.openshift.io", "operator.openshift.io",
		"machine.openshift.io", "autoscaling.openshift.io",
	} {
		if !hasGroup(groups.Groups, g) {
			t.Errorf("group %q not advertised", g)
		}
	}

	// A cluster-scoped ConsoleLink round-trips.
	link := []byte(`{"apiVersion":"console.openshift.io/v1","kind":"ConsoleLink",
		"metadata":{"name":"docs"},"spec":{"href":"https://docs","location":"HelpMenu","text":"Docs"}}`)

	create := do(t, http.MethodPost, base+"/apis/console.openshift.io/v1/consolelinks", link)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create ConsoleLink: status %d, want 201", create.StatusCode)
	}
}

// TestOpenShift_MultiVersionGroupsResolve resolves kinds through client-go's
// discovery RESTMapper, as oc does. machine.openshift.io and
// autoscaling.openshift.io are served at v1 and v1beta1, so /apis must list both
// versions; with only v1 listed, oc get machinesets fails with "the server
// doesn't have a resource type".
func TestOpenShift_MultiVersionGroupsResolve(t *testing.T) {
	base := openshiftBase(t)

	dc, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: base})
	if err != nil {
		t.Fatalf("discovery client: %v", err)
	}

	groups, err := restmapper.GetAPIGroupResources(dc)
	if err != nil {
		t.Fatalf("discovery: %v", err)
	}

	mapper := restmapper.NewDiscoveryRESTMapper(groups)

	for _, c := range []struct{ group, resource, version string }{
		{"machine.openshift.io", "machinesets", "v1beta1"},
		{"machine.openshift.io", "machines", "v1beta1"},
		{"machine.openshift.io", "machinehealthchecks", "v1beta1"},
		{"machine.openshift.io", "controlplanemachinesets", "v1"},
		{"autoscaling.openshift.io", "machineautoscalers", "v1beta1"},
		{"autoscaling.openshift.io", "clusterautoscalers", "v1"},
	} {
		gvr, err := mapper.ResourceFor(schema.GroupVersionResource{Group: c.group, Resource: c.resource})
		if err != nil {
			t.Errorf("resolve %s.%s: %v", c.resource, c.group, err)

			continue
		}

		if gvr.Version != c.version {
			t.Errorf("%s.%s resolved to version %s, want %s", c.resource, c.group, gvr.Version, c.version)
		}
	}

	for _, g := range groups {
		if g.Group.Name == "machine.openshift.io" && g.Group.PreferredVersion.Version != "v1" {
			t.Errorf("machine.openshift.io preferred version = %s, want v1", g.Group.PreferredVersion.Version)
		}
	}
}

// TestOpenShift_OAuthMetadata asserts the OAuth well-known document advertises
// absolute endpoints rooted at the cluster's own URL.
func TestOpenShift_OAuthMetadata(t *testing.T) {
	base := openshiftBase(t)

	resp := do(t, http.MethodGet, base+"/.well-known/oauth-authorization-server", nil)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("well-known: status %d, want 200", resp.StatusCode)
	}

	var md struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
	}

	mustDecode(t, resp.Body, &md)

	if md.Issuer != base {
		t.Errorf("issuer: got %q, want %q", md.Issuer, base)
	}

	if md.AuthorizationEndpoint != base+"/oauth/authorize" {
		t.Errorf("authorization_endpoint: got %q, want %q", md.AuthorizationEndpoint, base+"/oauth/authorize")
	}

	if md.TokenEndpoint != base+"/oauth/token" {
		t.Errorf("token_endpoint: got %q, want %q", md.TokenEndpoint, base+"/oauth/token")
	}
}

// TestOpenShift_OAuthRejectsCrossHostRedirect asserts the authorize endpoint
// refuses a cross-origin redirect_uri (open-redirect / token-exfiltration
// guard) rather than 302-ing the token to an attacker-controlled host.
func TestOpenShift_OAuthRejectsCrossHostRedirect(t *testing.T) {
	base := openshiftBase(t)
	authorize := base + "/oauth/authorize?client_id=openshift-challenging-client&response_type=token&redirect_uri=" +
		url.QueryEscape("https://evil.example.com/steal")

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	req, _ := http.NewRequest(http.MethodGet, authorize, nil)
	req.SetBasicAuth("developer", "x")

	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("authorize request: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cross-host redirect_uri: status %d, want 400 (must not redirect)", resp.StatusCode)
	}

	if loc := resp.Header.Get("Location"); strings.Contains(loc, "evil.example.com") {
		t.Errorf("server redirected to attacker host: %q", loc)
	}
}

// TestOpenShift_OAuthTokenBodyCapped asserts the unauthenticated token endpoint
// caps its form body: an oversized POST is a 400 invalid_request, never fully
// buffered, while a normal-size token request still gets a Bearer token.
func TestOpenShift_OAuthTokenBodyCapped(t *testing.T) {
	base := openshiftBase(t)

	post := func(body string) (int, map[string]any) {
		t.Helper()

		resp, err := http.Post(base+"/oauth/token", "application/x-www-form-urlencoded", //nolint:noctx // test.
			strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST /oauth/token: %v", err)
		}
		defer resp.Body.Close()

		var out map[string]any

		mustDecode(t, resp.Body, &out)

		return resp.StatusCode, out
	}

	code, out := post("grant_type=authorization_code&code=" + strings.Repeat("a", 2<<20))
	if code != http.StatusBadRequest || out["error"] != "invalid_request" {
		t.Errorf("oversized token body: status %d body %v, want 400 invalid_request", code, out)
	}

	// A code the server never issued is invalid_grant, as in real OAuth, rather
	// than a fresh token for the default user.
	code, out = post("grant_type=authorization_code&code=unknown")
	if code != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Errorf("unknown code: status %d body %v, want 400 invalid_grant", code, out)
	}

	code, out = post("grant_type=authorization_code")
	if code != http.StatusBadRequest || out["error"] != "invalid_request" {
		t.Errorf("missing code: status %d body %v, want 400 invalid_request", code, out)
	}

	// A code the authorize step issued exchanges for a Bearer token bound to
	// the user who authenticated.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	req, _ := http.NewRequest(http.MethodGet, base+"/oauth/authorize?client_id=openshift-challenging-client&response_type=code&redirect_uri="+
		url.QueryEscape(base+"/oauth/token/implicit"), nil)
	req.SetBasicAuth("alice", "any-password")

	ar, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("authorize (code): %v", err)
	}

	ar.Body.Close()

	loc, err := url.Parse(ar.Header.Get("Location"))
	if err != nil || loc.Query().Get("code") == "" {
		t.Fatalf("authorize did not return a code: status %d Location %q", ar.StatusCode, ar.Header.Get("Location"))
	}

	code, out = post("grant_type=authorization_code&code=" + url.QueryEscape(loc.Query().Get("code")))
	if code != http.StatusOK || out["token_type"] != "Bearer" || out["access_token"] == "" {
		t.Errorf("valid code: status %d body %v, want 200 with a Bearer token", code, out)
	}
}

// TestOpenShift_OAuthChallengeThenToken asserts the challenging-client flow:
// no credentials -> 401 Basic challenge; Basic credentials -> 302 with the
// access token in the redirect fragment; and that token then resolves via
// whoami to the authenticated user.
func TestOpenShift_OAuthChallengeThenToken(t *testing.T) {
	base := openshiftBase(t)
	// redirect_uri must be same-host (the server rejects cross-origin to prevent
	// an open redirect) — exactly what the real oc challenging-client sends.
	authorize := base + "/oauth/authorize?client_id=openshift-challenging-client&response_type=token&redirect_uri=" +
		url.QueryEscape(base+"/oauth/token/implicit")

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	// No credentials -> challenge.
	chReq, _ := http.NewRequest(http.MethodGet, authorize, nil)
	chResp, err := noRedirect.Do(chReq)
	if err != nil {
		t.Fatalf("challenge request: %v", err)
	}

	chResp.Body.Close()

	if chResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated authorize: status %d, want 401", chResp.StatusCode)
	}

	if !strings.HasPrefix(chResp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Errorf("missing Basic challenge; WWW-Authenticate=%q", chResp.Header.Get("WWW-Authenticate"))
	}

	// With Basic credentials -> 302 with token in fragment.
	req, _ := http.NewRequest(http.MethodGet, authorize, nil)
	req.SetBasicAuth("developer", "any-password")

	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("authorize request: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authenticated authorize: status %d, want 302", resp.StatusCode)
	}

	loc := resp.Header.Get("Location")

	frag := ""
	if i := strings.Index(loc, "#"); i >= 0 {
		frag = loc[i+1:]
	}

	token := valueFromEncoded(frag, "access_token")
	if token == "" {
		t.Fatalf("no access_token in redirect fragment: %q", loc)
	}

	// The token resolves via whoami to the authenticated user.
	who, _ := http.NewRequest(http.MethodGet, base+"/apis/user.openshift.io/v1/users/~", nil)
	who.Header.Set("Authorization", "Bearer "+token)

	whoResp, err := http.DefaultClient.Do(who)
	if err != nil {
		t.Fatalf("whoami request: %v", err)
	}

	defer whoResp.Body.Close()

	var user struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}

	mustDecode(t, whoResp.Body, &user)

	if user.Metadata.Name != "developer" {
		t.Errorf("whoami: got %q, want developer", user.Metadata.Name)
	}
}

// valueFromEncoded pulls key's value out of a urlencoded fragment/query string
// without depending on ordering.
func valueFromEncoded(encoded, key string) string {
	for _, kv := range strings.Split(encoded, "&") {
		k, v, found := strings.Cut(kv, "=")
		if found && k == key {
			return v
		}
	}

	return ""
}

func hasGroup(groups []struct {
	Name string `json:"name"`
}, name string) bool {
	for _, g := range groups {
		if g.Name == name {
			return true
		}
	}

	return false
}

func hasResource(res []struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}, name string) bool {
	for _, r := range res {
		if r.Name == name {
			return true
		}
	}

	return false
}

// TestOpenShift_NoRBACShadowing proves authorization.openshift.io does not
// register roles/rolebindings/clusterroles/clusterrolebindings. Those plurals
// match rbac.authorization.k8s.io, so a client that resolves the bare plural to
// the OpenShift group would read an empty store: `kubectl create rolebinding`
// would succeed and `kubectl get rolebindings` would show nothing.
func TestOpenShift_NoRBACShadowing(t *testing.T) {
	base := openshiftBase(t)

	rb := []byte(`{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"RoleBinding",` +
		`"metadata":{"name":"rb1","namespace":"default"},` +
		`"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"ClusterRole","name":"view"},` +
		`"subjects":[{"kind":"User","name":"bob","apiGroup":"rbac.authorization.k8s.io"}]}`)

	create := do(t, http.MethodPost, base+"/apis/rbac.authorization.k8s.io/v1/namespaces/default/rolebindings", rb)
	defer create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create RoleBinding via rbac/v1: status %d, want 201", create.StatusCode)
	}

	resp := do(t, http.MethodGet, base+"/apis/authorization.openshift.io/v1", nil)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorization.openshift.io/v1 discovery: status %d, want 200", resp.StatusCode)
	}

	var list struct {
		Resources []struct {
			Name string `json:"name"`
		} `json:"resources"`
	}

	mustDecode(t, resp.Body, &list)

	shadow := map[string]bool{"roles": true, "rolebindings": true, "clusterroles": true, "clusterrolebindings": true}
	haveRestriction := false

	for _, r := range list.Resources {
		if shadow[r.Name] {
			t.Errorf("authorization.openshift.io/v1 registers %q, which shadows rbac.authorization.k8s.io", r.Name)
		}

		if r.Name == "rolebindingrestrictions" {
			haveRestriction = true
		}
	}

	if !haveRestriction {
		t.Error("authorization.openshift.io/v1 lost rolebindingrestrictions")
	}
}

// processTemplate posts a Template to processedtemplates and returns the
// decoded response (objects as generic maps) and the HTTP status.
func processTemplate(t *testing.T, base, tmpl string) (map[string]any, int) {
	t.Helper()

	resp := do(t, http.MethodPost,
		base+"/apis/template.openshift.io/v1/namespaces/default/processedtemplates", []byte(tmpl))
	defer resp.Body.Close()

	var out map[string]any

	mustDecode(t, resp.Body, &out)

	return out, resp.StatusCode
}

// TestOpenShift_ProcessTemplateTypedAndSafeSubstitution pins three behaviours of
// `oc process`: ${{PARAM}} yields a non-string value (a number or bool, so
// `replicas: ${{REPLICAS}}` is a number), a parameter value holding quotes or
// backslashes (a generated password) stays one string and cannot break or
// inject into the JSON, and template-level labels are stamped on every object.
func TestOpenShift_ProcessTemplateTypedAndSafeSubstitution(t *testing.T) {
	base := openshiftBase(t)

	const evil = `x","injected":"1`

	tmpl := `{
		"apiVersion":"template.openshift.io/v1","kind":"Template","metadata":{"name":"t"},
		"labels":{"template":"t","app":"demo"},
		"parameters":[
			{"name":"REPLICAS","value":"3"},
			{"name":"PAUSED","value":"true"},
			{"name":"PASSWORD","value":"p\"w\\d"},
			{"name":"EVIL","value":"x\",\"injected\":\"1"},
			{"name":"NAME","value":"web"}
		],
		"objects":[
			{"apiVersion":"apps/v1","kind":"Deployment",
			 "metadata":{"name":"${NAME}","labels":{"own":"keep","app":"old"}},
			 "spec":{"replicas":"${{REPLICAS}}","paused":"${{PAUSED}}"},
			 "data":{"pw":"${PASSWORD}","evil":"${EVIL}","joined":"pre-${NAME}-post","numText":"n=${{REPLICAS}}"}}
		]
	}`

	out, status := processTemplate(t, base, tmpl)
	if status != http.StatusOK {
		t.Fatalf("processedtemplates: status %d, want 200: %v", status, out)
	}

	objs, _ := out["objects"].([]any)
	if len(objs) != 1 {
		t.Fatalf("objects = %v, want 1", out["objects"])
	}

	obj, _ := objs[0].(map[string]any)
	spec, _ := obj["spec"].(map[string]any)
	data, _ := obj["data"].(map[string]any)
	meta, _ := obj["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)

	if got, ok := spec["replicas"].(float64); !ok || got != 3 {
		t.Errorf("${{REPLICAS}} = %#v, want the number 3", spec["replicas"])
	}

	if got, ok := spec["paused"].(bool); !ok || !got {
		t.Errorf("${{PAUSED}} = %#v, want the bool true", spec["paused"])
	}

	if data["pw"] != `p"w\d` {
		t.Errorf("${PASSWORD} = %#v, want the literal p\"w\\d", data["pw"])
	}

	if data["evil"] != evil {
		t.Errorf("${EVIL} = %#v, want it kept as one string %q", data["evil"], evil)
	}

	if _, injected := data["injected"]; injected {
		t.Error("a crafted parameter value injected a field into the object")
	}

	// ${{X}} is typed substitution only as the whole string; inside a longer
	// string the OpenShift processor leaves it as written.
	if data["joined"] != "pre-web-post" || data["numText"] != "n=${{REPLICAS}}" {
		t.Errorf("embedded refs = %#v / %#v, want pre-web-post / n=${{REPLICAS}}", data["joined"], data["numText"])
	}

	if labels["template"] != "t" || labels["app"] != "demo" || labels["own"] != "keep" {
		t.Errorf("labels = %#v, want template=t app=demo (template wins) and own=keep", labels)
	}
}

// TestOpenShift_ProcessTemplateNoReexpansion: like oc process, substitution is
// one pass over the original text, so a parameter value that contains ${OTHER}
// stays literal on every call (map order must not decide it), and a reference
// to an unknown parameter is left as written.
func TestOpenShift_ProcessTemplateNoReexpansion(t *testing.T) {
	base := openshiftBase(t)

	tmpl := `{
		"apiVersion":"template.openshift.io/v1","kind":"Template","metadata":{"name":"t"},
		"parameters":[
			{"name":"A","value":"${B}"},
			{"name":"B","value":"b"},
			{"name":"C","value":"${{B}}"}
		],
		"objects":[
			{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm"},
			 "data":{"a":"${A}","ba":"${B}-${A}","c":"${C}","unknown":"${NOPE}-${{NOPE}}"}}
		]
	}`

	want := map[string]any{"a": "${B}", "ba": "b-${B}", "c": "${{B}}", "unknown": "${NOPE}-${{NOPE}}"}

	for i := range 25 {
		out, status := processTemplate(t, base, tmpl)
		if status != http.StatusOK {
			t.Fatalf("call %d: status %d, want 200: %v", i, status, out)
		}

		objs, _ := out["objects"].([]any)
		obj, _ := objs[0].(map[string]any)
		data, _ := obj["data"].(map[string]any)

		for k, v := range want {
			if data[k] != v {
				t.Fatalf("call %d: data[%s] = %#v, want %#v", i, k, data[k], v)
			}
		}
	}
}

// TestOpenShift_ProcessTemplateBadJSONParam: a ${{}} parameter whose value is
// not valid JSON cannot become a typed value, so the request is a 400 rather
// than silently producing a string.
func TestOpenShift_ProcessTemplateBadJSONParam(t *testing.T) {
	base := openshiftBase(t)

	_, status := processTemplate(t, base, `{
		"apiVersion":"template.openshift.io/v1","kind":"Template","metadata":{"name":"t"},
		"parameters":[{"name":"N","value":"not json"}],
		"objects":[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"c"},"data":{"n":"${{N}}"}}]
	}`)
	if status != http.StatusBadRequest {
		t.Errorf("non-JSON ${{N}} value: status %d, want 400", status)
	}
}

// TestOpenShift_ProcessTemplateRequiredParameter: a required parameter with no
// value and no generator is refused with 422 Invalid, as the real
// processedtemplates endpoint does; a value, or a generated one, satisfies it.
func TestOpenShift_ProcessTemplateRequiredParameter(t *testing.T) {
	base := openshiftBase(t)

	const objs = `"objects":[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"c"},"data":{"k":"${K}"}}]`

	out, status := processTemplate(t, base, `{"apiVersion":"template.openshift.io/v1","kind":"Template",
		"metadata":{"name":"req"},"parameters":[{"name":"A","value":"a"},{"name":"K","required":true}],`+objs+`}`)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("missing required parameter: status %d, want 422 (%v)", status, out)
	}

	msg, _ := out["message"].(string)
	if out["reason"] != "Invalid" || !strings.Contains(msg, "template.parameters[1]") ||
		!strings.Contains(msg, "parameter K is required and must be specified") {
		t.Errorf("status = %v", out)
	}

	for name, params := range map[string]string{
		"given":     `[{"name":"K","required":true,"value":"v"}]`,
		"generated": `[{"name":"K","required":true,"generate":"expression","from":"[a-z]{4}"}]`,
	} {
		if _, status := processTemplate(t, base, `{"apiVersion":"template.openshift.io/v1","kind":"Template",
			"metadata":{"name":"ok"},"parameters":`+params+`,`+objs+`}`); status != http.StatusOK {
			t.Errorf("%s required parameter: status %d, want 200", name, status)
		}
	}
}

// projectStatus returns the HTTP status of GET projects/<name>.
func projectStatus(t *testing.T, base, name string) int {
	t.Helper()

	resp := do(t, http.MethodGet, base+"/apis/project.openshift.io/v1/projects/"+name, nil)
	defer resp.Body.Close()

	return resp.StatusCode
}

// TestOpenShift_ProjectsBackedByNamespaces: on OpenShift a Project is the view
// of a Namespace. The system namespaces are projects on a fresh cluster, a new
// namespace becomes a project, a deleted namespace removes its project, and
// deleting a project deletes the namespace with everything in it.
func TestOpenShift_ProjectsBackedByNamespaces(t *testing.T) {
	base := openshiftBase(t)

	for _, name := range []string{"default", "kube-system", "kube-public", "kube-node-lease"} {
		if got := projectStatus(t, base, name); got != http.StatusOK {
			t.Errorf("GET projects/%s on a fresh cluster: status %d, want 200", name, got)
		}
	}

	// kubectl create ns foo -> project foo.
	ns := []byte(`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"foo"}}`)

	create := do(t, http.MethodPost, base+"/api/v1/namespaces", ns)
	create.Body.Close()

	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create namespace foo: status %d, want 201", create.StatusCode)
	}

	if got := projectStatus(t, base, "foo"); got != http.StatusOK {
		t.Errorf("namespace foo created, GET projects/foo: status %d, want 200", got)
	}

	// kubectl delete ns foo -> project foo gone.
	del := do(t, http.MethodDelete, base+"/api/v1/namespaces/foo", nil)
	del.Body.Close()

	if got := projectStatus(t, base, "foo"); got != http.StatusNotFound {
		t.Errorf("namespace foo deleted, GET projects/foo: status %d, want 404", got)
	}

	// oc new-project bar, put a ConfigMap in it, then oc delete project bar.
	pr := do(t, http.MethodPost, base+"/apis/project.openshift.io/v1/projectrequests",
		[]byte(`{"apiVersion":"project.openshift.io/v1","kind":"ProjectRequest","metadata":{"name":"bar"}}`))
	pr.Body.Close()

	if pr.StatusCode != http.StatusCreated {
		t.Fatalf("projectrequest bar: status %d, want 201", pr.StatusCode)
	}

	cm := do(t, http.MethodPost, base+"/api/v1/namespaces/bar/configmaps",
		[]byte(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm"},"data":{"k":"v"}}`))
	cm.Body.Close()

	if cm.StatusCode != http.StatusCreated {
		t.Fatalf("create configmap in bar: status %d, want 201", cm.StatusCode)
	}

	dp := do(t, http.MethodDelete, base+"/apis/project.openshift.io/v1/projects/bar", nil)
	dp.Body.Close()

	if dp.StatusCode != http.StatusOK {
		t.Fatalf("delete project bar: status %d, want 200", dp.StatusCode)
	}

	for _, p := range []string{"/api/v1/namespaces/bar", "/api/v1/namespaces/bar/configmaps/cm"} {
		g := do(t, http.MethodGet, base+p, nil)
		g.Body.Close()

		if g.StatusCode != http.StatusNotFound {
			t.Errorf("project bar deleted, GET %s: status %d, want 404 (the namespace must go with it)", p, g.StatusCode)
		}
	}

	// The project list agrees with the namespaces that exist.
	resp := do(t, http.MethodGet, base+"/apis/project.openshift.io/v1/projects", nil)
	defer resp.Body.Close()

	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"items"`
	}

	mustDecode(t, resp.Body, &list)

	if len(list.Items) != 5 {
		t.Errorf("project list has %d items, want the 4 system projects and openshift-config", len(list.Items))
	}
}

// TestOpenShift_PlainKubernetesHasNoProjects: namespace sync is OpenShift only;
// a plain cluster must not grow a project store.
func TestOpenShift_PlainKubernetesHasNoProjects(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	if got := projectStatus(t, ts.URL+"/k8s/"+uid, "default"); got != http.StatusNotFound {
		t.Errorf("plain Kubernetes GET projects/default: status %d, want 404", got)
	}
}

// startBuild posts a BuildConfig instantiate and returns the status and the
// started build's name and UID.
func startBuild(t *testing.T, base, bc string) (int, string, string) {
	t.Helper()

	resp := do(t, http.MethodPost,
		base+"/apis/build.openshift.io/v1/namespaces/default/buildconfigs/"+bc+"/instantiate", []byte(`{}`))
	defer resp.Body.Close()

	var b struct {
		Metadata struct {
			Name string `json:"name"`
			UID  string `json:"uid"`
		} `json:"metadata"`
	}

	mustDecode(t, resp.Body, &b)

	return resp.StatusCode, b.Metadata.Name, b.Metadata.UID
}

// TestOpenShift_BuildsFollowTheirBuildConfig: a Build is owned by its
// BuildConfig, so deleting the config removes its builds, and starting a build
// never overwrites a Build that already holds the next name.
func TestOpenShift_BuildsFollowTheirBuildConfig(t *testing.T) {
	base := openshiftBase(t)
	col := base + "/apis/build.openshift.io/v1/namespaces/default"

	mkBC := func() {
		t.Helper()

		r := do(t, http.MethodPost, col+"/buildconfigs", []byte(
			`{"apiVersion":"build.openshift.io/v1","kind":"BuildConfig","metadata":{"name":"api"},"spec":{"strategy":{"type":"Source"}}}`))
		r.Body.Close()

		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create BuildConfig: status %d, want 201", r.StatusCode)
		}
	}

	mkBC()

	status, name1, uid1 := startBuild(t, base, "api")
	if status != http.StatusCreated || name1 != "api-1" {
		t.Fatalf("first build: status %d name %q, want 201 api-1", status, name1)
	}

	// Deleting the BuildConfig takes its builds with it.
	del := do(t, http.MethodDelete, col+"/buildconfigs/api", nil)
	del.Body.Close()

	g := do(t, http.MethodGet, col+"/builds/api-1", nil)
	g.Body.Close()

	if g.StatusCode != http.StatusNotFound {
		t.Errorf("BuildConfig deleted, GET builds/api-1: status %d, want 404 (owned builds must be collected)", g.StatusCode)
	}

	// A recreated BuildConfig starts again at 1, as a brand new Build.
	mkBC()

	status, name2, uid2 := startBuild(t, base, "api")
	if status != http.StatusCreated || name2 != "api-1" || uid2 == uid1 {
		t.Errorf("rebuilt: status %d name %q uid %q (old %q), want a new Build named api-1", status, name2, uid2, uid1)
	}

	// A Build already holding the next name is never overwritten: the new
	// build takes the next free number.
	other := do(t, http.MethodPost, col+"/builds", []byte(
		`{"apiVersion":"build.openshift.io/v1","kind":"Build","metadata":{"name":"api-2","labels":{"keep":"me"}},"spec":{}}`))
	other.Body.Close()

	status, name3, _ := startBuild(t, base, "api")
	if status != http.StatusCreated || name3 != "api-3" {
		t.Errorf("third build: status %d name %q, want 201 api-3 (api-2 is taken)", status, name3)
	}

	kept := do(t, http.MethodGet, col+"/builds/api-2", nil)
	defer kept.Body.Close()

	var k struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}

	mustDecode(t, kept.Body, &k)

	if k.Metadata.Labels["keep"] != "me" {
		t.Errorf("the existing api-2 build was overwritten: labels %v", k.Metadata.Labels)
	}
}

// getInfrastructure reads infrastructures/cluster and returns its status and
// platform spec type.
func getInfrastructure(t *testing.T, base string) (platform, specType, awsRegion string) {
	t.Helper()

	resp := do(t, http.MethodGet, base+"/apis/config.openshift.io/v1/infrastructures/cluster", nil)
	defer resp.Body.Close()

	var infra struct {
		Spec struct {
			PlatformSpec struct {
				Type string `json:"type"`
			} `json:"platformSpec"`
		} `json:"spec"`
		Status struct {
			Platform       string `json:"platform"`
			PlatformStatus struct {
				AWS struct {
					Region string `json:"region"`
				} `json:"aws"`
			} `json:"platformStatus"`
		} `json:"status"`
	}

	mustDecode(t, resp.Body, &infra)

	return infra.Status.Platform, infra.Spec.PlatformSpec.Type, infra.Status.PlatformStatus.AWS.Region
}

// TestOpenShift_SetInfrastructurePlatform: a ROSA or ARO cluster reports the
// cloud it runs on in config.openshift.io Infrastructure, not "None".
func TestOpenShift_SetInfrastructurePlatform(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	uid, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	base := ts.URL + "/k8s/" + uid

	if p, spec, _ := getInfrastructure(t, base); p != "None" || spec != "None" {
		t.Fatalf("fresh cluster platform = %q/%q, want None", p, spec)
	}

	api.SetInfrastructurePlatform(uid, "AWS", "eu-west-1")

	if p, spec, region := getInfrastructure(t, base); p != "AWS" || spec != "AWS" || region != "eu-west-1" {
		t.Errorf("after SetInfrastructurePlatform: platform %q spec %q region %q, want AWS/AWS/eu-west-1", p, spec, region)
	}

	// An unknown cluster is a no-op, not a panic.
	api.SetInfrastructurePlatform("missing", "AWS", "x")
}
