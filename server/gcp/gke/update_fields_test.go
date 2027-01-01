package gke

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/api/container/v1"

	"github.com/stackshy/cloudemu/v2/config"
	gkeprovider "github.com/stackshy/cloudemu/v2/providers/gcp/gke"
	"github.com/stackshy/cloudemu/v2/providers/operations"
)

const (
	updateTestCluster = "/v1/projects/p/locations/us-central1/clusters/c1"
	updateTestPool    = updateTestCluster + "/nodePools/default-pool"
	sampleDepth       = 4
)

// sample fills every member of v with a non-zero value.
func sample(v reflect.Value, depth int) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("v")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		if depth > 0 {
			v.Set(reflect.New(v.Type().Elem()))
			sample(v.Elem(), depth-1)
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() != reflect.Uint8 && depth > 0 {
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			sample(v.Index(0), depth-1)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			name := v.Type().Field(i).Name
			if v.Field(i).CanSet() && name != "ForceSendFields" && name != "NullFields" && name != "ServerResponse" {
				sample(v.Field(i), depth)
			}

			// GKE only takes a /28 here.
			if name == "MasterIpv4CidrBlock" {
				v.Field(i).SetString("172.16.0.0/28")
			}
		}
	default:
	}
}

// jsonMembers returns each API member of the struct type of v with a sample
// value, encoded as the client sends it.
func jsonMembers(t *testing.T, v any) map[string]json.RawMessage {
	t.Helper()
	sample(reflect.ValueOf(v).Elem(), sampleDepth)

	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode sample: %v", err)
	}

	out := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode sample: %v", err)
	}

	return out
}

func serve(t *testing.T, h *Handler, method, path string, body any) map[string]any {
	t.Helper()

	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode body: %v", err)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(raw)))

	if w.Code != http.StatusOK {
		t.Fatalf("%s %s %s: %d %s", method, path, raw, w.Code, w.Body)
	}

	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	return out
}

func newUpdateHandler(t *testing.T) *Handler {
	t.Helper()

	h := New(gkeprovider.New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{})))
	serve(t, h, http.MethodPost, "/v1/projects/p/locations/us-central1/clusters",
		map[string]any{"cluster": map[string]any{"name": "c1", "initialNodeCount": 1}})

	return h
}

func lookup(obj map[string]any, path string) (any, bool) {
	var cur any = obj

	for _, k := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		if cur, ok = m[k]; !ok {
			return nil, false
		}
	}

	return cur, true
}

// assertHolds checks that got carries every member want names.
func assertHolds(t *testing.T, field string, want, got any) {
	t.Helper()

	if w, ok := want.(map[string]any); ok {
		g, ok := got.(map[string]any)
		if !ok {
			t.Fatalf("%s: got %v, want %v", field, got, want)
		}

		for k := range w {
			assertHolds(t, field+"."+k, w[k], g[k])
		}

		return
	}

	if !reflect.DeepEqual(want, got) {
		t.Fatalf("%s: got %v, want %v", field, got, want)
	}
}

func decoded(t *testing.T, raw json.RawMessage) any {
	t.Helper()

	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode: %v", err)
	}

	return v
}

// TestEveryClusterUpdateFieldIsStored walks container.ClusterUpdate: each member
// is either handled on its own or lands on the Cluster field the table names.
func TestEveryClusterUpdateFieldIsStored(t *testing.T) {
	handled := map[string]bool{
		"desiredNodeVersion": true, "desiredNodePoolId": true, "desiredMasterVersion": true,
		"desiredLoggingService": true, "desiredMonitoringService": true, "desiredLocations": true,
		"desiredReleaseChannel": true, "desiredMasterAuthorizedNetworksConfig": true,
		"desiredWorkloadIdentityConfig": true, "desiredAddonsConfig": true, "desiredControlPlaneEndpointsConfig": true,
		"desiredImageType": true, "desiredImage": true, "desiredImageProject": true,
		"desiredNodePoolAutoscaling": true, "removedAdditionalPodRangesConfig": true,
		// A precondition, not a field of the cluster.
		"etag": true,
	}
	members := jsonMembers(t, &container.ClusterUpdate{})

	for field := range clusterUpdateFields {
		if _, ok := members[field]; !ok {
			t.Errorf("%s is not a ClusterUpdate member", field)
		}
	}

	for field, value := range members {
		target, ok := clusterUpdateFields[field]
		if !ok {
			if !handled[field] {
				t.Errorf("ClusterUpdate.%s is dropped", field)
			}

			continue
		}

		h := newUpdateHandler(t)
		serve(t, h, http.MethodPut, updateTestCluster, map[string]any{"update": map[string]json.RawMessage{field: value}})

		got, found := lookup(serve(t, h, http.MethodGet, updateTestCluster, nil), target.path)
		if !found {
			t.Errorf("%s: %s missing on the cluster", field, target.path)
			continue
		}

		if target.member != "" {
			value = memberOf(value, target.member)
		}

		assertHolds(t, field, decoded(t, value), got)
	}
}

