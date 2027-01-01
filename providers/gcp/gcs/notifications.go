package gcs

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/internal/gcsobject"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Event types of a notification config
// (https://cloud.google.com/storage/docs/pubsub-notifications#events).
const (
	eventFinalize = "OBJECT_FINALIZE"
	eventDelete   = "OBJECT_DELETE"
	// eventArchive is a live version that became noncurrent.
	eventArchive        = "OBJECT_ARCHIVE"
	eventMetadataUpdate = "OBJECT_METADATA_UPDATE"
)

const (
	// apiBaseURL starts the links of an object a library call changed.
	apiBaseURL = "https://storage.googleapis.com"
	// pubsubTopicPrefix may start the topic of a notification config.
	pubsubTopicPrefix = "//pubsub.googleapis.com/"
)

// EventPublisher publishes an object change to the topic of a notification
// config. Pub/Sub implements it.
type EventPublisher interface {
	PublishEvent(ctx context.Context, project, topic string, msg *mqdriver.PubSubMessage) mqdriver.PubSubMessage
}

// EventReceiver gets every object change and delivers it to the triggers that
// filter on the bucket. Cloud Functions and Eventarc implement it. eventType is
// the CloudEvents type and resource the storage#object JSON.
type EventReceiver interface {
	InvokeForObjectEvent(ctx context.Context, bucket, eventType string, resource []byte)
}

// SetEventPublisher wires Pub/Sub, so an object change reaches the topics of the
// bucket's notification configs.
func (m *Mock) SetEventPublisher(p EventPublisher) { m.publisher = p }

// SetEventReceivers wires the services with storage triggers.
func (m *Mock) SetEventReceivers(r ...EventReceiver) { m.receivers = r }

// objectChange is one event of a write or a delete.
type objectChange struct {
	event string
	at    time.Time
	info  driver.ObjectInfo
	// extra holds the attributes only some events have.
	extra map[string]string
}

func (m *Mock) change(bkt *bucketMeta, event string, obj *gcsObject, extra map[string]string) objectChange {
	info := toInfo(obj)
	info.RetentionExpiration = retentionExpiration(bkt, obj)

	return objectChange{event: event, at: m.opts.Clock.Now().UTC(), info: info, extra: extra}
}

// written lists the events of a write: ARCHIVE (versioned bucket) or DELETE for
// the live object it replaced, if any, then FINALIZE for the new one.
func (m *Mock) written(bkt *bucketMeta, obj, replaced *gcsObject) []objectChange {
	if replaced == nil {
		return []objectChange{m.change(bkt, eventFinalize, obj, nil)}
	}

	gone := eventDelete
	if bkt.settings.Load().versioning {
		gone = eventArchive
	}

	return []objectChange{
		m.change(bkt, gone, replaced, map[string]string{"overwrittenByGeneration": strconv.FormatInt(obj.Generation, 10)}),
		m.change(bkt, eventFinalize, obj, map[string]string{"overwroteGeneration": strconv.FormatInt(replaced.Generation, 10)}),
	}
}

// emit sends the events of a change once the call is over. A target that is
// missing or fails does not fail the call. The caller holds no lock.
func (m *Mock) emit(ctx context.Context, bucket string, changes ...objectChange) {
	lifecycle.Defer(ctx, func(ctx context.Context) {
		for i := range changes {
			m.send(ctx, bucket, &changes[i])
		}
	})
}

func (m *Mock) send(ctx context.Context, bucket string, c *objectChange) {
	base, ok := endpointctx.From(ctx)
	if !ok {
		base = apiBaseURL
	}

	resource, err := json.Marshal(gcsobject.New(&c.info, bucket, base))
	if err != nil {
		return
	}

	for _, r := range m.receivers {
		r.InvokeForObjectEvent(ctx, bucket, cloudEventType(c.event), resource)
	}

	if m.publisher == nil {
		return
	}

	configs, err := m.ListNotificationConfigs(ctx, bucket)
	if err != nil {
		return
	}

	for i := range configs {
		m.notify(ctx, bucket, c, &configs[i], resource)
	}
}

// cloudEventType is the type a storage trigger of Eventarc or of a 2nd gen
// function names for a notification event.
func cloudEventType(event string) string {
	const prefix = "google.cloud.storage.object.v1."

	switch event {
	case eventDelete:
		return prefix + "deleted"
	case eventArchive:
		return prefix + "archived"
	case eventMetadataUpdate:
		return prefix + "metadataUpdated"
	default:
		return prefix + "finalized"
	}
}

// notify publishes c to the topic of cfg if cfg asks for it. A config without
// event types asks for all.
func (m *Mock) notify(ctx context.Context, bucket string, c *objectChange, cfg *driver.GCSNotificationConfig, resource []byte) {
	project, topic := parsePubsubTopic(cfg.Topic)

	wanted := len(cfg.EventTypes) == 0 || slices.Contains(cfg.EventTypes, c.event)
	if topic == "" || !wanted || !strings.HasPrefix(c.info.Key, cfg.ObjectNamePrefix) {
		return
	}

	msg := &mqdriver.PubSubMessage{Attributes: map[string]string{
		"eventType":          c.event,
		"objectId":           c.info.Key,
		"bucketId":           bucket,
		"objectGeneration":   strconv.FormatInt(c.info.Generation, 10),
		"payloadFormat":      cfg.PayloadFormat,
		"notificationConfig": "projects/_/buckets/" + bucket + "/notificationConfigs/" + cfg.ID,
		"eventTime":          c.at.Format(time.RFC3339),
	}}

	maps.Copy(msg.Attributes, c.extra)
	maps.Copy(msg.Attributes, cfg.CustomAttributes)

	if cfg.PayloadFormat == driver.GCSPayloadFormatJSON {
		msg.Data = string(resource)
	}

	m.publisher.PublishEvent(ctx, project, topic, msg)
}

// parsePubsubTopic splits //pubsub.googleapis.com/projects/{p}/topics/{t}, or
// the same without the host. Both are empty for any other text.
func parsePubsubTopic(ref string) (project, topic string) {
	const topicParts = 4

	parts := strings.Split(strings.TrimPrefix(strings.TrimPrefix(ref, pubsubTopicPrefix), "/"), "/")
	if len(parts) != topicParts || parts[0] != "projects" || parts[2] != "topics" {
		return "", ""
	}

	return parts[1], parts[3]
}
