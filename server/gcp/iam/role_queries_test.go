package iam_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
)

// roleLists are the paths of the methods that list roles with query parameters.
func roleLists() []string {
	return []string{"/v1/roles", "/v1/projects/" + testProject + "/roles", "/v1/organizations/475012345678/roles"}
}

// TestInvalidShowDeletedIsRejected pins GCP-078.
func TestInvalidShowDeletedIsRejected(t *testing.T) {
	svc := newSDKService(t)

	for _, path := range roleLists() {
		code, out := iamCall(t, svc, http.MethodGet, path+"?pageSize=1&showDeleted=sometimes", "", "")
		requireErrorBody(t, code, out, `Invalid value at 'show_deleted' (TYPE_BOOL), "sometimes"`)

		for _, value := range []string{"true", "false", "True", "1", ""} {
			if code, out = iamCall(t, svc, http.MethodGet, path+"?pageSize=1&showDeleted="+value, "", ""); code != http.StatusOK {
				t.Errorf("%s showDeleted=%q = HTTP %d %v", path, value, code, out)
			}
		}
	}
}

// TestInvalidRoleViewIsRejected pins GCP-077.
func TestInvalidRoleViewIsRejected(t *testing.T) {
	svc := newSDKService(t)
	want := `Invalid value at 'view' (type.googleapis.com/google.iam.admin.v1.RoleView), "DETAILS"`

	for _, path := range roleLists() {
		code, out := iamCall(t, svc, http.MethodGet, path+"?pageSize=1&view=DETAILS", "", "")
		requireErrorBody(t, code, out, want)

		for _, view := range []string{"BASIC", "FULL", ""} {
			if code, out = iamCall(t, svc, http.MethodGet, path+"?pageSize=1&view="+view, "", ""); code != http.StatusOK {
				t.Errorf("%s view=%q = HTTP %d %v", path, view, code, out)
			}
		}
	}

	query := func(view string) (int, map[string]any) {
		return iamCall(t, svc, http.MethodPost, "/v1/roles:queryGrantableRoles",
			`{"fullResourceName":"//cloudresourcemanager.googleapis.com/projects/`+testProject+`","pageSize":1,"view":"`+view+`"}`, "")
	}

	code, out := query("DETAILS")
	requireErrorBody(t, code, out, want)

	if code, out = query("FULL"); code != http.StatusOK {
		t.Errorf("queryGrantableRoles view FULL = HTTP %d %v", code, out)
	}
}

