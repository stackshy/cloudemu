package kubernetes_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2/config"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

// newTableFixture is newFixture on a FakeClock, so every AGE cell is known.
func newTableFixture(t *testing.T) string {
	t.Helper()

	api := k8s.NewAPIServer()
	api.SetClock(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))

	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	return ts.URL + "/k8s/" + uid
}

// postJSON creates an object and returns the status and body of the answer.
func postJSON(t *testing.T, url, body string) (int, string) {
	t.Helper()

	resp := do(t, http.MethodPost, url, []byte(body))
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, string(out)
}

// getTable reads url as `kubectl get` does.
func getTable(t *testing.T, url string) metav1.Table {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, url, http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Accept", tableWatchAccept)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode, url)

	var table metav1.Table
	mustDecode(t, resp.Body, &table)
	require.Equal(t, "meta.k8s.io/v1 Table", table.APIVersion+" "+table.Kind)

	return table
}

// tableRowByName is the row whose first cell is name.
func tableRowByName(t *testing.T, table metav1.Table, name string) []any {
	t.Helper()

	for _, row := range table.Rows {
		if len(row.Cells) > 0 && row.Cells[0] == name {
			return row.Cells
		}
	}

	require.Failf(t, "row not found", "%q in %d rows", name, len(table.Rows))

	return nil
}

// columnIndex is the index of the column named name.
func columnIndex(t *testing.T, table metav1.Table, name string) int {
	t.Helper()

	for i, c := range table.ColumnDefinitions {
		if strings.EqualFold(c.Name, name) {
			return i
		}
	}

	require.Failf(t, "column not found", "%q", name)

	return -1
}

