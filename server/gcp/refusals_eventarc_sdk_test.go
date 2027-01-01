package gcp_test

import (
	"context"

	"google.golang.org/api/eventarc/v1"
	"google.golang.org/api/option"
)

const eventarcParent = "projects/demo/locations/us-central1"

func eventFilters(pairs ...string) []*eventarc.EventFilter {
	var out []*eventarc.EventFilter
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, &eventarc.EventFilter{Attribute: pairs[i], Value: pairs[i+1]})
	}

	return out
}

func pubsubTrigger(change func(*eventarc.Trigger)) *eventarc.Trigger {
	t := &eventarc.Trigger{
		EventFilters: eventFilters("type", "google.cloud.pubsub.topic.v1.messagePublished"),
		Destination:  &eventarc.Destination{HttpEndpoint: &eventarc.HttpEndpoint{Uri: "http://10.0.0.2"}},
	}
	change(t)

	return t
}

// badTriggers sends the trigger requests Eventarc refuses.
func badTriggers() []refusal {
	create := func(id string, change func(*eventarc.Trigger)) func(context.Context, option.ClientOption) error {
		return sdkCall(eventarc.NewService, func(s *eventarc.Service) (any, error) {
			return s.Projects.Locations.Triggers.Create(eventarcParent, pubsubTrigger(change)).TriggerId(id).Do()
		})
	}
	to := func(d *eventarc.Destination) func(context.Context, option.ClientOption) error {
		return create("t", func(t *eventarc.Trigger) { t.Destination = d })
	}
	filters := func(pairs ...string) func(context.Context, option.ClientOption) error {
		return create("t", func(t *eventarc.Trigger) { t.EventFilters = eventFilters(pairs...) })
	}
	patch := func(mask string, change func(*eventarc.Trigger)) func(context.Context, option.ClientOption) error {
		refused := sdkCall(eventarc.NewService, func(s *eventarc.Service) (any, error) {
			return s.Projects.Locations.Triggers.Patch(eventarcParent+"/triggers/refused", pubsubTrigger(change)).UpdateMask(mask).Do()
		})

		return func(ctx context.Context, o option.ClientOption) error {
			_ = create("refused", func(*eventarc.Trigger) {})(ctx, o)

			return refused(ctx, o)
		}
	}
	none := func(*eventarc.Trigger) {}

	return []refusal{
		{"eventarc trigger without an id", create("", none)},
		{"eventarc trigger id", create("Bad_Id", none)},
		{"eventarc no filters", filters()},
		{"eventarc bucket filter", filters("type", "google.cloud.storage.object.v1.finalized")},
		{"eventarc service filter", filters("type", "google.cloud.audit.log.v1.written")},
		{"eventarc method filter", filters("type", "google.cloud.audit.log.v1.written", "serviceName", "s")},
		{"eventarc filter operator", create("t", func(t *eventarc.Trigger) { t.EventFilters[0].Operator = "like" })},
		{"eventarc type operator", create("t", func(t *eventarc.Trigger) { t.EventFilters[0].Operator = "match-path-pattern" })},
		{"eventarc too many labels", create("t", func(t *eventarc.Trigger) {
			t.Labels = map[string]string{}
			for i := range 65 {
				t.Labels[string(rune('a'+i))] = "v"
			}
		})},
		{"eventarc retry policy", create("t", func(t *eventarc.Trigger) { t.RetryPolicy = &eventarc.RetryPolicy{MaxAttempts: 3} })},
		{"eventarc no destination", to(nil)},
		{"eventarc two destinations", to(&eventarc.Destination{CloudFunction: "f", Workflow: "w"})},
		{"eventarc gke destination", to(&eventarc.Destination{Gke: &eventarc.GKE{Service: "s"}})},
		{"eventarc endpoint", to(&eventarc.Destination{HttpEndpoint: &eventarc.HttpEndpoint{Uri: "ftp://h"}})},
		{"eventarc missing function", to(&eventarc.Destination{CloudFunction: eventarcParent + "/functions/none"})},
		{"eventarc missing run service", to(&eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "none"}})},
		{"eventarc workflow name", to(&eventarc.Destination{Workflow: "w"})},
		{"eventarc missing workflow", to(&eventarc.Destination{Workflow: eventarcParent + "/workflows/none"})},
		{"eventarc channel name", create("t", func(t *eventarc.Trigger) { t.Channel = "c" })},
		{"eventarc missing channel", create("t", func(t *eventarc.Trigger) { t.Channel = eventarcParent + "/channels/none" })},
		{"eventarc missing topic", create("t", func(t *eventarc.Trigger) {
			t.Transport = &eventarc.Transport{Pubsub: &eventarc.Pubsub{Topic: "projects/demo/topics/none"}}
		})},
		{"eventarc topic of another event", create("t", func(t *eventarc.Trigger) {
			t.EventFilters = eventFilters("type", "google.cloud.storage.object.v1.finalized", "bucket", "b")
			t.Transport = &eventarc.Transport{Pubsub: &eventarc.Pubsub{Topic: "projects/demo/topics/none"}}
		})},
		{"eventarc patch mask", patch("uid", none)},
		{"eventarc patch filters", patch("eventFilters", func(t *eventarc.Trigger) { t.EventFilters = nil })},
		{"eventarc patch destination", patch("destination", func(t *eventarc.Trigger) { t.Destination = nil })},
		{"eventarc patch missing function", patch("destination", func(t *eventarc.Trigger) {
			t.Destination = &eventarc.Destination{CloudFunction: "none"}
		})},
		{"eventarc trigger that exists", func(ctx context.Context, o option.ClientOption) error {
			return create("refused", none)(ctx, o)
		}},
		{"eventarc missing trigger", sdkCall(eventarc.NewService, func(s *eventarc.Service) (any, error) {
			return s.Projects.Locations.Triggers.Get(eventarcParent + "/triggers/none").Do()
		})},
		{"eventarc missing provider", sdkCall(eventarc.NewService, func(s *eventarc.Service) (any, error) {
			return s.Projects.Locations.Providers.Get(eventarcParent + "/providers/none").Do()
		})},
	}
}
