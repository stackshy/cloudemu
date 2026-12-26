package pubsub_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	gapic "cloud.google.com/go/pubsub/v2/apiv1"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestGAPICSchemaAndTopic drives the cloud.google.com/go/pubsub REST clients,
// which send every enum as a number. A schema create used to fail with "cannot
// unmarshal number into Go struct field schema.type of type string", and
// ValidateMessage with 405.
func TestGAPICSchemaAndTopic(t *testing.T) {
	const (
		parent    = "projects/demo"
		schemaRes = parent + "/schemas/order"
		topicRes  = parent + "/topics/orders"
		subRes    = parent + "/subscriptions/orders"
	)

	ctx := context.Background()

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client())}

	schemas, err := gapic.NewSchemaRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("NewSchemaRESTClient: %v", err)
	}

	topics, err := gapic.NewTopicAdminRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("NewTopicAdminRESTClient: %v", err)
	}

	subs, err := gapic.NewSubscriptionAdminRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("NewSubscriptionAdminRESTClient: %v", err)
	}

	def := &pubsubpb.Schema{Name: schemaRes, Type: pubsubpb.Schema_AVRO, Definition: `"int"`}

	if _, err = schemas.ValidateSchema(ctx, &pubsubpb.ValidateSchemaRequest{Parent: parent, Schema: def}); err != nil {
		t.Errorf("ValidateSchema: %v", err)
	}

	made, err := schemas.CreateSchema(ctx, &pubsubpb.CreateSchemaRequest{Parent: parent, SchemaId: "order", Schema: def})
	if err != nil {
		t.Fatalf("CreateSchema: %v", err)
	}

	if made.GetType() != pubsubpb.Schema_AVRO || made.GetName() != schemaRes {
		t.Errorf("created schema = %v", made)
	}

	last := &pubsubpb.Schema{Name: schemaRes, Type: pubsubpb.Schema_AVRO, Definition: `"string"`}
	if _, err = schemas.CommitSchema(ctx, &pubsubpb.CommitSchemaRequest{Name: schemaRes, Schema: last}); err != nil {
		t.Errorf("CommitSchema: %v", err)
	}

	topic, err := topics.CreateTopic(ctx, &pubsubpb.Topic{
		Name: topicRes, SchemaSettings: &pubsubpb.SchemaSettings{Schema: schemaRes, Encoding: pubsubpb.Encoding_JSON},
	})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	topic.SchemaSettings.Encoding = pubsubpb.Encoding_BINARY

	topic, err = topics.UpdateTopic(ctx, &pubsubpb.UpdateTopicRequest{
		Topic: topic, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"schema_settings"}},
	})
	if err != nil || topic.GetSchemaSettings().GetEncoding() != pubsubpb.Encoding_BINARY {
		t.Errorf("UpdateTopic = %v, %v; want BINARY", topic, err)
	}

	sub, err := subs.CreateSubscription(ctx, &pubsubpb.Subscription{Name: subRes, Topic: topicRes, AckDeadlineSeconds: 20})
	if err != nil || sub.GetState() != pubsubpb.Subscription_ACTIVE {
		t.Fatalf("CreateSubscription = %v, %v", sub, err)
	}

	// The fetched subscription goes back with its state as a number.
	sub.AckDeadlineSeconds = 30

	sub, err = subs.UpdateSubscription(ctx, &pubsubpb.UpdateSubscriptionRequest{
		Subscription: sub, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"ack_deadline_seconds"}},
	})
	if err != nil || sub.GetAckDeadlineSeconds() != 30 {
		t.Errorf("UpdateSubscription = %v, %v", sub, err)
	}

	stored := &pubsubpb.ValidateMessageRequest_Name{Name: schemaRes}
	sent := &pubsubpb.ValidateMessageRequest_Schema{Schema: def}

	for name, tc := range map[string]struct {
		req  *pubsubpb.ValidateMessageRequest
		code int
	}{
		"stored schema":  {&pubsubpb.ValidateMessageRequest{SchemaSpec: stored, Message: []byte(`"a"`), Encoding: pubsubpb.Encoding_JSON}, http.StatusOK},
		"no match":       {&pubsubpb.ValidateMessageRequest{SchemaSpec: stored, Message: []byte(`1`), Encoding: pubsubpb.Encoding_JSON}, http.StatusBadRequest},
		"sent schema":    {&pubsubpb.ValidateMessageRequest{SchemaSpec: sent, Message: []byte("\x02"), Encoding: pubsubpb.Encoding_BINARY}, http.StatusOK},
		"missing schema": {&pubsubpb.ValidateMessageRequest{SchemaSpec: &pubsubpb.ValidateMessageRequest_Name{Name: parent + "/schemas/gone"}, Encoding: pubsubpb.Encoding_JSON}, http.StatusNotFound},
	} {
		tc.req.Parent = parent

		_, err := schemas.ValidateMessage(ctx, tc.req)

		var gerr *googleapi.Error

		switch {
		case tc.code == http.StatusOK && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.code != http.StatusOK && (!errors.As(err, &gerr) || gerr.Code != tc.code):
			t.Errorf("%s: %v, want %d", name, err, tc.code)
		}
	}
}
