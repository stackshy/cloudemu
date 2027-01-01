package cloudlogging

import (
	"net/http"
	"strings"
)

type resourceDescriptorJSON struct {
	Name        string                `json:"name"`
	Type        string                `json:"type"`
	DisplayName string                `json:"displayName"`
	Labels      []descriptorLabelJSON `json:"labels"`
}

type descriptorLabelJSON struct {
	Key string `json:"key"`
}

// resourceDescriptorTable lists "type|display name|labels" for the resources
// the emulated services log against.
const resourceDescriptorTable = `global|Global|project_id
gce_instance|VM Instance|project_id,instance_id,zone
gcs_bucket|GCS Bucket|project_id,bucket_name,location
cloud_function|Cloud Function|project_id,function_name,region
cloud_run_revision|Cloud Run Revision|project_id,service_name,revision_name,location,configuration_name
k8s_container|Kubernetes Container|project_id,location,cluster_name,namespace_name,pod_name,container_name
gke_cluster|GKE Cluster|project_id,cluster_name,location
cloudsql_database|Cloud SQL Database|project_id,database_id,region
pubsub_topic|Cloud Pub/Sub Topic|project_id,topic_id
pubsub_subscription|Cloud Pub/Sub Subscription|project_id,subscription_id
bigquery_resource|BigQuery|project_id
audited_resource|Audited Resource|project_id,service,method`

func listResourceDescriptors(w http.ResponseWriter, r *http.Request) {
	rows := strings.Split(resourceDescriptorTable, "\n")

	respondList(w, r, "resourceDescriptors", rows, nil, func(row *string) resourceDescriptorJSON {
		typ, rest, _ := strings.Cut(*row, "|")
		display, labels, _ := strings.Cut(rest, "|")
		out := resourceDescriptorJSON{Name: "monitoredResourceDescriptors/" + typ, Type: typ, DisplayName: display}

		for _, key := range strings.Split(labels, ",") {
			out.Labels = append(out.Labels, descriptorLabelJSON{Key: key})
		}

		return out
	})
}