// TestEveryNodePoolUpdateFieldIsStored walks container.UpdateNodePoolRequest.
func TestEveryNodePoolUpdateFieldIsStored(t *testing.T) {
	members := jsonMembers(t, &container.UpdateNodePoolRequest{})

	// The members that need a real value, and where each one reads back.
	typed := map[string]struct {
		send string
		path string
		want string
	}{
		"nodeVersion":            {`"1.30"`, "version", `"1.30.0-gke.0"`},
		"machineType":            {`"n2-standard-4"`, "config.machineType", `"n2-standard-4"`},
		"imageType":              {`"UBUNTU_CONTAINERD"`, "config.imageType", `"UBUNTU_CONTAINERD"`},
		"diskSizeGb":             {`"200"`, "config.diskSizeGb", `200`},
		"tags":                   {`{"tags":["a"]}`, "config.tags", `["a"]`},
		"labels":                 {`{"labels":{"a":"b"}}`, "config.labels", `{"a":"b"}`},
		"resourceLabels":         {`{"labels":{"a":"b"}}`, "config.resourceLabels", `{"a":"b"}`},
		"taints":                 {`{"taints":[{"key":"k","effect":"NO_SCHEDULE"}]}`, "config.taints", `[{"key":"k","effect":"NO_SCHEDULE"}]`},
		"locations":              {`["us-central1-b"]`, "locations", `["us-central1-b"]`},
		"upgradeSettings":        {`{"maxSurge":2,"strategy":"SURGE"}`, "upgradeSettings", `{"maxSurge":2,"strategy":"SURGE"}`},
		"image":                  {`"img"`, "config.nodeImageConfig.image", `"img"`},
		"imageProject":           {`"prj"`, "config.nodeImageConfig.imageProject", `"prj"`},
		"kubeletConfig":          {`{"cpuManagerPolicy":"static"}`, "config.kubeletConfig", `{"cpuManagerPolicy":"static"}`},
		"workloadMetadataConfig": {`{"mode":"GKE_METADATA"}`, "config.workloadMetadataConfig", `{"mode":"GKE_METADATA"}`},
	}
	// These address the pool or guard the write.
	ignored := map[string]bool{
		"clusterId": true, "etag": true, "name": true, "nodePoolId": true, "projectId": true, "zone": true,
	}
	stored := map[string]string{"nodeNetworkConfig": "networkConfig"}

	for _, k := range nodePoolUpdateKeys {
		stored[k] = k
	}

	for _, k := range nodeConfigUpdateKeys {
		stored[k] = "config." + k
	}

	for field, value := range members {
		if ignored[field] {
			continue
		}

		path := stored[field]
		if tc, ok := typed[field]; ok {
			value, path = json.RawMessage(tc.send), tc.path
		}

		if path == "" {
			t.Errorf("UpdateNodePoolRequest.%s is dropped", field)
			continue
		}

		h := newUpdateHandler(t)
		serve(t, h, http.MethodPut, updateTestPool, map[string]json.RawMessage{field: value})

		got, found := lookup(serve(t, h, http.MethodGet, updateTestPool, nil), path)
		if !found {
			t.Errorf("%s: %s missing on the pool", field, path)
			continue
		}

		if tc, ok := typed[field]; ok {
			value = json.RawMessage(tc.want)
		}

		assertHolds(t, field, decoded(t, value), got)
	}
}

// Beta APIs cannot be disabled, so an update naming only a new one adds it.
func TestBetaAPIsAreAdditive(t *testing.T) {
	h := newUpdateHandler(t)

	enable := func(field, api string) {
		serve(t, h, http.MethodPut, updateTestCluster, map[string]any{"update": map[string]any{
			field: map[string]any{"enabledApis": []string{api}},
		}})
	}

	const first, second = "storage.k8s.io/v1beta1/volumeattributesclasses", "networking.k8s.io/v1beta1/ipaddresses"

	enable("desiredK8sBetaApis", first)
	enable("desiredK8sBetaApis", second)
	enable("enableK8sBetaApis", first)

	got, _ := lookup(serve(t, h, http.MethodGet, updateTestCluster, nil), "enableK8sBetaApis.enabledApis")
	if !reflect.DeepEqual(got, []any{first, second}) {
		t.Fatalf("enabledApis = %v", got)
	}
}
