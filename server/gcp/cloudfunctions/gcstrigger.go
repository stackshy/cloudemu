package cloudfunctions

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	// storageEventFilterAttrBucket is the eventTrigger.eventFilters attribute
	// name a gen2 Cloud Storage trigger binds to a specific bucket, mirroring
	// real GCP (google_cloudfunctions2_function.event_trigger.event_filters
	// { attribute = "bucket", value = "<bucket>" }).
	storageEventFilterAttrBucket = "bucket"

	gen1LegacyStorageChange = "providers/cloud.storage/eventTypes/object.change"
	gen1BucketResourceParts = 4 // projects/{project}/buckets/{bucket}
)

// storageObjectResource mirrors the JSON shape the gcs handler marshals for
// an object-change event (server/gcp/gcs does not export its objectResource
// type, so the fields this package needs are redeclared here). The CloudEvent
// `data` payload a real Eventarc-backed Cloud Storage trigger delivers IS
// this resource verbatim, the object's metadata, never its bytes.
type storageObjectResource struct {
	Kind           string            `json:"kind"`
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Bucket         string            `json:"bucket"`
	Generation     string            `json:"generation"`
	Metageneration string            `json:"metageneration"`
	ContentType    string            `json:"contentType,omitempty"`
	Size           string            `json:"size"`
	MD5Hash        string            `json:"md5Hash,omitempty"`
	CRC32C         string            `json:"crc32c,omitempty"`
	ETag           string            `json:"etag,omitempty"`
	StorageClass   string            `json:"storageClass,omitempty"`
	TimeCreated    string            `json:"timeCreated,omitempty"`
	Updated        string            `json:"updated,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// gen2StorageEvent is the structured-mode CloudEvent envelope a real gen2
// Eventarc-backed Cloud Storage trigger delivers. Unlike Pub/Sub (whose data
// wraps {message, subscription}), a storage trigger's data IS the object
// resource directly. Real Eventarc delivers binary-mode CloudEvents (ce-* as
// HTTP headers, the bare data as the body), but driver.InvokeInput carries
// only a payload (no headers), so structured mode is the closest
// self-contained equivalent the emulator's invoke contract can deliver (same
// tradeoff as the Pub/Sub gen2 envelope in pubsubtrigger.go).
type gen2StorageEvent struct {
	SpecVersion     string                `json:"specversion"`
	Type            string                `json:"type"`
	Source          string                `json:"source"`
	Subject         string                `json:"subject"`
	ID              string                `json:"id"`
	Time            string                `json:"time,omitempty"`
	DataContentType string                `json:"datacontenttype"`
	Data            storageObjectResource `json:"data"`
}

// InvokeForObjectEvent delivers a GCS object-change event to every Cloud
// Function whose eventTrigger is a Cloud Storage trigger bound to (bucket,
// eventType): gen1 functions matching eventTrigger.eventType and
// eventTrigger.resource receive the object resource JSON directly, and gen2
// functions matching eventFilters "bucket" receive the structured CloudEvent
// envelope. Best-effort: a missing or failing function is swallowed so an
// object write/delete never fails. It implements the gcs handler's
// FunctionInvoker.
//
// ctx carries the re-entrant delivery depth (internal/recursionguard): a
// function invoked from here that writes to its own trigger bucket would
// otherwise recurse synchronously and unbounded (PutObject ->
// InvokeForObjectEvent -> Invoke -> handler -> PutObject -> ...), so once the
// depth reaches recursionguard.MaxDepth this whole delivery hop is dropped.
func (h *Handler) InvokeForObjectEvent(ctx context.Context, bucket, eventType string, resource []byte) {
	depth := recursionguard.Depth(ctx)
	if depth >= recursionguard.MaxDepth {
		return
	}

	ctx = recursionguard.WithDepth(ctx, depth+1)

	gen1Targets, gen2Targets := h.storageTargetsLocked(bucket, eventType)

	for _, name := range gen1Targets {
		_, _ = h.fn.Invoke(ctx, sdrv.InvokeInput{FunctionName: name, Payload: resource, InvokeType: "Event"})
	}

	if len(gen2Targets) == 0 {
		return
	}

	var res storageObjectResource
	if err := json.Unmarshal(resource, &res); err != nil {
		return
	}

	for _, name := range gen2Targets {
		payload, err := json.Marshal(buildGen2StorageEvent(bucket, eventType, &res))
		if err != nil {
			continue
		}

		_, _ = h.fn.Invoke(ctx, sdrv.InvokeInput{FunctionName: name, Payload: payload, InvokeType: "Event"})
	}
}

// storageTargetsLocked snapshots the gen1 and gen2 function (short) names
// whose eventTrigger is a Cloud Storage trigger bound to bucket and eventType.
func (h *Handler) storageTargetsLocked(bucket, eventType string) (gen1, gen2 []string) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, key := range h.gen1Names() {
		if meta := h.loadGen1(key); meta != nil && gen1StorageTriggerMatches(meta.eventTrigger, bucket, eventType) {
			gen1 = append(gen1, lastSegment(key))
		}
	}

	for _, name := range h.gen2Names() {
		if fn := h.loadGen2(name); fn != nil && gen2StorageTriggerMatches(fn.EventTrigger, bucket, eventType) {
			gen2 = append(gen2, lastSegment(fn.Name))
		}
	}

	return gen1, gen2
}

// gen1StorageTriggerMatches reports whether et is a gen1 Cloud Storage trigger
// for eventType bound to bucket via projects/{project}/buckets/{bucket}.
func gen1StorageTriggerMatches(et *eventTrigger, bucket, gen2EventType string) bool {
	if et == nil {
		return false
	}

	direct, legacy, ok := gen1StorageEventType(gen2EventType)
	if !ok {
		return false
	}

	if et.EventType != direct && et.EventType != legacy && et.EventType != gen1LegacyStorageChange {
		return false
	}

	parts := strings.Split(et.Resource, "/")

	return len(parts) == gen1BucketResourceParts &&
		parts[0] == "projects" &&
		parts[2] == "buckets" &&
		parts[3] == bucket
}

func gen1StorageEventType(gen2EventType string) (direct, legacy string, ok bool) {
	switch gen2EventType {
	case "google.cloud.storage.object.v1.finalized":
		return "google.storage.object.finalize", "providers/cloud.storage/eventTypes/object.finalize", true
	case "google.cloud.storage.object.v1.deleted":
		return "google.storage.object.delete", "providers/cloud.storage/eventTypes/object.delete", true
	case "google.cloud.storage.object.v1.archived":
		return "google.storage.object.archive", "providers/cloud.storage/eventTypes/object.archive", true
	case "google.cloud.storage.object.v1.metadataUpdated":
		return "google.storage.object.metadataUpdate", "providers/cloud.storage/eventTypes/object.metadataUpdate", true
	default:
		return "", "", false
	}
}

// gen2StorageTriggerMatches reports whether et is a Cloud Storage trigger for
// eventType bound to bucket via an eventFilters "bucket" attribute.
func gen2StorageTriggerMatches(et *gen2EventTrigger, bucket, eventType string) bool {
	if et == nil || et.EventType != eventType {
		return false
	}

	for _, f := range et.EventFilters {
		if f.Attribute == storageEventFilterAttrBucket {
			return f.Value == bucket
		}
	}

	return false
}

// buildGen2StorageEvent wraps an object resource into the CloudEvent shape a
// gen2 function's Cloud Storage eventTrigger delivers: source names the
// bucket (real GCP always uses the "_" wildcard project segment here, never
// the actual project id), subject names the object.
func buildGen2StorageEvent(bucket, eventType string, res *storageObjectResource) gen2StorageEvent {
	return gen2StorageEvent{
		SpecVersion:     "1.0",
		Type:            eventType,
		Source:          "//storage.googleapis.com/projects/_/buckets/" + bucket,
		Subject:         "objects/" + res.Name,
		ID:              bucket + "/" + res.Name + "/" + res.Generation,
		Time:            res.Updated,
		DataContentType: "application/json",
		Data:            *res,
	}
}
