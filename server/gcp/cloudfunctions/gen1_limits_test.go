package cloudfunctions_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const invalidTimeout = "Invalid value at 'function.timeout' (type.googleapis.com/google.protobuf.Duration), "

// TestGen1LimitsAreEnforced checks the memory tiers, timeout and instance counts
// of a v1 create and patch. A refused patch changes nothing.
func TestGen1LimitsAreEnforced(t *testing.T) {
	engine := chaos.New(config.NewFakeClock(time.Unix(0, 0)))
	t.Cleanup(engine.Stop)

	const memory = "must be one of [128 256 512 1024 2048 4096 8192]."

	for backend, drivers := range map[string]gcpserver.Drivers{
		"plain":   {CloudFunctions: cloudemu.NewGCP().CloudFunctions},
		"wrapped": {CloudFunctions: chaos.WrapServerless(cloudemu.NewGCP().CloudFunctions, engine)},
	} {
		ts := httptest.NewServer(gcpserver.New(drivers))
		t.Cleanup(ts.Close)

		url := ts.URL + v1Functions
		if code, reply := send(t, http.MethodPost, url+"?functionId=kept",
			deployBody("v1", `,"timeout":"120s","maxInstances":4`)); code != http.StatusOK {
			t.Fatalf("create = %d %s", code, reply)
		}

		for _, tc := range []struct{ mask, fields, want string }{
			{"availableMemoryMb", `"availableMemoryMb":-5`, "function.available_memory_mb: invalid value -5, " + memory},
			{"availableMemoryMb", `"availableMemoryMb":100`, "function.available_memory_mb: invalid value 100, " + memory},
			{"timeout", `"timeout":"541s"`, "function.timeout: invalid value 541s, must be positive and at most 540s."},
			{"timeout", `"timeout":"540.001s"`, "function.timeout: invalid value 541s, must be positive and at most 540s."},
			{"timeout", `"timeout":"9999s"`, "function.timeout: invalid value 9999s, must be positive and at most 540s."},
			{"timeout", `"timeout":"-5s"`, "function.timeout: invalid value -5s, must be positive and at most 540s."},
			{"timeout", `"timeout":"-0.5s"`, "function.timeout: invalid value -1s, must be positive and at most 540s."},
			{"timeout", `"timeout":"abc"`, invalidTimeout + `"abc"`},
			{"timeout", `"timeout":"90"`, invalidTimeout + `"90"`},
			{"timeout", `"timeout":"1m"`, invalidTimeout + `"1m"`},
			{"timeout", `"timeout":"1.0123456789s"`, invalidTimeout + `"1.0123456789s"`},
			{"timeout", `"timeout":""`, invalidTimeout + `""`},
			{"timeout", `"timeout":90`, invalidTimeout + `90`},
			{"maxInstances", `"maxInstances":-3`, "function.max_instances: invalid value -3, must not be negative."},
			{"minInstances", `"minInstances":-1`, "function.min_instances: invalid value -1, must not be negative."},
			{"minInstances,maxInstances", `"maxInstances":1,"minInstances":5`,
				"function.min_instances: 5 must not be greater than max_instances 1."},
		} {
			t.Run(backend+" "+tc.fields, func(t *testing.T) {
				code, reply := send(t, http.MethodPost, url+"?functionId=refused", deployBody("v1", ","+tc.fields))
				wantRefusal(t, code, reply, tc.want)

				if code, _ = send(t, http.MethodGet, url+"/refused", ""); code != http.StatusNotFound {
					t.Errorf("get after the refused create = %d, want 404", code)
				}

				_, before := send(t, http.MethodGet, url+"/kept", "")

				for _, query := range []string{"?updateMask=" + tc.mask, ""} {
					code, reply = send(t, http.MethodPatch, url+"/kept"+query, "{"+tc.fields+"}")
					wantRefusal(t, code, reply, tc.want)
				}

				if _, after := send(t, http.MethodGet, url+"/kept", ""); after != before {
					t.Errorf("a refused patch changed the function: %s", after)
				}
			})
		}

		// The stored maxInstances limits a patch of minInstances alone.
		code, reply := send(t, http.MethodPatch, url+"/kept?updateMask=minInstances", `{"minInstances":5}`)
		wantRefusal(t, code, reply, "function.min_instances: 5 must not be greater than max_instances 4.")
	}
}

// TestSDKGen1ValidLimits checks the limits a v1 function can have, and that a
// timeout keeps its fraction of a second.
func TestSDKGen1ValidLimits(t *testing.T) {
	v1, v2 := newBothGenerations(t)
	fns := v1.Projects.Locations.Functions

	for sent, want := range map[string]string{
		"": "60s", "1s": "1s", "540s": "540s", "30.5s": "30.500s", "0.25s": "0.250s", "45.000s": "45s", "1.000001s": "1.000001s",
	} {
		id := "t" + strings.ReplaceAll(sent, ".", "-")
		createGen1(t, v1, id, &cloudfunctions.CloudFunction{
			HttpsTrigger: &cloudfunctions.HttpsTrigger{}, Timeout: sent, AvailableMemoryMb: 8192, MinInstances: 5,
		})

		got, err := fns.Get(runParent + "/functions/" + id).Do()
		if err != nil || got.Timeout != want || got.AvailableMemoryMb != 8192 || got.MinInstances != 5 {
			t.Errorf("function with timeout %q = %+v, %v; want timeout %s", sent, got, err, want)
		}
	}

	name := runParent + "/functions/t30-5s"

	// A field outside the mask is not written, so its limits do not matter.
	if _, err := fns.Patch(name, &cloudfunctions.CloudFunction{Description: "d", Timeout: "9999s", MaxInstances: 1}).
		UpdateMask("description").Do(); err != nil {
		t.Fatalf("patch of the description: %v", err)
	}

	if got, err := fns.Get(name).Do(); err != nil || got.Timeout != "30.500s" {
		t.Errorf("after a patch of the description = %+v, %v", got, err)
	}

	if got, err := v2.Projects.Locations.Functions.Get(name).Do(); err != nil || got.ServiceConfig.TimeoutSeconds != 31 {
		t.Errorf("v2 function = %+v, %v; want timeoutSeconds 31", got, err)
	}

	for _, tc := range []struct{ sent, want string }{{"12s", "12s"}, {"9.75s", "9.750s"}, {"", "60s"}} {
		if _, err := fns.Patch(name, &cloudfunctions.CloudFunction{Timeout: tc.sent}).UpdateMask("timeout").Do(); err != nil {
			t.Fatalf("patch timeout %q: %v", tc.sent, err)
		}

		if got, err := fns.Get(name).Do(); err != nil || got.Timeout != tc.want {
			t.Errorf("after a patch to %q = %+v, %v; want %s", tc.sent, got, err, tc.want)
		}
	}
}