// TestPageTokenIsBoundToItsRequest pins GCP-081: a page token continues only
// the list it came from, though the page size may change.
func TestPageTokenIsBoundToItsRequest(t *testing.T) {
	svc := newSDKService(t)
	other := "projects/other-project"

	for _, parent := range []string{"projects/" + testProject, other} {
		for i := range 3 {
			if _, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
				RoleId: fmt.Sprintf("paged_%d", i),
				Role:   &iamv1.Role{Title: "paged", IncludedPermissions: []string{"storage.buckets.get"}},
			}).Do(); err != nil {
				t.Fatalf("create role: %v", err)
			}

			if _, err := svc.Projects.ServiceAccounts.Create(parent, &iamv1.CreateServiceAccountRequest{
				AccountId: fmt.Sprintf("paged-%d", i),
			}).Do(); err != nil {
				t.Fatalf("create account: %v", err)
			}
		}
	}

	get := func(path string) func(string) (int, map[string]any) {
		return func(params string) (int, map[string]any) {
			return iamCall(t, svc, http.MethodGet, path+"?"+params, "", "")
		}
	}

	// Each case lists with from, then sends its token to a request that differs.
	project := "/v1/projects/" + testProject
	for _, tc := range []struct {
		name     string
		from, to func(string) (int, map[string]any)
		params   string // extra parameters of the second request
	}{
		{"predefined roles view", get("/v1/roles"), get("/v1/roles"), "&view=FULL"},
		{"project roles view", get(project + "/roles"), get(project + "/roles"), "&view=FULL"},
		{"project roles showDeleted", get(project + "/roles"), get(project + "/roles"), "&showDeleted=true"},
		{"another project's roles", get(project + "/roles"), get("/v1/" + other + "/roles"), ""},
		{"predefined to project roles", get("/v1/roles"), get(project + "/roles"), ""},
		{"another project's accounts", get(project + "/serviceAccounts"), get("/v1/" + other + "/serviceAccounts"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := tc.from("pageSize=1")
			token, _ := out["nextPageToken"].(string)

			if code != http.StatusOK || token == "" {
				t.Fatalf("first page = HTTP %d %v", code, out)
			}

			query := "pageToken=" + url.QueryEscape(token)

			code, out = tc.to("pageSize=1&" + query + tc.params)
			requireErrorBody(t, code, out, fmt.Sprintf(
				"Invalid value for page_token: %q. Except for page_size, all arguments must match the call that returned the token.", token))

			if code, out = tc.from("pageSize=2&" + query); code != http.StatusOK {
				t.Errorf("same list with another page size = HTTP %d %v", code, out)
			}
		})
	}

	post := func(path, resource, token, extra string) (int, map[string]any) {
		return iamCall(t, svc, http.MethodPost, path, `{"fullResourceName":"//cloudresourcemanager.googleapis.com/`+resource+
			`","pageSize":1,"pageToken":"`+token+`"`+extra+`}`, "")
	}

	for _, path := range []string{"/v1/roles:queryGrantableRoles", "/v1/permissions:queryTestablePermissions"} {
		_, out := post(path, "projects/"+testProject, "", "")
		token, _ := out["nextPageToken"].(string)

		if code, got := post(path, other, token, ""); code != http.StatusBadRequest {
			t.Errorf("%s with another resource's token = HTTP %d %v", path, code, got)
		}

		if code, got := post(path, "projects/"+testProject, token, ""); code != http.StatusOK {
			t.Errorf("%s with its own token = HTTP %d %v", path, code, got)
		}
	}

	_, out := post("/v1/roles:queryGrantableRoles", "projects/"+testProject, "", "")
	token, _ := out["nextPageToken"].(string)

	if code, got := post("/v1/roles:queryGrantableRoles", "projects/"+testProject, token, `,"view":"FULL"`); code != http.StatusBadRequest {
		t.Errorf("queryGrantableRoles with another view's token = HTTP %d %v", code, got)
	}
}

// TestMalformedFullResourceNameIsRejected pins GCP-080.
func TestMalformedFullResourceNameIsRejected(t *testing.T) {
	svc := newSDKService(t)

	for _, path := range []string{"/v1/roles:queryGrantableRoles", "/v1/permissions:queryTestablePermissions"} {
		call := func(name string) (int, map[string]any) {
			return iamCall(t, svc, http.MethodPost, path, `{"fullResourceName":"`+name+`","pageSize":1}`, "")
		}

		for _, name := range []string{
			"not-a-resource",
			"projects/" + testProject,
			"cloudresourcemanager.googleapis.com/projects/" + testProject,
			"https://cloudresourcemanager.googleapis.com/projects/" + testProject,
			"//projects/" + testProject,
			"//cloudresourcemanager.googleapis.com",
			"//cloudresourcemanager.googleapis.com/",
			"//cloudresourcemanager.googleapis.com/projects",
			"//cloudresourcemanager.googleapis.com/projects/",
			"//compute.googleapis.com/projects//zones/z/instances/i",
			"///projects/" + testProject,
		} {
			code, out := call(name)
			requireErrorBody(t, code, out, `Invalid value for full_resource_name: "`+name+`". It must be a full resource name, `+
				"for example //cloudresourcemanager.googleapis.com/projects/my-project.")
		}

		for _, name := range []string{
			"//cloudresourcemanager.googleapis.com/projects/example.com:my-project",
			"//cloudresourcemanager.googleapis.com/organizations/123",
			"//cloudbilling.googleapis.com/billingAccounts/012345-567890-ABCDEF",
			"//storage.googleapis.com/projects/_/buckets/media/objects/a//b.txt",
			"//iap.googleapis.com/projects/123/iap_web/compute/services/web",
		} {
			if code, out := call(name); code != http.StatusOK {
				t.Errorf("%s %s = HTTP %d %v", path, name, code, out)
			}
		}
	}
}

