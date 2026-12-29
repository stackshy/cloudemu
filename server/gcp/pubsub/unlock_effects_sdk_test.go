package pubsub_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	pubsubv1 "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestUnlockEffectsSDK checks that the metric of a push arrives after a publish.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{PubSub: cloud.PubSub, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := pubsubv1.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	const topic = "projects/demo/topics/orders"
	_, err = svc.Projects.Topics.Create(topic, &pubsubv1.Topic{}).Context(ctx).Do()
	require.NoError(t, err)

	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(endpoint.Close)

	_, err = svc.Projects.Subscriptions.Create("projects/demo/subscriptions/push", &pubsubv1.Subscription{
		Topic: topic, PushConfig: &pubsubv1.PushConfig{PushEndpoint: endpoint.URL},
	}).Context(ctx).Do()
	require.NoError(t, err)

	_, err = svc.Projects.Topics.Publish(topic, &pubsubv1.PublishRequest{Messages: []*pubsubv1.PubsubMessage{{Data: "aGk="}}}).Context(ctx).Do()
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		metrics, err := cloud.CloudMonitoring.ListMetrics(ctx, "pubsub.googleapis.com")

		return err == nil && slices.Contains(metrics, "subscription/push_request_count")
	}, 5*time.Second, 10*time.Millisecond)
}