func TestTableColumnsFollowKubectl(t *testing.T) {
	base := newTableFixture(t)
	ns := "/namespaces/default/"
	pod := `"template":{"metadata":{"labels":{"a":"b"}},"spec":{"restartPolicy":"Never","containers":[{"name":"c","image":"nginx"}]}}`

	cases := []struct {
		path, body string
		columns    []string
		cells      []any
	}{
		{
			"/apis/policy/v1" + ns + "poddisruptionbudgets", `{"apiVersion":"policy/v1","kind":"PodDisruptionBudget","metadata":{"name":"x"},"spec":{"minAvailable":1}}`,
			[]string{"Name", "Min Available", "Max Unavailable", "Allowed Disruptions", "Age"},
			[]any{"x", "1", "N/A", float64(0), "0s"},
		},
		{
			"/apis/batch/v1" + ns + "cronjobs",
			`{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":"x"},"spec":{"schedule":"* * * * *","jobTemplate":{"spec":{` + pod + `}}}}`,
			[]string{"Name", "Schedule", "Timezone", "Suspend", "Active", "Last Schedule", "Age"},
			[]any{"x", "* * * * *", "<none>", "False", float64(0), "<none>", "0s"},
		},
		{
			"/apis/batch/v1" + ns + "jobs", `{"apiVersion":"batch/v1","kind":"Job","metadata":{"name":"x"},"spec":{` + pod + `}}`,
			[]string{"Name", "Status", "Completions", "Duration", "Age"},
			[]any{"x", "Complete", "1/1", "0s", "0s"},
		},
		{
			"/apis/apps/v1" + ns + "daemonsets", `{"apiVersion":"apps/v1","kind":"DaemonSet","metadata":{"name":"x"},"spec":{` + pod + `}}`,
			[]string{"Name", "Desired", "Current", "Ready", "Up-to-date", "Available", "Node Selector", "Age"},
			[]any{"x", float64(1), float64(1), float64(1), float64(1), float64(1), "<none>", "0s"},
		},
		{
			"/apis/networking.k8s.io/v1" + ns + "ingresses",
			`{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"name":"x"},"spec":{"rules":[{"host":"a.test"}],"tls":[{}]}}`,
			[]string{"Name", "Class", "Hosts", "Address", "Ports", "Age"},
			[]any{"x", "<none>", "a.test", "203.0.113.10", "80, 443", "0s"},
		},
		{
			"/apis/autoscaling/v2" + ns + "horizontalpodautoscalers",
			`{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"x"},"spec":{"maxReplicas":3,"scaleTargetRef":{"kind":"Deployment","name":"none"},` +
				`"metrics":[{"type":"Resource","resource":{"name":"cpu","target":{"type":"Utilization","averageUtilization":80}}}]}}`,
			[]string{"Name", "Reference", "Targets", "MinPods", "MaxPods", "Replicas", "Age"},
			[]any{"x", "Deployment/none", "cpu: <unknown>/80%", "<unset>", float64(3), float64(0), "0s"},
		},
		{
			"/api/v1" + ns + "configmaps", `{"metadata":{"name":"x"},"data":{"a":"b"}}`,
			[]string{"Name", "Data", "Age"},
			[]any{"x", float64(1), "0s"},
		},
		{
			"/api/v1" + ns + "secrets", `{"metadata":{"name":"x"},"stringData":{"a":"b"}}`,
			[]string{"Name", "Type", "Data", "Age"}, nil,
		},
		{
			"/api/v1" + ns + "serviceaccounts", `{"metadata":{"name":"x"}}`,
			[]string{"Name", "Secrets", "Age"},
			[]any{"x", float64(0), "0s"},
		},
		{
			"/api/v1/persistentvolumes",
			`{"apiVersion":"v1","kind":"PersistentVolume","metadata":{"name":"x"},"spec":{"capacity":{"storage":"1Gi"},"accessModes":["ReadWriteOnce"]}}`,
			[]string{
				"Name", "Capacity", "Access Modes", "Reclaim Policy", "Status", "Claim", "StorageClass",
				"VolumeAttributesClass", "Reason", "Age",
			},
			[]any{"x", "1Gi", "RWO", "", "Available", "", "", "<unset>", "", "0s"},
		},
		{
			"/apis/storage.k8s.io/v1/storageclasses", `{"apiVersion":"storage.k8s.io/v1","kind":"StorageClass","metadata":{"name":"x"},"provisioner":"p"}`,
			[]string{"Name", "Provisioner", "ReclaimPolicy", "VolumeBindingMode", "AllowVolumeExpansion", "Age"},
			[]any{"x", "p", "Delete", "Immediate", false, "0s"},
		},
		{
			"/apis/networking.k8s.io/v1" + ns + "networkpolicies", `{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":"x"},"spec":{"podSelector":{}}}`,
			[]string{"Name", "Pod-Selector", "Age"},
			[]any{"x", "<none>", "0s"},
		},
		{
			"/apis/apps/v1" + ns + "controllerrevisions", `{"apiVersion":"apps/v1","kind":"ControllerRevision","metadata":{"name":"x"},"revision":2}`,
			[]string{"Name", "Controller", "Revision", "Age"},
			[]any{"x", "<none>", float64(2), "0s"},
		},
	}

	for _, tc := range cases {
		code, out := postJSON(t, base+tc.path, tc.body)
		require.Equal(t, http.StatusCreated, code, out)

		table := getTable(t, base+tc.path)
		row := tableRowByName(t, table, "x")

		var columns []string

		for _, c := range table.ColumnDefinitions {
			if c.Priority == 0 {
				columns = append(columns, c.Name)
			}
		}

		assert.Equal(t, tc.columns, columns, tc.path)
		require.Len(t, row, len(table.ColumnDefinitions), tc.path)

		if tc.cells != nil {
			assert.Equal(t, tc.cells, row[:len(tc.cells)], tc.path)
		}
	}

	for _, path := range []string{"/api/v1" + ns + "endpoints", "/apis/discovery.k8s.io/v1" + ns + "endpointslices"} {
		assert.Greater(t, len(getTable(t, base+path).ColumnDefinitions), 2, path)
	}
}

func TestHPATargetsColumn(t *testing.T) {
	path := newTableFixture(t) + "/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers"
	metric := func(kind, body string) string { return `{"type":"` + kind + `",` + body + `}` }
	average := `"target":{"type":"AverageValue","averageValue":"5"}`
	value := `"target":{"type":"Value","value":"9"}`
	cases := []struct{ name, metrics, status, want string }{
		{
			"object", metric("Object", `"object":{`+average+`}`),
			metric("Object", `"object":{"current":{"averageValue":"2"}}`), "2/5 (avg)",
		},
		{
			"external", metric("External", `"external":{`+value+`}`),
			metric("External", `"external":{"current":{"value":"3"}}`), "3/9",
		},
		{"external-avg", metric("External", `"external":{`+average+`}`), "", "<unknown>/5 (avg)"},
		{
			"pods", metric("Pods", `"pods":{`+average+`}`),
			metric("Pods", `"pods":{"current":{"averageValue":"4"}}`), "4/5",
		},
	}

	for _, tc := range cases {
		code, out := postJSON(t, path,
			`{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"`+tc.name+`"},`+
				`"spec":{"maxReplicas":3,"scaleTargetRef":{"kind":"Deployment","name":"none"},"metrics":[`+tc.metrics+`]},`+
				`"status":{"currentMetrics":[`+tc.status+`]}}`)
		require.Equal(t, http.StatusCreated, code, out)

		table := getTable(t, path)
		assert.Equal(t, tc.want, tableRowByName(t, table, tc.name)[columnIndex(t, table, "Targets")], tc.name)
	}
}