// grantableOn returns the names of every role grantable on a resource.
func grantableOn(t *testing.T, svc *iamv1.Service, resource string) map[string]bool {
	t.Helper()

	names := map[string]bool{}

	err := svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{FullResourceName: resource, PageSize: 2000}).
		Pages(context.Background(), func(p *iamv1.QueryGrantableRolesResponse) error {
			for _, r := range p.Roles {
				names[r.Name] = true

				if len(r.IncludedPermissions) != 0 {
					t.Errorf("BASIC view of %s carries permissions", r.Name)
				}
			}

			return nil
		})
	if err != nil {
		t.Fatalf("queryGrantableRoles %s: %v", resource, err)
	}

	return names
}

// TestQueryGrantableRolesMatchesResourceType pins GCP-079: a role is grantable
// when it has a permission for the resource type or for a type below it.
func TestQueryGrantableRolesMatchesResourceType(t *testing.T) {
	svc := newSDKService(t)
	parent := "projects/" + testProject
	saRole, instanceRole := parent+"/roles/saRole", createMaskRole(t, svc, parent)

	if _, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "saRole",
		Role:   &iamv1.Role{Title: "sa", IncludedPermissions: []string{"iam.serviceAccounts.get"}},
	}).Do(); err != nil {
		t.Fatalf("create role: %v", err)
	}

	const (
		objectViewer = "roles/storage.objectViewer"
		instances    = "roles/compute.instanceAdmin.v1"
		saUser       = "roles/iam.serviceAccountUser"
		keyAdmin     = "roles/iam.serviceAccountKeyAdmin"
		subscriber   = "roles/pubsub.subscriber"
		wiPoolAdmin  = "roles/iam.workloadIdentityPoolAdmin"
	)

	for _, tc := range []struct {
		resource  string
		want, not []string
	}{
		{
			"//iam.googleapis.com/" + newSA(t, svc, "grantable-sa").Name,
			[]string{saUser, keyAdmin, "roles/owner", saRole},
			[]string{objectViewer, instances, wiPoolAdmin, instanceRole},
		},
		{
			"//storage.googleapis.com/projects/_/buckets/media",
			[]string{objectViewer, "roles/storage.admin"},
			[]string{instances, saUser},
		},
		{
			"//compute.googleapis.com/" + parent + "/zones/us-central1-a/instances/vm-1",
			[]string{instances, "roles/compute.admin", instanceRole},
			[]string{objectViewer, saUser, "roles/compute.publicIpAdmin", saRole},
		},
		{
			"//cloudresourcemanager.googleapis.com/" + parent,
			[]string{objectViewer, instances, saUser, subscriber, saRole, instanceRole},
			nil,
		},
		{
			"//iam.googleapis.com/" + parent + "/serviceAccounts/x@y.iam.gserviceaccount.com/keys/k",
			[]string{keyAdmin},
			[]string{objectViewer, "roles/iam.serviceAccountTokenCreator", saRole},
		},
		{
			"//compute.googleapis.com/" + parent + "/global/networks/default",
			[]string{"roles/compute.networkAdmin"},
			[]string{objectViewer, instanceRole},
		},
		{
			"//cloudbilling.googleapis.com/billingAccounts/012345-567890-ABCDEF",
			[]string{"roles/billing.viewer"},
			[]string{objectViewer, instances, saRole},
		},
		{
			"//cloudresourcemanager.googleapis.com/folders/123",
			[]string{objectViewer, instances, saUser},
			[]string{saRole},
		},
		{
			"//dataplex.googleapis.com/" + parent + "/locations/us-central1/lakes/lake",
			[]string{"roles/dataplex.dataReader", "roles/dataplex.metadataReader", "roles/dataplex.developer"},
			[]string{"roles/dataplex.contentViewer", "roles/storage.objectViewer"},
		},
		{
			"//dataplex.googleapis.com/" + parent + "/locations/us-central1/lakes/lake/zones/raw",
			[]string{"roles/dataplex.dataReader", "roles/dataplex.metadataReader"},
			[]string{"roles/dataplex.developer"},
		},
		{
			"//datacatalog.googleapis.com/" + parent + "/locations/us-central1/taxonomies/42",
			[]string{"roles/datacatalog.categoryFineGrainedReader", "roles/datacatalog.categoryAdmin"},
			[]string{"roles/datacatalog.tagTemplateViewer"},
		},
		{
			"//datacatalog.googleapis.com/" + parent + "/locations/us-central1/entryGroups/eg",
			[]string{"roles/datacatalog.glossaryUser"},
			[]string{"roles/datacatalog.categoryFineGrainedReader"},
		},
		{
			"//logging.googleapis.com/" + parent + "/locations/us-central1/buckets/logs",
			[]string{"roles/logging.viewAccessor", "roles/logging.linkViewer", "roles/logging.bucketWriter"},
			[]string{"roles/logging.logWriter"},
		},
		{
			"//workflows.googleapis.com/" + parent + "/locations/us-central1/workflows/wf",
			[]string{"roles/workflows.invoker", "roles/workflows.viewer"},
			[]string{"roles/run.invoker"},
		},
		{
			"//clouddeploy.googleapis.com/" + parent + "/locations/us-central1/deliveryPipelines/web",
			[]string{"roles/clouddeploy.approver"},
			[]string{"roles/clouddeploy.policyAdmin"},
		},
		{
			"//beyondcorp.googleapis.com/" + parent + "/locations/us-central1/securityGateways/gw",
			[]string{"roles/beyondcorp.sgApplicationUser", "roles/beyondcorp.upstreamAccess"},
			[]string{"roles/beyondcorp.subscriptionViewer"},
		},
		{
			"//aiplatform.googleapis.com/" + parent + "/locations/us-central1/reasoningEngines/7",
			[]string{"roles/aiplatform.sessionUser", "roles/aiplatform.memoryUser"},
			[]string{"roles/aiplatform.tensorboardWebAppUser"},
		},
		{
			"//connectors.googleapis.com/" + parent + "/locations/us-central1/connections/c",
			[]string{"roles/connectors.eventSubscriptionAdmin"},
			[]string{"roles/connectors.managedZoneViewer"},
		},
		{
			"//dataform.googleapis.com/" + parent + "/locations/us-central1/repositories/r",
			[]string{"roles/dataform.codeScheduler"},
			[]string{"roles/dataform.teamFolderCreator"},
		},
		{
			"//visionai.googleapis.com/" + parent + "/locations/us-central1/clusters/c",
			[]string{"roles/visionai.streamViewer", "roles/visionai.analysisViewer"},
			[]string{"roles/visionai.operatorViewer"},
		},
		{
			"//workstations.googleapis.com/" + parent + "/locations/us-central1/workstationClusters/c",
			[]string{"roles/workstations.policyAdmin"},
			[]string{"roles/workstations.operationViewer"},
		},
		{
			"//workstations.googleapis.com/" + parent + "/locations/us-central1/workstationClusters/c/workstationConfigs/w",
			[]string{"roles/workstations.policyAdmin", "roles/workstations.user"},
			[]string{"roles/workstations.operationViewer"},
		},
		{
			"//networkconnectivity.googleapis.com/" + parent + "/locations/global/hubs/h",
			[]string{"roles/networkconnectivity.groupUser"},
			[]string{"roles/networkconnectivity.serviceClassUser"},
		},
		{
			"//iam.googleapis.com/locations/global/workforcePools/staff",
			[]string{"roles/iam.scimSyncer"},
			[]string{"roles/iam.oauthClientViewer"},
		},
		{
			"//securitycenter.googleapis.com/organizations/475012345678/sources/5",
			[]string{"roles/securitycenter.externalSystemsEditor", "roles/securitycenter.findingsStateSetter"},
			[]string{"roles/securitycenter.muteConfigsViewer"},
		},
		{
			"//cloudresourcemanager.googleapis.com/tagKeys/281480000000001",
			[]string{"roles/resourcemanager.tagHoldAdmin", "roles/resourcemanager.tagUser"},
			[]string{"roles/resourcemanager.folderCreator"},
		},
		{
			"//cloudresourcemanager.googleapis.com/tagValues/281480000000002",
			[]string{"roles/resourcemanager.tagHoldAdmin", "roles/resourcemanager.tagUser"},
			[]string{"roles/resourcemanager.folderCreator"},
		},
		{
			"//gkehub.googleapis.com/" + parent + "/locations/global/memberships/m",
			[]string{"roles/gkehub.scopeViewer", "roles/gkehub.viewer"},
			[]string{objectViewer},
		},
		{
			"//apigee.googleapis.com/organizations/" + testProject + "/environments/prod",
			[]string{"roles/apigee.deploymentInvoker"},
			[]string{"roles/apigee.portalAdmin"},
		},
		{
			"//aiplatform.googleapis.com/" + parent + "/locations/us-central1/featureGroups/g",
			[]string{"roles/aiplatform.featurestoreUser"},
			[]string{"roles/aiplatform.tensorboardWebAppUser"},
		},
		{
			"//discoveryengine.googleapis.com/" + parent + "/locations/global/collections/c",
			[]string{"roles/discoveryengine.agentAdmin", "roles/discoveryengine.viewer"},
			[]string{"roles/discoveryengine.notebookEditor"},
		},
		{
			"//discoveryengine.googleapis.com/" + parent + "/locations/global/collections/c/engines/e",
			[]string{"roles/discoveryengine.agentAdmin", "roles/discoveryengine.viewer"},
			[]string{"roles/discoveryengine.notebookEditor"},
		},
		{
			"//discoveryengine.googleapis.com/" + parent + "/locations/global/collections/c/dataStores/d",
			[]string{"roles/discoveryengine.viewer"},
			[]string{"roles/discoveryengine.agentAdmin", "roles/discoveryengine.notebookEditor"},
		},
		{
			"//proximitybeacon.googleapis.com/beacons/3!0123",
			[]string{"roles/proximitybeacon.attachmentViewer"},
			[]string{objectViewer},
		},
	} {
		got := grantableOn(t, svc, tc.resource)

		for _, name := range tc.want {
			if !got[name] {
				t.Errorf("%s: %s is missing", tc.resource, name)
			}
		}

		for _, name := range tc.not {
			if got[name] {
				t.Errorf("%s: %s is not grantable there", tc.resource, name)
			}
		}
	}
}

