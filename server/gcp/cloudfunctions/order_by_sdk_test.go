package cloudfunctions_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKGen2ListOrderBy checks the orderBy of the v2 list: a comma separated
// list of fields, each ascending unless "desc" follows it.
func TestSDKGen2ListOrderBy(t *testing.T) {
	v1, v2 := newBothGenerations(t)
	ctx := context.Background()

	for id, runtime := range map[string]string{"a": "python312", "b": "nodejs22", "c": "python312"} {
		body := gen2Body()
		body.BuildConfig.Runtime = runtime
		body.ServiceConfig = &cloudfunctions2.ServiceConfig{TimeoutSeconds: map[string]int64{"a": 100, "b": 90, "c": 60}[id]}

		if _, err := v2.Projects.Locations.Functions.Create(runParent, body).FunctionId(id).Context(ctx).Do(); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	createGen1(t, v1, "d", &cloudfunctions.CloudFunction{HttpsTrigger: &cloudfunctions.HttpsTrigger{}, Timeout: "70s"})

	list := func(orderBy string) *cloudfunctions2.ProjectsLocationsFunctionsListCall {
		return v2.Projects.Locations.Functions.List(runParent).OrderBy(orderBy).Context(ctx)
	}

	for orderBy, want := range map[string][]string{
		"":          {"a", "b", "c", "d"},
		"name":      {"a", "b", "c", "d"},
		"name asc":  {"a", "b", "c", "d"},
		"name desc": {"d", "c", "b", "a"},
		// Numbers compare as numbers: 60 < 100.
		"serviceConfig.timeoutSeconds":           {"c", "d", "b", "a"},
		"build_config.runtime desc,  name  desc": {"c", "a", "d", "b"},
		"environment,name desc":                  {"d", "c", "b", "a"},
		// No function has a trigger: the name decides.
		"eventTrigger.eventType desc": {"a", "b", "c", "d"},
	} {
		var got []string

		// Small pages check that the order holds across them.
		err := list(orderBy).PageSize(3).Pages(ctx, func(page *cloudfunctions2.ListFunctionsResponse) error {
			for _, fn := range page.Functions {
				got = append(got, fn.Name[len(runParent+"/functions/"):])
			}

			return nil
		})
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("orderBy %q = %v, %v, want %v", orderBy, got, err, want)
		}
	}

	for _, orderBy := range []string{"nosuchfield zzz", "nosuchfield", "name down", "name,", "name desc x", "buildConfig", "labels", "-"} {
		_, err := list(orderBy).Do()
		wantAPIError(t, err, http.StatusBadRequest)
	}
}

func TestGen2OrderByWithWrappedDriver(t *testing.T) {
	engine := chaos.New(config.NewFakeClock(time.Unix(0, 0)))
	t.Cleanup(engine.Stop)

	fn := chaos.WrapServerless(cloudemu.NewGCP().CloudFunctions, engine)
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudFunctions: fn}))
	t.Cleanup(ts.Close)

	svc, err := cloudfunctions2.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	list := svc.Projects.Locations.Functions.List(runParent)
	_, err = list.OrderBy("name down").Do()
	wantAPIError(t, err, http.StatusBadRequest)

	engine.Apply(chaos.ServiceOutage("serverless", time.Hour))

	_, err = list.OrderBy("name desc").Do()
	wantAPIError(t, err, http.StatusInternalServerError)
}
