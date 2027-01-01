package cloudfunctions

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// pubsubCloudEventType is the CloudEvent type Eventarc stamps on a gen2 Cloud
// Function's Pub/Sub trigger delivery, the same value real GCP requires on
// EventTrigger.EventType for a Pub/Sub-triggered gen2 function.
const pubsubCloudEventType = "google.cloud.pubsub.topic.v1.messagePublished"

// invokeAsync is the invoke type of an event delivery.
const invokeAsync = "Event"

// pubsubMessageEvent is the PubsubMessage JSON that InvokeForTopic gets as its
// event.
type pubsubMessageEvent struct {
	Data        string            `json:"data"`
	Attributes  map[string]string `json:"attributes,omitempty"`
	OrderingKey string            `json:"orderingKey,omitempty"`
	MessageID   string            `json:"messageId,omitempty"`
	PublishTime string            `json:"publishTime,omitempty"`
}

// gen2PubsubEvent is the structured-mode CloudEvent body a real gen2
// Eventarc-backed Pub/Sub trigger receives: the CloudEvents envelope
// (specversion/type/source/id/time) wrapping the Pub/Sub MessagePublishedData
// payload ({message, subscription}). Real Eventarc delivers binary-mode
// CloudEvents (ce-* as HTTP headers, the bare data as the request body), but
// driver.InvokeInput carries a payload only (no headers), so structured mode,
// the whole envelope as one JSON body, is the closest self-contained
// equivalent the emulator's invoke contract can deliver.
type gen2PubsubEvent struct {
	SpecVersion     string              `json:"specversion"`
	Type            string              `json:"type"`
	Source          string              `json:"source"`
	ID              string              `json:"id"`
	Time            string              `json:"time,omitempty"`
	DataContentType string              `json:"datacontenttype"`
	Data            gen2PubsubEventData `json:"data"`
}

// gen2PubsubEventData is the Pub/Sub MessagePublishedData shape: the message
// plus the (Eventarc-managed) subscription it was delivered through.
type gen2PubsubEventData struct {
	Message      pubsubMessageEvent `json:"message"`
	Subscription string             `json:"subscription"`
}

// InvokeForTopic delivers a published Pub/Sub message to every Cloud Function
// whose eventTrigger targets the topic: gen1 functions whose
// eventTrigger.resource is the topic get the message as their event (the
// legacy Pub/Sub {data, attributes, messageId, publishTime} shape); gen2
// functions whose eventTrigger.pubsubTopic is the topic get the CloudEvent
// envelope a real Eventarc-backed trigger delivers (see gen2PubsubEvent).
// Best-effort: a missing or failing function is swallowed so a publish never
// fails.
//
// ctx carries the re-entrant delivery depth (internal/recursionguard): a
// function invoked from here that republishes to its own trigger topic would
// otherwise recurse synchronously and unbounded (Publish -> InvokeForTopic ->
// Invoke -> handler -> Publish -> ...), so once the depth reaches
// recursionguard.MaxDepth this whole delivery hop is dropped.
//
//cloudemu:nointercept Pub/Sub delivers its messages through it; the client operation is Invoke
func (m *Mock) InvokeForTopic(ctx context.Context, project, topic string, event []byte) {
	depth := recursionguard.Depth(ctx)
	if depth >= recursionguard.MaxDepth {
		return
	}

	ctx = recursionguard.WithDepth(ctx, depth+1)

	gen1Targets, gen2Targets := m.pubsubTargets(ctx, project, topic)

	for _, name := range gen1Targets {
		_, _ = m.Invoke(ctx, driver.InvokeInput{FunctionName: name, Payload: event, InvokeType: invokeAsync})
	}

	m.invokeGen2Targets(ctx, project, topic, gen2Targets, event)
}

// pubsubTargets returns the resource names of the gen1 and gen2 functions whose
// eventTrigger targets topic.
func (m *Mock) pubsubTargets(ctx context.Context, project, topic string) (gen1, gen2 []string) {
	fullTopic := "projects/" + project + "/topics/" + topic

	metas, _ := m.ListGen1Metadata(ctx) // best effort, like the delivery

	for i := range metas {
		if gen1PubsubTriggerMatches(metas[i].EventTrigger, fullTopic) {
			gen1 = append(gen1, metas[i].Name)
		}
	}

	fns, _ := m.ListGen2Functions(ctx)

	for i := range fns {
		et := fns[i].EventTrigger
		if et == nil {
			continue
		}

		// A bare topic id names a topic of the function's own project.
		bare := et.PubsubTopic == topic && containers.InProject(fns[i].Name, project)
		if bare || et.PubsubTopic == fullTopic {
			gen2 = append(gen2, fns[i].Name)
		}
	}

	return gen1, gen2
}

