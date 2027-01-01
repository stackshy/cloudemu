package monitoring

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	labelBucket     = "bucket_name"
	labelTopicID    = "topic_id"
	labelSubID      = "subscription_id"
	labelDatabase   = "database_id"
	labelFunction   = "function_name"
	labelClusterID  = "cluster_id"
	labelEndpointID = "endpoint_id"
	labelRepoID     = "repository_id"
	labelNode       = "node_id"

	resourceBucket       = "gcs_bucket"
	resourceTopic        = "pubsub_topic"
	resourceSubscription = "pubsub_subscription"
	resourceSQL          = "cloudsql_database"
	resourceFunction     = "cloud_function"
	resourceNode         = "k8s_node"
	resourceContainer    = "k8s_container"
	nsPubSub             = "pubsub.googleapis.com"
	nsContainer          = "container.googleapis.com"
	nsVertex             = "aiplatform.googleapis.com"

	resourceAlloyDB    = "alloydb.googleapis.com/Instance"
	resourceRepository = "artifactregistry.googleapis.com/Repository"
	resourceEndpoint   = "aiplatform.googleapis.com/Endpoint"
	resourceAILocation = "aiplatform.googleapis.com/Location"
	resourceFirestore  = "firestore_instance"
	resourceRedis      = "redis_instance"
)

// resourceRule maps a dimension another emulated service emits onto the
// monitored resource Cloud Monitoring reports for that metric.
type resourceRule struct {
	namespace string
	// metric limits the rule to metric names with this prefix.
	metric string
	// dim selects the rule and label is its resource label name.
	dim, label string
	resource   string
	// place is the region or location label to fill, if the resource has one.
	place string
}

func resourceRules() []resourceRule {
	return []resourceRule{
		{"storage.googleapis.com", "", labelBucket, labelBucket, resourceBucket, labelLocation},
		{nsPubSub, "", labelTopicID, labelTopicID, resourceTopic, ""},
		{nsPubSub, "", labelSubID, labelSubID, resourceSubscription, ""},
		{"cloudsql.googleapis.com", "", labelDatabase, labelDatabase, resourceSQL, labelRegion},
		{"cloudfunctions.googleapis.com", "", labelFunction, labelFunction, resourceFunction, labelRegion},
		{nsContainer, "node/", labelCluster, labelCluster, resourceNode, labelLocation},
		{nsContainer, "", labelCluster, labelCluster, resourceContainer, labelLocation},
		{"redis.googleapis.com", "", labelInstance, labelInstance, resourceRedis, labelRegion},
		{"alloydb.googleapis.com", "", labelInstance, labelInstance, resourceAlloyDB, labelLocation},
		{"artifactregistry.googleapis.com", "", "repository_name", labelRepoID, resourceRepository, labelLocation},
		{nsVertex, "", "endpoint", labelEndpointID, resourceEndpoint, labelLocation},
		{nsVertex, "", labelLocation, labelLocation, resourceAILocation, ""},
		{"firestore.googleapis.com", "", "collection_id", "", resourceFirestore, ""},
	}
}

func matchRule(mtype string, dims map[string]string) (resourceRule, bool) {
	namespace, metric := splitMetricType(mtype)

	for _, r := range resourceRules() {
		if _, ok := dims[r.dim]; ok && r.namespace == namespace && strings.HasPrefix(metric, r.metric) {
			return r, true
		}
	}

	return resourceRule{}, false
}

// splitDimensions sorts the dimensions of a point another service emitted into
// resource and metric labels. Outside the mapped services, a point with an
// instance_id belongs to a gce_instance.
func (m *Mock) splitDimensions(s *seriesID, dims map[string]string) {
	rule, mapped := matchRule(s.metricType, dims)
	_, isVM := dims[labelInstance]

	switch {
	case mapped:
		s.resourceType = rule.resource
		if rule.place != "" {
			s.resourceLabels[rule.place] = m.opts.Region
		}
	case isVM:
		s.resourceType = resourceGCE
	}

	for k, v := range dims {
		switch {
		case k == labelProject:
		case mapped:
			setMappedLabel(s, &rule, k, v)
		case isVM && (k == labelInstance || k == labelZone):
			setVMLabel(s, k, v)
		default:
			s.metricLabels[k] = v
		}
	}
}

func setMappedLabel(s *seriesID, rule *resourceRule, k, v string) {
	switch {
	case k == rule.dim && rule.label != "":
		s.resourceLabels[rule.label] = v
	case k == "resource_id" && rule.resource == resourceAlloyDB:
		setFromName(s.resourceLabels, v)
	default:
		s.metricLabels[k] = v
	}
}

// setVMLabel sets a gce_instance label. The compute backend keys instances by
// path, while the API reports the numeric instance id.
func setVMLabel(s *seriesID, k, v string) {
	if k == labelInstance && strings.Contains(v, "/instances/") {
		v = idgen.GCPNumericID(v)
	}

	s.resourceLabels[k] = v
}

// setFromName reads the location and cluster of an AlloyDB instance name.
func setFromName(labels map[string]string, name string) {
	parts := strings.Split(name, "/")

	for i := 0; i+1 < len(parts); i += 2 {
		switch parts[i] {
		case "locations":
			labels[labelLocation] = parts[i+1]
		case "clusters":
			labels[labelClusterID] = parts[i+1]
		}
	}
}
