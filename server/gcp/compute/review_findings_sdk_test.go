package compute_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const reviewBase = "/compute/v1/projects/p1"

func reviewServer(t *testing.T) *httptest.Server {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1", "p2", testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Compute: cloud.GCE, Networking: cloud.VPC, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	return ts
}

func expectCode(t *testing.T, ts *httptest.Server, want int, method, path, body string) map[string]any {
	t.Helper()

	code, out := restCall(t, ts, method, path, body)
	if code != want {
		t.Fatalf("%s %s %s: code=%d want %d (%v)", method, path, body, code, want, out)
	}

	return out
}

// errorMessage returns error.message of a Compute Engine error body.
func errorMessage(out map[string]any) string {
	body, _ := out["error"].(map[string]any)
	msg, _ := body["message"].(string)

	return msg
}

func toJSON(t *testing.T, v any) string {
	t.Helper()

	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func TestGCEInstanceUpdateRejectsStaleAndSilentChanges(t *testing.T) {
	ts := reviewServer(t)
	vm := zonesBase + "/instances/vm"

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances", `{"name":"vm","machineType":"e2-small",
		"disks":[{"boot":true,"initializeParams":{}}],"networkInterfaces":[{"network":"global/networks/default"}]}`)

	stale := expectCode(t, ts, 200, http.MethodGet, vm, "")
	expectCode(t, ts, 200, http.MethodPost, vm+"/setMetadata", `{"items":[{"key":"k","value":"NEW"}]}`)
	expectCode(t, ts, 412, http.MethodPut, vm, toJSON(t, stale))

	fresh := expectCode(t, ts, 200, http.MethodGet, vm, "")
	if !strings.Contains(toJSON(t, fresh["metadata"]), "NEW") {
		t.Fatalf("metadata lost: %v", fresh["metadata"])
	}

	noFingerprint := expectCode(t, ts, 200, http.MethodGet, vm, "")
	delete(noFingerprint, "fingerprint")
	expectCode(t, ts, 400, http.MethodPut, vm, toJSON(t, noFingerprint))

	expectCode(t, ts, 200, http.MethodPut, vm, toJSON(t, fresh))

	for field, value := range map[string]any{
		"disks":             []any{},
		"networkInterfaces": []any{map[string]any{"network": "global/networks/other"}},
		"hostname":          "a.example.com",
	} {
		body := expectCode(t, ts, 200, http.MethodGet, vm, "")
		body[field] = value
		expectCode(t, ts, 400, http.MethodPut, vm+"?mostDisruptiveAllowedAction=RESTART", toJSON(t, body))
	}

	// A live change of the maintenance behaviour needs RESTART.
	body := expectCode(t, ts, 200, http.MethodGet, vm, "")
	body["scheduling"] = map[string]any{"onHostMaintenance": "TERMINATE"}
	expectCode(t, ts, 400, http.MethodPut, vm, toJSON(t, body))
	expectCode(t, ts, 200, http.MethodPut, vm+"?mostDisruptiveAllowedAction=RESTART", toJSON(t, body))

	// Omitted scheduling falls back to the defaults.
	body = expectCode(t, ts, 200, http.MethodGet, vm, "")
	delete(body, "scheduling")
	expectCode(t, ts, 200, http.MethodPut, vm+"?mostDisruptiveAllowedAction=RESTART", toJSON(t, body))

	sched := expectCode(t, ts, 200, http.MethodGet, vm, "")["scheduling"]
	if !strings.Contains(toJSON(t, sched), `"MIGRATE"`) {
		t.Errorf("scheduling=%v want the default", sched)
	}
}

func TestGCEInstanceFromSourceTemplate(t *testing.T) {
	ts := reviewServer(t)

	for _, scope := range []string{"/global", "/regions/us-central1"} {
		name := "it-" + strings.TrimPrefix(scope, "/")[:6]
		expectCode(t, ts, 200, http.MethodPost, reviewBase+scope+"/instanceTemplates",
			`{"name":"`+name+`","properties":{"machineType":"n2-standard-2","labels":{"from":"tmpl"},
			"disks":[{"boot":true,"autoDelete":true,"initializeParams":{"sourceImage":"projects/debian-cloud/global/images/family/debian-12"}}],
			"networkInterfaces":[{"network":"global/networks/default"}],"metadata":{"items":[{"key":"a","value":"b"}]}}}`)

		ref := "projects/p1" + scope + "/instanceTemplates/" + name
		vm := "vm-" + name
		expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances?sourceInstanceTemplate="+ref,
			`{"name":"`+vm+`","labels":{"own":"yes"}}`)

		got := expectCode(t, ts, 200, http.MethodGet, zonesBase+"/instances/"+vm, "")
		text := toJSON(t, got)

		for _, want := range []string{"n2-standard-2", `"own":"yes"`, `"key":"a"`} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: missing %s in %s", scope, want, text)
			}
		}

		if strings.Contains(text, `"from":"tmpl"`) {
			t.Errorf("%s: labels merged instead of replaced", scope)
		}
	}

	expectCode(t, ts, 404, http.MethodPost, zonesBase+"/instances?sourceInstanceTemplate=global/instanceTemplates/nope",
		`{"name":"x"}`)
}

func TestGCECrossProjectSources(t *testing.T) {
	ts := reviewServer(t)
	other := "/compute/v1/projects/p2"

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks", `{"name":"src","sizeGb":"30"}`)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks/src/createSnapshot", `{"name":"snap"}`)
	expectCode(t, ts, 200, http.MethodPost, globalBase+"/images",
		`{"name":"img","family":"fam","sourceDisk":"zones/us-central1-a/disks/src"}`)

	for i, body := range []string{
		`"sourceDisk":"projects/p1/zones/us-central1-a/disks/src"`,
		`"sourceSnapshot":"projects/p1/global/snapshots/snap"`,
		`"sourceImage":"projects/p1/global/images/img"`,
		`"sourceImage":"projects/p1/global/images/family/fam"`,
	} {
		name := fmt.Sprintf("copy%d", i)
		expectCode(t, ts, 200, http.MethodPost, other+"/global/images", `{"name":"`+name+`",`+body+`}`)

		if got := expectCode(t, ts, 200, http.MethodGet, other+"/global/images/"+name, ""); got["diskSizeGb"] != "30" {
			t.Errorf("%s diskSizeGb=%v want 30", name, got["diskSizeGb"])
		}

		disk := other + "/zones/us-central1-a/disks"
		expectCode(t, ts, 200, http.MethodPost, disk, `{"name":"d`+name+`","sourceImage":"global/images/`+name+`"}`)

		if got := expectCode(t, ts, 200, http.MethodGet, disk+"/d"+name, ""); got["sizeGb"] != "30" {
			t.Errorf("disk from %s sizeGb=%v want 30", name, got["sizeGb"])
		}
	}

	expectCode(t, ts, 404, http.MethodPost, other+"/global/images",
		`{"name":"bad","sourceSnapshot":"projects/p1/global/snapshots/nope"}`)
}

func TestGCEMoveInterfaceValidatesSubnetwork(t *testing.T) {
	ts := reviewServer(t)
	vm := zonesBase + "/instances/vm"

	expectCode(t, ts, 200, http.MethodPost, globalBase+"/networks", `{"name":"custom","autoCreateSubnetworks":false}`)
	expectCode(t, ts, 200, http.MethodPost, reviewBase+"/regions/us-central1/subnetworks",
		`{"name":"sub","network":"global/networks/custom","ipCidrRange":"10.9.0.0/24"}`)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances",
		`{"name":"vm","machineType":"e2-small","networkInterfaces":[{"network":"global/networks/default"}]}`)
	expectCode(t, ts, 200, http.MethodPost, vm+"/stop", "")

	move := func(want int, fields string) {
		t.Helper()

		nic := expectCode(t, ts, 200, http.MethodGet, vm, "")["networkInterfaces"].([]any)[0].(map[string]any)
		expectCode(t, ts, want, http.MethodPatch, vm+"/updateNetworkInterface?networkInterface=nic0",
			`{"fingerprint":"`+nic["fingerprint"].(string)+`",`+fields+`}`)
	}

	move(404, `"subnetwork":"regions/us-central1/subnetworks/nope"`)
	move(404, `"network":"global/networks/nope"`)
	move(400, `"subnetwork":"regions/europe-west1/subnetworks/sub"`)
	move(400, `"network":"global/networks/custom"`)
	move(200, `"subnetwork":"regions/us-central1/subnetworks/sub"`)

	nic := toJSON(t, expectCode(t, ts, 200, http.MethodGet, vm, "")["networkInterfaces"])
	if !strings.Contains(nic, "networks/custom") || !strings.Contains(nic, "10.9.0.") {
		t.Errorf("nic=%s", nic)
	}
}

func TestGCEInsertOnCustomNetworkNeedsSubnetwork(t *testing.T) {
	ts := reviewServer(t)

	expectCode(t, ts, 200, http.MethodPost, globalBase+"/networks", `{"name":"custom","autoCreateSubnetworks":false}`)
	expectCode(t, ts, 200, http.MethodPost, reviewBase+"/regions/us-central1/subnetworks",
		`{"name":"sub","network":"global/networks/custom","ipCidrRange":"10.9.0.0/24"}`)

	refused := toJSON(t, expectCode(t, ts, 400, http.MethodPost, zonesBase+"/instances",
		`{"name":"vm","machineType":"e2-small","networkInterfaces":[{"network":"global/networks/custom"}]}`))
	if !strings.Contains(refused, "Subnetwork should be specified for custom subnetmode network") {
		t.Errorf("answer = %s", refused)
	}

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances",
		`{"name":"vm","machineType":"e2-small","networkInterfaces":[{"subnetwork":"regions/us-central1/subnetworks/sub"}]}`)
}

func TestGCEManagedGroupVersionsReportCalculatedSize(t *testing.T) {
	ts := reviewServer(t)

	expectCode(t, ts, 200, http.MethodPost, globalBase+"/instanceTemplates", `{"name":"t","properties":{"machineType":"e2-small"}}`)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instanceGroupManagers",
		`{"name":"m","baseInstanceName":"m","targetSize":4,"versions":[
		{"name":"canary","instanceTemplate":"global/instanceTemplates/t","targetSize":{"percent":30}},
		{"name":"main","instanceTemplate":"global/instanceTemplates/t"}]}`)

	got := toJSON(t, expectCode(t, ts, 200, http.MethodGet, zonesBase+"/instanceGroupManagers/m", "")["versions"])
	for _, want := range []string{`"targetSize":{"calculated":2,"percent":30}`, `"targetSize":{"calculated":2}`} {
		if !strings.Contains(got, want) {
			t.Errorf("versions=%s missing %s", got, want)
		}
	}
}

func TestGCESourceTemplateMergePatch(t *testing.T) {
	ts := reviewServer(t)

	expectCode(t, ts, 200, http.MethodPost, globalBase+"/instanceTemplates", `{"name":"t","properties":{
		"machineType":"e2-small","tags":{"items":["a","b"]},"labels":{"keep":"1","drop":"1"},
		"scheduling":{"provisioningModel":"SPOT","instanceTerminationAction":"STOP","automaticRestart":false},
		"shieldedInstanceConfig":{"enableSecureBoot":true,"enableVtpm":true},
		"networkInterfaces":[{"network":"global/networks/default"}]}}`)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances?sourceInstanceTemplate=global/instanceTemplates/t",
		`{"name":"vm","tags":{"items":["c"]},"labels":{"own":"1"},
		"scheduling":{"onHostMaintenance":"TERMINATE"},"shieldedInstanceConfig":{"enableIntegrityMonitoring":false}}`)

	got := expectCode(t, ts, 200, http.MethodGet, zonesBase+"/instances/vm", "")

	for field, want := range map[string][]string{
		"scheduling":             {`"provisioningModel":"SPOT"`, `"instanceTerminationAction":"STOP"`, `"onHostMaintenance":"TERMINATE"`},
		"shieldedInstanceConfig": {`"enableSecureBoot":true`, `"enableIntegrityMonitoring":false`},
		"tags":                   {`"items":["c"]`},
		"labels":                 {`{"own":"1"}`},
	} {
		text := toJSON(t, got[field])
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s=%s missing %s", field, text, w)
			}
		}
	}
}

func TestGCEManagedGroupFixedVersionCappedAtGroupSize(t *testing.T) {
	ts := reviewServer(t)

	expectCode(t, ts, 200, http.MethodPost, globalBase+"/instanceTemplates", `{"name":"t","properties":{"machineType":"e2-small"}}`)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instanceGroupManagers",
		`{"name":"m","baseInstanceName":"m","targetSize":2,"versions":[
		{"name":"canary","instanceTemplate":"global/instanceTemplates/t","targetSize":{"fixed":5}},
		{"name":"main","instanceTemplate":"global/instanceTemplates/t"}]}`)

	got := toJSON(t, expectCode(t, ts, 200, http.MethodGet, zonesBase+"/instanceGroupManagers/m", "")["versions"])
	for _, want := range []string{`"targetSize":{"calculated":2,"fixed":5}`, `"targetSize":{"calculated":0}`} {
		if !strings.Contains(got, want) {
			t.Errorf("versions=%s missing %s", got, want)
		}
	}
}

func TestGCEInsertRejectsTooManyLabels(t *testing.T) {
	ts := reviewServer(t)

	labels := make([]string, 0, 65)
	for i := range 65 {
		labels = append(labels, fmt.Sprintf(`"k%d":"v"`, i))
	}

	body := `{"name":"vm","machineType":"zones/us-central1-a/machineTypes/e2-small","labels":{` + strings.Join(labels, ",") + `}}`
	expectCode(t, ts, 400, http.MethodPost, zonesBase+"/instances", body)

	body = `{"name":"vm","machineType":"zones/us-central1-a/machineTypes/e2-small","labels":{` + strings.Join(labels[:64], ",") + `}}`
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances", body)
}

// TestGCELabelFormat checks the label format on every verb that takes labels.
func TestGCELabelFormat(t *testing.T) {
	ts := reviewServer(t)

	const machine = `"machineType":"e2-micro",`

	disks, images, snaps, vms := zonesBase+"/disks", globalBase+"/images", globalBase+"/snapshots", zonesBase+"/instances"
	source := `"sourceDisk":"projects/p1/zones/us-central1-a/disks/base",`
	long := strings.Repeat("a", 63)

	expectCode(t, ts, 200, http.MethodPost, disks, `{"name":"base","sizeGb":"10"}`)
	expectCode(t, ts, 200, http.MethodPost, images, `{"name":"base",`+source+`"labels":{"env":"prod"}}`)
	expectCode(t, ts, 200, http.MethodPost, snaps, `{"name":"base",`+source+`"labels":{"env":"prod"}}`)
	expectCode(t, ts, 200, http.MethodPost, vms, `{"name":"base",`+machine+`"labels":{"env":"prod"}}`)

	verbs := []struct{ method, path, fields string }{
		{http.MethodPost, vms, `"name":"new",` + machine},
		{http.MethodPost, disks, `"name":"new",`},
		{http.MethodPost, images, `"name":"new",` + source},
		{http.MethodPost, snaps, `"name":"new",` + source},
		{http.MethodPost, disks + "/base/createSnapshot", `"name":"new2",`},
		{http.MethodPost, vms + "/base/setLabels", ""},
		{http.MethodPost, disks + "/base/setLabels", ""},
		{http.MethodPost, images + "/base/setLabels", ""},
		{http.MethodPost, snaps + "/base/setLabels", ""},
		{http.MethodPatch, images + "/base", ""},
	}

	for _, v := range verbs {
		for _, bad := range []string{
			`{"UPPER KEY!":"v"}`, `{"":"v"}`, `{"1a":"v"}`, `{"_a":"v"}`, `{"` + long + `a":"v"}`,
			`{"k":"bad value with spaces"}`, `{"k":"Upper"}`, `{"k":"` + long + `a"}`,
		} {
			expectCode(t, ts, 400, v.method, v.path, `{`+v.fields+`"labels":`+bad+`}`)
		}

		expectCode(t, ts, 200, v.method, v.path,
			`{`+v.fields+`"labels":{"env":"","équipe":"größe_1-a","`+long+`":"`+long+`","k":"1"}}`)
	}

	out := expectCode(t, ts, 400, http.MethodPost, vms+"/base/setLabels", `{"labels":{"UPPER KEY!":"v"}}`)
	if text := toJSON(t, out); !strings.Contains(text, "Invalid value for field 'labels': 'UPPER KEY!'") {
		t.Errorf("error does not name the label: %s", text)
	}

	body := expectCode(t, ts, 200, http.MethodGet, vms+"/base", "")
	body["labels"] = map[string]any{"Bad": "v"}
	expectCode(t, ts, 400, http.MethodPut, vms+"/base", toJSON(t, body))
}

// TestGCEDeletionProtectionParameter checks that setDeletionProtection refuses
// a value that is not a boolean and defaults to true without one.
func TestGCEDeletionProtectionParameter(t *testing.T) {
	ts := reviewServer(t)
	vm := zonesBase + "/instances/vm"

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances",
		`{"name":"vm","machineType":"e2-micro","deletionProtection":true}`)

	for _, step := range []struct {
		query string
		code  int
		want  bool
	}{
		{"?deletionProtection=banana", 400, true},
		{"?deletionProtection=false", 200, false},
		{"?deletionProtection=banana", 400, false},
		{"?deletionProtection=true", 200, true},
		{"?deletionProtection=false", 200, false},
		{"", 200, true},
	} {
		expectCode(t, ts, step.code, http.MethodPost, vm+"/setDeletionProtection"+step.query, "")

		if got, _ := expectCode(t, ts, 200, http.MethodGet, vm, "")["deletionProtection"].(bool); got != step.want {
			t.Errorf("after %q deletionProtection=%v want %v", step.query, got, step.want)
		}
	}
}

// TestGCEAIZonesDiskSizesAndPublicImages checks that an AI zone works when named
// but is not listed, that a persistent disk can be smaller than 10 GB, and that
// public images can be filtered by architecture.
func TestGCEAIZonesDiskSizesAndPublicImages(t *testing.T) {
	ts := reviewServer(t)
	const project = "/compute/v1/projects/p1"

	for _, path := range []string{"/zones", "/regions/us-central1"} {
		if text := toJSON(t, expectCode(t, ts, 200, http.MethodGet, project+path, "")); strings.Contains(text, "-ai1") {
			t.Errorf("GET %s lists an AI zone: %s", path, text)
		}
	}

	expectCode(t, ts, 200, http.MethodGet, project+"/zones/us-central1-ai1a", "")

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks", `{"name":"small","sizeGb":"5"}`)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks/small/resize", `{"sizeGb":"6"}`)
	expectCode(t, ts, 400, http.MethodPost, zonesBase+"/disks", `{"name":"none","sizeGb":"0"}`)
	expectCode(t, ts, 400, http.MethodPost, zonesBase+"/instances",
		`{"name":"tiny","machineType":"e2-micro","disks":[{"boot":true,"initializeParams":{"diskSizeGb":"5"}}]}`)

	out := expectCode(t, ts, 200, http.MethodGet,
		"/compute/v1/projects/debian-cloud/global/images?filter=architecture+%3D+X86_64", "")

	items, _ := out["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("no public image matches architecture = X86_64: %v", out)
	}

	if first, _ := items[0].(map[string]any); first["sourceType"] != "RAW" {
		t.Errorf("sourceType = %v, want RAW", first["sourceType"])
	}
}