// invokeGen2Targets decodes event into the flat message fields and invokes
// each gen2 target with the CloudEvent-wrapped payload a real Eventarc
// delivery carries. A malformed event (never produced by Pub/Sub,
// but defensive) drops gen2 delivery only; the gen1 delivery above already
// completed unaffected.
func (m *Mock) invokeGen2Targets(ctx context.Context, project, topic string, targets []string, event []byte) {
	if len(targets) == 0 {
		return
	}

	var msg pubsubMessageEvent
	if err := json.Unmarshal(event, &msg); err != nil {
		return
	}

	for _, name := range targets {
		payload, err := json.Marshal(buildGen2PubsubEvent(project, topic, path.Base(name), msg))
		if err != nil {
			continue
		}

		_, _ = m.Invoke(ctx, driver.InvokeInput{FunctionName: name, Payload: payload, InvokeType: invokeAsync})
	}
}

// buildGen2PubsubEvent wraps a published message into the CloudEvent shape a
// gen2 function's Pub/Sub eventTrigger delivers. subscription is a synthetic
// Eventarc-managed subscription name: real GCP auto-creates one per trigger
// (eventarc-<region>-<trigger>-sub-<suffix>), and CloudEmu does not model
// Eventarc trigger resources, so a stable name is derived from the target
// function so repeated invocations for the same function are consistent.
func buildGen2PubsubEvent(project, topic, function string, msg pubsubMessageEvent) gen2PubsubEvent {
	return gen2PubsubEvent{
		SpecVersion:     "1.0",
		Type:            pubsubCloudEventType,
		Source:          "//pubsub.googleapis.com/projects/" + project + "/topics/" + topic,
		ID:              msg.MessageID,
		Time:            msg.PublishTime,
		DataContentType: "application/json",
		Data: gen2PubsubEventData{
			Message:      msg,
			Subscription: "projects/" + project + "/subscriptions/eventarc-" + function + "-sub-000",
		},
	}
}

// gen1PubsubTriggerMatches reports whether a gen1 eventTrigger is a Pub/Sub
// trigger on the topic. Its resource is the full topic name.
func gen1PubsubTriggerMatches(et *driver.Gen1EventTrigger, fullTopic string) bool {
	return et != nil && et.Resource == fullTopic
}

// storageFilterBucket is the event filter that binds a 2nd gen Cloud Storage
// trigger to a bucket.
const storageFilterBucket = "bucket"

