package cloudfunctions_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestCreateChecksLocationAndName checks that a function is created only in a
// location Cloud Functions has for its generation, under the name of its URL.
func TestCreateChecksLocationAndName(t *testing.T) {
	engine := chaos.New(config.NewFakeClock(time.Unix(0, 0)))
	t.Cleanup(engine.Stop)

	collection := func(version, location string) string {
		return "/" + version + "/projects/demo/locations/" + location + "/functions"
	}

	for backend, drivers := range map[string]gcpserver.Drivers{
		"plain":   {CloudFunctions: cloudemu.NewGCP().CloudFunctions},
		"wrapped": {CloudFunctions: chaos.WrapServerless(cloudemu.NewGCP().CloudFunctions, engine)},
	} {
		ts := httptest.NewServer(gcpserver.New(drivers))
		t.Cleanup(ts.Close)

		for _, tc := range []struct{ version, location, name, want string }{
			{"v1", "mars-1", "", `location: "mars-1" is not a Cloud Functions location.`},
			{"v2", "mars-1", "", `location: "mars-1" is not a Cloud Functions location.`},
			{"v2", "-", "", `location: "-" is not a Cloud Functions location.`},
			{"v1", "europe-west4", "", `location: "europe-west4" does not support GEN_1 functions; use GEN_2 or another location.`},
			{"v1", "us-central1", "projects/other/locations/europe-west1/functions/fn",
				`function.name: "projects/other/locations/europe-west1/functions/fn" must match projects/demo/locations/us-central1/functions/{function}.`},
			{"v2", "us-central1", "projects/demo/locations/us-east1/functions/fn",
				`function.name: "projects/demo/locations/us-east1/functions/fn" must match projects/demo/locations/us-central1/functions/{function}.`},
		} {
			t.Run(backend+" "+tc.version+" "+tc.location+" "+tc.name, func(t *testing.T) {
				extra := ""
				if tc.name != "" {
					extra = `,"name":"` + tc.name + `"`
				}

				code, reply := send(t, http.MethodPost, ts.URL+collection(tc.version, tc.location)+"?functionId=fn", deployBody(tc.version, extra))
				wantRefusal(t, code, reply, tc.want)
			})
		}

		for version, locations := range map[string][]string{
			"v1": {"us-central1", "asia-east2", "us-west4"}, "v2": {"us-central1", "europe-west4", "me-central1"},
		} {
			for _, location := range locations {
				path := collection(version, location)
				extra := `,"name":"` + strings.TrimPrefix(path, "/"+version+"/") + `/named-` + version + `"`

				if code, reply := send(t, http.MethodPost, ts.URL+path, deployBody(version, extra)); code != http.StatusOK {
					t.Errorf("%s %s create in %s = %d %s", backend, version, location, code, reply)
				}
			}
		}
	}
}

// TestLocationsNameTheirGenerations checks that the v1 locations list has the
// 1st gen locations, and the v2 one says which generations each supports.
func TestLocationsNameTheirGenerations(t *testing.T) {
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithRegion("moon-base7"))))
	t.Cleanup(ts.Close)

	environments := func(version string) map[string][]string {
		t.Helper()

		code, reply := send(t, http.MethodGet, ts.URL+"/cloudfunctions.googleapis.com/"+version+"/projects/demo/locations", "")

		var out struct {
			Locations []struct {
				LocationID string `json:"locationId"`
				Metadata   struct{ Environments []string }
			}
		}
		if err := json.Unmarshal([]byte(reply), &out); err != nil || code != http.StatusOK {
			t.Fatalf("%s locations = %d %s", version, code, reply)
		}

		byID := map[string][]string{}
		for _, l := range out.Locations {
			byID[l.LocationID] = l.Metadata.Environments
		}

		return byID
	}

	v1, v2 := environments("v1"), environments("v2")

	for id, want := range map[string][]string{
		"us-central1": {"GEN_1", "GEN_2"}, "europe-west4": {"GEN_2"}, "moon-base7": {"GEN_1", "GEN_2"},
	} {
		if !slices.Equal(v2[id], want) {
			t.Errorf("v2 environments of %s = %v, want %v", id, v2[id], want)
		}

		if _, listed := v1[id]; listed != (len(want) > 1) {
			t.Errorf("v1 list has %s: %v", id, listed)
		}
	}
}