func TestNodeStatusColumnShowsCordon(t *testing.T) {
	nodes := newTableFixture(t) + "/api/v1/nodes"
	node := nodes + "/cloudemu-node-0"

	// The steps build on each other: each patch changes the same node.
	steps := []struct{ name, url, patch, want string }{
		{"fresh", "", "", "Ready"},
		{"cordoned", node, `{"spec":{"unschedulable":true}}`, "Ready,SchedulingDisabled"},
		{
			"cordoned and not ready", node + "/status",
			`{"status":{"conditions":[{"type":"Ready","status":"False"}]}}`, "NotReady,SchedulingDisabled",
		},
		{"uncordoned and not ready", node, `{"spec":{"unschedulable":false}}`, "NotReady"},
		{"no Ready condition", node + "/status", `{"status":{"conditions":[]}}`, "Unknown"},
		{"cordoned, no Ready condition", node, `{"spec":{"unschedulable":true}}`, "Unknown,SchedulingDisabled"},
	}

	for _, step := range steps {
		if step.patch != "" {
			resp := patchMerge(t, step.url, step.patch)
			resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode, step.name)
		}

		table := getTable(t, nodes)
		row := tableRowByName(t, table, "cloudemu-node-0")
		assert.Equal(t, step.want, row[columnIndex(t, table, "Status")], step.name)
	}
}

// TestNodeStatusColumnShowsCordon_ClientGo reads the STATUS cell through
// client-go. A typed Node list has no such cell, so it asks for the Table the
// way kubectl get does.
func TestNodeStatusColumnShowsCordon_ClientGo(t *testing.T) {
	const (
		nodeName = "cloudemu-node-0"
		accept   = "application/json;as=Table;v=v1;g=meta.k8s.io,application/json"
	)

	cs, err := k8sclient.NewForConfig(&rest.Config{Host: newTableFixture(t)})
	require.NoError(t, err)

	ctx := context.Background()

	// The steps build on each other: each patch changes the same node.
	steps := []struct {
		name, patch  string
		subresources []string
		want         string
	}{
		{"fresh", "", nil, "Ready"},
		{"cordoned", `{"spec":{"unschedulable":true}}`, nil, "Ready,SchedulingDisabled"},
		{
			"cordoned and not ready", `{"status":{"conditions":[{"type":"Ready","status":"False"}]}}`,
			[]string{"status"}, "NotReady,SchedulingDisabled",
		},
		{"uncordoned and not ready", `{"spec":{"unschedulable":false}}`, nil, "NotReady"},
		{"no Ready condition", `{"status":{"conditions":[]}}`, []string{"status"}, "Unknown"},
		{"cordoned, no Ready condition", `{"spec":{"unschedulable":true}}`, nil, "Unknown,SchedulingDisabled"},
	}

	for _, step := range steps {
		if step.patch != "" {
			_, err := cs.CoreV1().Nodes().Patch(ctx, nodeName, types.MergePatchType,
				[]byte(step.patch), metav1.PatchOptions{}, step.subresources...)
			require.NoError(t, err, step.name)
		}

		raw, err := cs.CoreV1().RESTClient().Get().AbsPath("/api/v1/nodes").
			SetHeader("Accept", accept).Do(ctx).Raw()
		require.NoError(t, err, step.name)

		var table metav1.Table
		require.NoError(t, json.Unmarshal(raw, &table), step.name)
		require.Equal(t, "meta.k8s.io/v1 Table", table.APIVersion+" "+table.Kind, step.name)

		row := tableRowByName(t, table, nodeName)
		assert.Equal(t, step.want, row[columnIndex(t, table, "Status")], step.name)
	}
}
