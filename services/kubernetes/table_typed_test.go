package kubernetes_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTableColumnsFollowKubectl(t *testing.T) {
	f := newDelFixture(t)
	ns := "/namespaces/default/"
	pod := `"template":{"metadata":{"labels":{"a":"b"}},"spec":{"containers":[{"name":"c","image":"nginx"}]}}`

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
	}

	for _, tc := range cases {
		code, out := rawStatus(t, http.MethodPost, f.base+tc.path, "application/json", tc.body)
		require.Equal(t, http.StatusCreated, code, out)

		table := getTable(t, f.base+tc.path)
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
		assert.Greater(t, len(getTable(t, f.base+path).ColumnDefinitions), 2, path)
	}
}

func TestHPATargetsColumn(t *testing.T) {
	f := newDelFixture(t)
	path := f.base + "/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers"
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
		code, out := rawStatus(t, http.MethodPost, path, "application/json",
			`{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"`+tc.name+`"},`+
				`"spec":{"maxReplicas":3,"scaleTargetRef":{"kind":"Deployment","name":"none"},"metrics":[`+tc.metrics+`]},`+
				`"status":{"currentMetrics":[`+tc.status+`]}}`)
		require.Equal(t, http.StatusCreated, code, out)

		table := getTable(t, path)
		assert.Equal(t, tc.want, tableRowByName(t, table, tc.name)[columnIndex(t, table, "Targets")], tc.name)
	}
}