// TestLabelsAndEnvironmentVariablesAreChecked checks the label and environment
// variable rules of a create and a patch in both APIs. A refused patch changes
// nothing.
func TestLabelsAndEnvironmentVariablesAreChecked(t *testing.T) {
	engine := chaos.New(config.NewFakeClock(time.Unix(0, 0)))
	t.Cleanup(engine.Stop)

	const labelRule = ": keys and values can contain only lowercase letters, numeric characters, underscores, and dashes, " +
		"with at most 63 characters, and a key must start with a letter."

	labels := func(v string) string { return `"labels":` + v }
	env := func(version, v string) string {
		if version == "v1" {
			return `"environmentVariables":` + v
		}

		return `"serviceConfig":{"environmentVariables":` + v + `}`
	}

	for backend, drivers := range map[string]gcpserver.Drivers{
		"plain":   {CloudFunctions: cloudemu.NewGCP().CloudFunctions},
		"wrapped": {CloudFunctions: chaos.WrapServerless(cloudemu.NewGCP().CloudFunctions, engine)},
	} {
		ts := httptest.NewServer(gcpserver.New(drivers))
		t.Cleanup(ts.Close)

		for version, envField := range map[string]string{
			"v1": "function.environment_variables", "v2": "function.service_config.environment_variables",
		} {
			url := ts.URL + map[string]string{"v1": v1Functions, "v2": v2Functions}[version]
			long := strings.Repeat("a", 64)

			if code, reply := send(t, http.MethodPost, url+"?functionId=kept"+version, deployBody(version,
				","+labels(`{"team":"a-1_b","empty":"","ключ":"значение"}`)+","+env(version, `{"lower":"A=B","GOOGLE_X":"","_X_GOOGLE_":"1"}`),
			)); code != http.StatusOK {
				t.Fatalf("%s create with valid maps = %d %s", version, code, reply)
			}

			for _, tc := range []struct{ fields, want string }{
				{labels(`{"BAD KEY":"v"}`), `function.labels: invalid label key "BAD KEY"` + labelRule},
				{labels(`{"1st":"v"}`), `function.labels: invalid label key "1st"` + labelRule},
				{labels(`{"":"v"}`), `function.labels: invalid label key ""` + labelRule},
				{labels(`{"` + long + `":"v"}`), `function.labels: invalid label key "` + long + `"` + labelRule},
				{labels(`{"team":"Va lue!"}`), `function.labels: invalid value "Va lue!" of label "team"` + labelRule},
				{labels(`{"team":"` + long + `"}`), `function.labels: invalid value "` + long + `" of label "team"` + labelRule},
				{env(version, `{"A=B":"c"}`), envField + `: invalid key "A=B", keys can't contain the '=' character.`},
				{env(version, `{"X_GOOGLE_FOO":"1"}`), envField + `: invalid key "X_GOOGLE_FOO", keys can't contain the prefix X_GOOGLE_.`},
				{env(version, `{"":"1"}`), envField + `: invalid key "", keys can't be an empty string.`},
			} {
				t.Run(backend+" "+version+" "+tc.fields, func(t *testing.T) {
					code, reply := send(t, http.MethodPost, url+"?functionId=refused", deployBody(version, ","+tc.fields))
					wantRefusal(t, code, reply, tc.want)

					_, before := send(t, http.MethodGet, url+"/kept"+version, "")

					code, reply = send(t, http.MethodPatch, url+"/kept"+version, "{"+tc.fields+"}")
					wantRefusal(t, code, reply, tc.want)

					if _, after := send(t, http.MethodGet, url+"/kept"+version, ""); after != before {
						t.Errorf("a refused patch changed the function: %s", after)
					}
				})
			}
		}
	}
}
