package gcp_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	lroLoc    = "projects/demo/locations/us-central1/"
	lroGlobal = "projects/demo/locations/global/"
)

// lroCase creates and deletes one resource of a service whose mutations return
// a long-running operation. Each {path, body} in before is posted first.
type lroCase struct {
	name       string
	collection string // resource name of the collection, with a trailing slash
	idParam    string // the create query parameter that carries the id
	body       string
	metaType   string // google.cloud.<metaType>.OperationMetadata
	before     [][2]string
}

func (c *lroCase) resource() string { return c.collection + "res1" }

func (c *lroCase) createPath() string {
	return "/v1/" + c.collection[:len(c.collection)-1] + "?" + c.idParam + "=res1"
}

func lroCases() []lroCase {
	return []lroCase{
		{name: "workflows", collection: lroLoc + "workflows/", idParam: "workflowId", metaType: "workflows.v1",
			body: `{"sourceContents":"main:\n  steps:\n  - a:\n      return: 1\n"}`},
		{name: "datastream", collection: lroLoc + "connectionProfiles/", idParam: "connectionProfileId", metaType: "datastream.v1",
			body: `{"displayName":"p","gcsProfile":{"bucket":"b","rootPath":"/"}}`},
		{name: "certificatemanager", collection: lroGlobal + "dnsAuthorizations/", idParam: "dnsAuthorizationId",
			metaType: "certificatemanager.v1", body: `{"domain":"example.com"}`},
		{name: "privateca", collection: lroLoc + "caPools/", idParam: "caPoolId", metaType: "security.privateca.v1",
			body: `{"tier":"ENTERPRISE"}`},
		{name: "networkconnectivity", collection: lroGlobal + "hubs/", idParam: "hubId", metaType: "networkconnectivity.v1", body: `{}`},
		{name: "gkebackup", collection: lroLoc + "backupPlans/", idParam: "backupPlanId", metaType: "gkebackup.v1",
			body: `{"cluster":"` + lroLoc + `clusters/c1"}`},
		{name: "gkehub", collection: lroGlobal + "memberships/", idParam: "membershipId", metaType: "gkehub.v1", body: `{}`},
		{name: "dataplex", collection: lroLoc + "lakes/", idParam: "lakeId", metaType: "dataplex.v1", body: `{}`},
		{name: "metastore", collection: lroLoc + "services/", idParam: "serviceId", metaType: "metastore.v1", body: `{"tier":"DEVELOPER"}`},
		{name: "cloudids", collection: lroLoc + "endpoints/", idParam: "endpointId", metaType: "ids.v1",
			body: `{"network":"projects/demo/global/networks/default","severity":"HIGH"}`},
		{name: "backupdr", collection: lroLoc + "backupVaults/", idParam: "backupVaultId", metaType: "backupdr.v1",
			body: `{"backupMinimumEnforcedRetentionDuration":"86400s"}`},
		{name: "clouddeploy", collection: lroLoc + "deliveryPipelines/", idParam: "deliveryPipelineId", metaType: "deploy.v1", body: `{}`},
		{name: "datafusion", collection: lroLoc + "instances/", idParam: "instanceId", metaType: "datafusion.v1", body: `{"type":"BASIC"}`},
		{name: "apigateway", collection: lroGlobal + "apis/", idParam: "apiId", metaType: "apigateway.v1", body: `{}`},
		{name: "composer", collection: lroLoc + "environments/", idParam: "unused", metaType: "orchestration.airflow.service.v1",
			body: `{"name":"` + lroLoc + `environments/res1"}`},
		{name: "vpcaccess", collection: lroLoc + "connectors/", idParam: "connectorId", metaType: "vpcaccess.v1",
			body: `{"network":"default","ipCidrRange":"10.8.0.0/28","minInstances":2,"maxInstances":3}`},
		{name: "securesourcemanager", collection: lroLoc + "instances/", idParam: "instanceId", metaType: "securesourcemanager.v1",
			body: `{"labels":{"a":"b"}}`},
		{name: "securesourcemanager branch rule", collection: lroLoc + "repositories/res1/branchRules/", idParam: "branchRuleId",
			metaType: "securesourcemanager.v1", body: `{"includePattern":"main"}`,
			before: [][2]string{
				{"/v1/" + lroLoc + "instances?instanceId=inst1", `{"labels":{"a":"b"}}`},
				{"/v1/" + lroLoc + "repositories?repositoryId=res1", `{"instance":"` + lroLoc + `instances/inst1"}`},
			}},
	}
}

// lroOperation is the part of google.longrunning.Operation the tests read.
type lroOperation struct {
	Name     string         `json:"name"`
	Done     bool           `json:"done"`
	Error    any            `json:"error"`
	Metadata map[string]any `json:"metadata"`
	Response map[string]any `json:"response"`
}

func callLRO(t *testing.T, ts *httptest.Server, method, path, body string) lroOperation {
	t.Helper()

	code, raw := do(t, ts, method, path, body)
	if code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, code, raw)
	}

	var op lroOperation
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		t.Fatalf("%s %s: decode %s: %v", method, path, raw, err)
	}

	return op
}