// gen2StorageEvent is the CloudEvent a 2nd gen storage trigger gets. Its data is
// the storage#object resource. Eventarc sends the attributes as ce- headers, but
// an in-process invoke carries only a payload, so this is the structured form.
type gen2StorageEvent struct {
	SpecVersion     string          `json:"specversion"`
	Type            string          `json:"type"`
	Source          string          `json:"source"`
	Subject         string          `json:"subject"`
	ID              string          `json:"id"`
	Time            string          `json:"time,omitempty"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
}

// InvokeForObjectEvent invokes every function with a Cloud Storage trigger on
// the bucket for the event type: a 1st gen one gets the object resource, a 2nd
// gen one the CloudEvent around it. A function that is missing or fails does
// not fail the object write.
//
// ctx carries the delivery depth: a function that writes to its own trigger
// bucket stops at recursionguard.MaxDepth.
//
//cloudemu:nointercept Cloud Storage delivers its events through it; the client operation is Invoke
func (m *Mock) InvokeForObjectEvent(ctx context.Context, bucket, eventType string, resource []byte) {
	depth := recursionguard.Depth(ctx)
	if depth >= recursionguard.MaxDepth {
		return
	}

	gen1 := m.gen1StorageTargets(ctx, bucket, eventType)

	targets := m.storageTargets(ctx, bucket, eventType)
	if len(gen1)+len(targets) == 0 {
		return
	}

	ctx = recursionguard.WithDepth(ctx, depth+1)

	for _, name := range gen1 {
		// A handler may change its payload; each one gets its own copy.
		_, _ = m.Invoke(ctx, driver.InvokeInput{FunctionName: name, Payload: bytes.Clone(resource), InvokeType: invokeAsync})
	}

	if len(targets) == 0 {
		return
	}

	payload, err := storageEvent(bucket, eventType, resource)
	if err != nil {
		return
	}

	for _, name := range targets {
		_, _ = m.Invoke(ctx, driver.InvokeInput{FunctionName: name, Payload: payload, InvokeType: invokeAsync})
	}
}

// storageTargets lists the resource names of the 2nd gen functions with a storage
// trigger on bucket for eventType.
func (m *Mock) storageTargets(ctx context.Context, bucket, eventType string) (names []string) {
	fns, _ := m.ListGen2Functions(ctx) // best effort, like the delivery

	for i := range fns {
		if storageTriggerMatches(fns[i].EventTrigger, bucket, eventType) {
			names = append(names, fns[i].Name)
		}
	}

	return names
}

// gen1StorageTargets lists the 1st gen functions whose event trigger is a Cloud
// Storage trigger on bucket for eventType, the 2nd gen name of the event.
func (m *Mock) gen1StorageTargets(ctx context.Context, bucket, eventType string) (names []string) {
	direct, ok := gen1StorageEventType(eventType)
	if !ok {
		return nil
	}

	metas, _ := m.ListGen1Metadata(ctx) // best effort, like the delivery

	// A 1st gen trigger observes resources of the function's own project only.
	owner := m.bucketProject(ctx, bucket)

	for i := range metas {
		if owner != "" && !containers.InProject(metas[i].Name, owner) {
			continue
		}

		if gen1StorageTriggerMatches(metas[i].EventTrigger, bucket, direct) {
			names = append(names, metas[i].Name)
		}
	}

	return names
}

// bucketProject is the project that owns bucket, "" when unknown.
func (m *Mock) bucketProject(ctx context.Context, bucket string) string {
	store, ok := m.objects.(bucketOwner)
	if !ok {
		return ""
	}

	owner, err := store.BucketProject(ctx, bucket)
	if err != nil {
		return ""
	}

	return owner
}

// gen1StorageTriggerMatches reports whether et is a 1st gen trigger for the
// event on the bucket projects/{project}/buckets/{bucket}.
func gen1StorageTriggerMatches(et *driver.Gen1EventTrigger, bucket, eventType string) bool {
	const (
		legacyChange  = "providers/cloud.storage/eventTypes/object.change"
		resourceParts = 4 // projects/{project}/buckets/{bucket}
	)

	if et == nil || (et.EventType != eventType && et.EventType != legacyChange) {
		return false
	}

	parts := strings.Split(et.Resource, "/")

	return len(parts) == resourceParts && parts[0] == projectsSegment && parts[2] == "buckets" && parts[3] == bucket
}

func gen1StorageEventType(gen2EventType string) (string, bool) {
	switch gen2EventType {
	case "google.cloud.storage.object.v1.finalized":
		return eventObjectFinalize, true
	case "google.cloud.storage.object.v1.deleted":
		return eventObjectDelete, true
	case "google.cloud.storage.object.v1.archived":
		return eventObjectArchive, true
	case "google.cloud.storage.object.v1.metadataUpdated":
		return eventObjectMetadataUpdate, true
	default:
		return "", false
	}
}

func storageTriggerMatches(et *driver.Gen2EventTrigger, bucket, eventType string) bool {
	if et == nil || et.EventType != eventType {
		return false
	}

	for _, f := range et.EventFilters {
		if f.Attribute == storageFilterBucket {
			return f.Value == bucket
		}
	}

	return false
}

func storageEvent(bucket, eventType string, resource []byte) ([]byte, error) {
	var obj struct {
		Name       string `json:"name"`
		Generation string `json:"generation"`
		Updated    string `json:"updated"`
	}

	if err := json.Unmarshal(resource, &obj); err != nil {
		return nil, err
	}

	return json.Marshal(gen2StorageEvent{
		SpecVersion: "1.0",
		Type:        eventType,
		// The project of a bucket's event source is always "_".
		Source:          "//storage.googleapis.com/projects/_/buckets/" + bucket,
		Subject:         "objects/" + obj.Name,
		ID:              bucket + "/" + obj.Name + "/" + obj.Generation,
		Time:            obj.Updated,
		DataContentType: "application/json",
		Data:            resource,
	})
}
