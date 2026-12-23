package eventarc_test

import (
	"context"
	"testing"

	eventarc "google.golang.org/api/eventarc/v1"
)

func TestSDKChannelLifecycle(t *testing.T) {
	svc, _ := newFullEventarcService(t)
	ctx := context.Background()
	chans := svc.Projects.Locations.Channels
	name := parent() + "/channels/partner"
	provider := parent() + "/providers/acme"

	if _, err := chans.Create(parent(), &eventarc.Channel{Name: name, Provider: provider}).
		ChannelId("partner").Context(ctx).Do(); err != nil {
		t.Fatalf("Channels.Create: %v", err)
	}

	ch, err := chans.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Channels.Get: %v", err)
	}

	if ch.State != "PENDING" || ch.ActivationToken == "" || ch.PubsubTopic == "" || ch.Uid == "" {
		t.Fatalf("channel = %+v, want PENDING with token and topic", ch)
	}

	conns := svc.Projects.Locations.ChannelConnections
	_, err = conns.Create(parent(), &eventarc.ChannelConnection{Channel: name, ActivationToken: "wrong"}).
		ChannelConnectionId("c1").Context(ctx).Do()
	wantGoogleAPIError(t, err, 400, "activation token")

	if _, err := conns.Create(parent(), &eventarc.ChannelConnection{Channel: name, ActivationToken: ch.ActivationToken}).
		ChannelConnectionId("c1").Context(ctx).Do(); err != nil {
		t.Fatalf("ChannelConnections.Create: %v", err)
	}

	conn, err := conns.Get(parent() + "/channelConnections/c1").Context(ctx).Do()
	if err != nil || conn.ActivationToken != "" {
		t.Fatalf("connection = %+v, %v; the activation token is input only", conn, err)
	}

	if ch, err = chans.Get(name).Context(ctx).Do(); err != nil || ch.State != "ACTIVE" {
		t.Fatalf("channel state = %v, %v; want ACTIVE", ch, err)
	}

	if _, err := chans.Patch(name, &eventarc.Channel{Labels: map[string]string{"a": "b"}}).
		UpdateMask("labels").Context(ctx).Do(); err != nil {
		t.Fatalf("Channels.Patch: %v", err)
	}

	list, err := chans.List(parent()).Context(ctx).Do()
	if err != nil || len(list.Channels) != 1 || list.Channels[0].Labels["a"] != "b" {
		t.Fatalf("Channels.List = %+v, %v", list, err)
	}

	if _, err := conns.Delete(parent() + "/channelConnections/c1").Context(ctx).Do(); err != nil {
		t.Fatalf("ChannelConnections.Delete: %v", err)
	}

	if ch, err = chans.Get(name).Context(ctx).Do(); err != nil || ch.State != "INACTIVE" {
		t.Fatalf("channel state = %v, %v; want INACTIVE once the provider disconnects", ch, err)
	}

	policy, err := chans.GetIamPolicy(name).Context(ctx).Do()
	if err != nil || policy.Etag == "" {
		t.Fatalf("GetIamPolicy = %+v, %v", policy, err)
	}

	if _, err := chans.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Channels.Delete: %v", err)
	}

	_, err = chans.Get(name).Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "Resource '"+name+"' was not found")
}

func TestSDKAdvancedResources(t *testing.T) {
	svc, _ := newFullEventarcService(t)
	ctx := context.Background()
	loc := svc.Projects.Locations
	bus := parent() + "/messageBuses/bus"
	pipe := parent() + "/pipelines/pipe"

	_, err := loc.Enrollments.Create(parent(), &eventarc.Enrollment{
		CelMatch: "true", MessageBus: bus, Destination: pipe,
	}).EnrollmentId("e1").Context(ctx).Do()
	wantGoogleAPIError(t, err, 404, "was not found")

	if _, err := loc.MessageBuses.Create(parent(), &eventarc.MessageBus{DisplayName: "d"}).
		MessageBusId("bus").Context(ctx).Do(); err != nil {
		t.Fatalf("MessageBuses.Create: %v", err)
	}

	_, err = loc.Pipelines.Create(parent(), &eventarc.Pipeline{}).
		PipelineId("pipe").Context(ctx).Do()
	wantGoogleAPIError(t, err, 400, "destinations")

	if _, err := loc.Pipelines.Create(parent(), &eventarc.Pipeline{
		Destinations: []*eventarc.GoogleCloudEventarcV1PipelineDestination{{Topic: "projects/p/topics/t"}},
	}).PipelineId("pipe").Context(ctx).Do(); err != nil {
		t.Fatalf("Pipelines.Create: %v", err)
	}

	if _, err := loc.Enrollments.Create(parent(), &eventarc.Enrollment{
		CelMatch: "true", MessageBus: bus, Destination: pipe,
	}).EnrollmentId("e1").Context(ctx).Do(); err != nil {
		t.Fatalf("Enrollments.Create: %v", err)
	}

	names, err := loc.MessageBuses.ListEnrollments(bus).Context(ctx).Do()
	if err != nil || len(names.Enrollments) != 1 {
		t.Fatalf("ListEnrollments = %+v, %v", names, err)
	}

	if _, err := loc.GoogleApiSources.Create(parent(), &eventarc.GoogleApiSource{Destination: bus}).
		GoogleApiSourceId("src").Context(ctx).Do(); err != nil {
		t.Fatalf("GoogleApiSources.Create: %v", err)
	}

	got, err := loc.MessageBuses.Get(bus).Context(ctx).Do()
	if err != nil || got.Etag == "" || got.Uid == "" {
		t.Fatalf("MessageBuses.Get = %+v, %v", got, err)
	}

	_, err = loc.MessageBuses.Delete(bus).Etag("stale").Context(ctx).Do()
	wantGoogleAPIError(t, err, 409, "etag")

	if _, err := loc.MessageBuses.Delete(bus).Etag(got.Etag).Context(ctx).Do(); err != nil {
		t.Fatalf("MessageBuses.Delete: %v", err)
	}
}

func TestSDKProvidersAndGoogleChannelConfig(t *testing.T) {
	svc, _ := newFullEventarcService(t)
	ctx := context.Background()

	list, err := svc.Projects.Locations.Providers.List(parent()).Context(ctx).Do()
	if err != nil || len(list.Providers) == 0 {
		t.Fatalf("Providers.List = %+v, %v", list, err)
	}

	p, err := svc.Projects.Locations.Providers.Get(parent() + "/providers/storage.googleapis.com").Context(ctx).Do()
	if err != nil || len(p.EventTypes) == 0 {
		t.Fatalf("Providers.Get = %+v, %v", p, err)
	}

	cfgName := parent() + "/googleChannelConfig"

	cfg, err := svc.Projects.Locations.GetGoogleChannelConfig(cfgName).Context(ctx).Do()
	if err != nil || cfg.Name != cfgName {
		t.Fatalf("GetGoogleChannelConfig = %+v, %v", cfg, err)
	}

	key := "projects/p/locations/l/keyRings/r/cryptoKeys/k"
	if _, err := svc.Projects.Locations.UpdateGoogleChannelConfig(cfgName,
		&eventarc.GoogleChannelConfig{CryptoKeyName: key}).UpdateMask("cryptoKeyName").Context(ctx).Do(); err != nil {
		t.Fatalf("UpdateGoogleChannelConfig: %v", err)
	}

	if cfg, err = svc.Projects.Locations.GetGoogleChannelConfig(cfgName).Context(ctx).Do(); err != nil ||
		cfg.CryptoKeyName != key {
		t.Fatalf("config after patch = %+v, %v", cfg, err)
	}
}