// TestCustomRoleRejectsEmptyPermission pins GCP-056: an empty permission is
// invalid itself and does not hide the ones after it.
func TestCustomRoleRejectsEmptyPermission(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	for _, perms := range []string{`["","nonsense"]`, `[""]`, `["storage.buckets.get",""]`} {
		for _, parent := range []string{"projects/" + testProject, "organizations/475012345678"} {
			code, out := iamCall(t, svc, http.MethodPost, "/v1/"+parent+"/roles",
				`{"roleId":"empty_perm","role":{"title":"Archive viewer","includedPermissions":`+perms+`}}`, "")
			requireErrorBody(t, code, out, `Permission "" is not valid.`)
		}

		code, out := iamCall(t, svc, http.MethodPatch, "/v1/"+name+"?updateMask=includedPermissions",
			`{"includedPermissions":`+perms+`}`, "")
		requireErrorBody(t, code, out, `Permission "" is not valid.`)
	}

	got, err := svc.Projects.Roles.Get(name).Do()
	if err != nil || strings.Join(got.IncludedPermissions, ",") != "compute.instances.get,compute.instances.list" {
		t.Fatalf("role after rejected patches = %+v, err %v", got, err)
	}

	// A role without permissions stays valid.
	if code, out := iamCall(t, svc, http.MethodPost, "/v1/projects/"+testProject+"/roles",
		`{"roleId":"no_perms","role":{"title":"No permissions","includedPermissions":[]}}`, ""); code != http.StatusOK {
		t.Fatalf("role without permissions = HTTP %d %v", code, out)
	}
}
