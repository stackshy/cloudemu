package eventarc

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// attrType is the event type attribute every event type is filtered on.
const attrType = "type"

// EventarcProviders lists a subset of Google's event providers: the sources
// whose events cloudemu knows the shape of.
func (*Mock) EventarcProviders(_ context.Context) []driver.EventarcProvider {
	document := []driver.EventarcAttribute{
		{Attribute: attrType, Required: true},
		{Attribute: "database", Required: true},
		{Attribute: "namespace"},
		{Attribute: "document", PathPatternSupported: true},
	}
	bucket := []driver.EventarcAttribute{{Attribute: attrType, Required: true}, {Attribute: "bucket", Required: true}}

	return []driver.EventarcProvider{
		{ID: "firestore.googleapis.com", DisplayName: "Cloud Firestore", EventTypes: []driver.EventarcEventType{
			{Type: "google.cloud.firestore.document.v1.created", Description: "Document created", Attributes: document},
			{Type: "google.cloud.firestore.document.v1.deleted", Description: "Document deleted", Attributes: document},
			{Type: "google.cloud.firestore.document.v1.updated", Description: "Document updated", Attributes: document},
			{Type: "google.cloud.firestore.document.v1.written", Description: "Document written", Attributes: document},
		}},
		{ID: "pubsub.googleapis.com", DisplayName: "Cloud Pub/Sub", EventTypes: []driver.EventarcEventType{{
			Type: "google.cloud.pubsub.topic.v1.messagePublished", Description: "Message published to a topic",
			Attributes: []driver.EventarcAttribute{{Attribute: attrType, Required: true}},
		}}},
		{ID: "storage.googleapis.com", DisplayName: "Cloud Storage", EventTypes: []driver.EventarcEventType{
			{Type: "google.cloud.storage.object.v1.archived", Description: "Object archived", Attributes: bucket},
			{Type: "google.cloud.storage.object.v1.deleted", Description: "Object deleted", Attributes: bucket},
			{Type: "google.cloud.storage.object.v1.finalized", Description: "Object finalized", Attributes: bucket},
			{Type: "google.cloud.storage.object.v1.metadataUpdated", Description: "Object metadata updated", Attributes: bucket},
		}},
	}
}