// TestDeleteOperationsCarryEmptyResponse: a finished delete operation carries
// google.protobuf.Empty as its response, in the delete reply and in a poll. A
// generated client's Wait fails on a done operation with neither a response
// nor an error.
func TestDeleteOperationsCarryEmptyResponse(t *testing.T) {
	const empty = "type.googleapis.com/google.protobuf.Empty"

	check := func(t *testing.T, ts *httptest.Server, deletePath string) {
		t.Helper()

		op := callLRO(t, ts, http.MethodDelete, deletePath, "")
		for from, got := range map[string]lroOperation{"reply": op, "poll": callLRO(t, ts, http.MethodGet, "/v1/"+op.Name, "")} {
			if !got.Done || got.Error != nil || got.Response["@type"] != empty {
				t.Errorf("%s of DELETE %s = %+v, want done with response %s", from, deletePath, got, empty)
			}
		}
	}

	for _, tc := range lroCases() {
		t.Run(tc.name, func(t *testing.T) {
			ts := fullServer(t)
			createLRO(t, ts, &tc)
			check(t, ts, "/v1/"+tc.resource())
		})
	}

	t.Run("apigateway v1beta", func(t *testing.T) {
		ts := fullServer(t)
		callLRO(t, ts, http.MethodPost, "/v1beta/"+lroGlobal+"apis?apiId=res1", `{}`)

		op := callLRO(t, ts, http.MethodDelete, "/v1beta/"+lroGlobal+"apis/res1", "")
		if got := callLRO(t, ts, http.MethodGet, "/v1beta/"+op.Name, ""); got.Response["@type"] != empty {
			t.Errorf("v1beta poll = %+v, want response %s", got, empty)
		}
	})

	t.Run("accesscontextmanager", func(t *testing.T) {
		ts := fullServer(t)

		op := callLRO(t, ts, http.MethodPost, "/v1/accessPolicies", `{"parent":"organizations/123","title":"p"}`)
		policy, _ := op.Response["name"].(string)

		callLRO(t, ts, http.MethodPost, "/v1/"+policy+"/accessLevels",
			`{"name":"`+policy+`/accessLevels/lvl","title":"l","basic":{"conditions":[{"ipSubnetworks":["10.0.0.0/8"]}]}}`)

		check(t, ts, "/v1/"+policy+"/accessLevels/lvl")
		check(t, ts, "/v1/"+policy)
	})
}

// createLRO creates c's resource, after what it needs, and returns the operation.
func createLRO(t *testing.T, ts *httptest.Server, c *lroCase) lroOperation {
	t.Helper()

	for _, req := range c.before {
		if code, body := do(t, ts, http.MethodPost, req[0], req[1]); code != http.StatusOK {
			t.Fatalf("POST %s = %d %s", req[0], code, body)
		}
	}

	return callLRO(t, ts, http.MethodPost, c.createPath(), c.body)
}

// wantLROMetadata is what a service's OperationMetadata reports for one mutation.
// Most services name a verb; Composer and Serverless VPC Access have their own
// messages.
func wantLROMetadata(c *lroCase, verb string) map[string]any {
	want := map[string]any{"@type": "type.googleapis.com/google.cloud." + c.metaType + ".OperationMetadata"}

	switch c.name {
	case "composer":
		want["operationType"], want["resource"], want["state"] = strings.ToUpper(verb), c.resource(), "SUCCEEDED"
	case "vpcaccess":
		method := map[string]string{"create": "CreateConnector", "update": "UpdateConnector", "delete": "DeleteConnector"}[verb]
		want["method"], want["target"] = "google.cloud.vpcaccess.v1.Connectors."+method, c.resource()
	default:
		want["verb"], want["target"], want["apiVersion"] = verb, c.resource(), "v1"
	}

	return want
}

// TestOperationsCarryMetadata: every operation carries its service's
// OperationMetadata with the emulator clock's create and end time, in the
// mutating reply and in a poll.
func TestOperationsCarryMetadata(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	for _, tc := range lroCases() {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(
				cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(config.NewFakeClock(now))))))
			t.Cleanup(ts.Close)

			create := createLRO(t, ts, &tc)
			// The delete runs last; the create's own operation must not change.
			del := callLRO(t, ts, http.MethodDelete, "/v1/"+tc.resource(), "")

			for verb, op := range map[string]lroOperation{"create": create, "delete": del} {
				want := wantLROMetadata(&tc, verb)
				want["createTime"], want["endTime"] = "2026-03-04T05:06:07Z", "2026-03-04T05:06:07Z"

				if !reflect.DeepEqual(op.Metadata, want) {
					t.Errorf("%s reply metadata = %v, want %v", verb, op.Metadata, want)
				}

				if got := callLRO(t, ts, http.MethodGet, "/v1/"+op.Name, "").Metadata; !reflect.DeepEqual(got, want) {
					t.Errorf("%s poll metadata = %v, want %v", verb, got, want)
				}
			}
		})
	}

	// apiVersion is the version that started the operation, on either poll
	// path. The @type stays in the proto package of the poll.
	t.Run("apigateway start version", func(t *testing.T) {
		ts := fullServer(t)

		for start, id := range map[string]string{"v1": "res1", "v1beta": "res2"} {
			api := "/" + start + "/" + lroGlobal + "apis"
			ops := map[string]lroOperation{
				"create": callLRO(t, ts, http.MethodPost, api+"?apiId="+id, `{}`),
				"patch":  callLRO(t, ts, http.MethodPatch, api+"/"+id+"?updateMask=displayName", `{"displayName":"n"}`),
				"delete": callLRO(t, ts, http.MethodDelete, api+"/"+id, ""),
			}

			for verb, op := range ops {
				if op.Metadata["apiVersion"] != start {
					t.Errorf("%s %s reply metadata = %v", start, verb, op.Metadata)
				}

				for _, poll := range []string{"v1", "v1beta"} {
					got := callLRO(t, ts, http.MethodGet, "/"+poll+"/"+op.Name, "").Metadata
					wantType := "type.googleapis.com/google.cloud.apigateway." + poll + ".OperationMetadata"

					if got["apiVersion"] != start || got["@type"] != wantType {
						t.Errorf("%s %s polled at %s: metadata = %v", start, verb, poll, got)
					}
				}
			}
		}
	})
}
