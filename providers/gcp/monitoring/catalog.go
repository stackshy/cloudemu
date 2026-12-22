package monitoring

import (
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	labelRegion        = "region"
	labelLocation      = "location"
	labelService       = "service_name"
	labelCluster       = "cluster_name"
	labelNamespace     = "namespace"
	labelNamespaceName = "namespace_name"
	labelPod           = "pod_name"
)

// resourceTypes lists the common monitored resource types and their labels.
func resourceTypes() map[string][]string {
	return map[string][]string{
		"global":                   {labelProject},
		resourceGCE:                {labelProject, labelInstance, labelZone},
		"uptime_url":               {labelProject, "host"},
		"cloudsql_database":        {labelProject, "database_id", labelRegion},
		"gcs_bucket":               {labelProject, "bucket_name", labelLocation},
		"pubsub_topic":             {labelProject, "topic_id"},
		"pubsub_subscription":      {labelProject, "subscription_id"},
		"cloud_function":           {labelProject, "function_name", labelRegion},
		"cloud_run_revision":       {labelProject, labelService, "revision_name", "configuration_name", labelLocation},
		"k8s_cluster":              {labelProject, labelLocation, labelCluster},
		"k8s_node":                 {labelProject, labelLocation, labelCluster, "node_name"},
		"k8s_pod":                  {labelProject, labelLocation, labelCluster, labelNamespaceName, labelPod},
		"k8s_container":            {labelProject, labelLocation, labelCluster, labelNamespaceName, labelPod, "container_name"},
		"generic_node":             {labelProject, labelLocation, labelNamespace, "node_id"},
		"generic_task":             {labelProject, labelLocation, labelNamespace, "job", "task_id"},
		"servicedirectory_service": {labelProject, labelLocation, labelNamespaceName, labelService},
	}
}

// catalog returns the static descriptors of kind, named under parent.
func catalog(kind, parent string) []map[string]any {
	table := resourceTypes()
	if kind == driver.GCPChannelDescriptors {
		table = channelTypes()
	}

	out := make([]map[string]any, 0, len(table))

	for _, t := range slices.Sorted(maps.Keys(table)) {
		out = append(out, map[string]any{
			fieldName: parent + "/" + kind + "/" + t, fieldType: t, fieldDisplayName: t,
			fieldLabels: labelDescriptors(table[t]),
		})
	}

	return out
}

func getCatalog(kind, name string) (map[string]any, error) {
	parent, typ, _ := strings.Cut(name, "/"+kind+"/")

	for _, d := range catalog(kind, parent) {
		if str(d, fieldType) == typ {
			return d, nil
		}
	}

	return nil, notFound(kindTitle(kind), name)
}
