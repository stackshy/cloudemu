package gcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	storagev1 "google.golang.org/api/storage/v1"
)

// The Cloud Storage JSON API answers a 401 with errors[], where clients read
// the reason. Other APIs keep the google.rpc body.
func TestAuthGateStorageErrorsCarryReasons(t *testing.T) {
	env := newAuthEnv(t, true)

	type item struct{ Domain, Reason, Message, LocationType, Location string }

	missing := item{"global", "required", "Login Required", "header", "Authorization"}
	invalid := item{"global", "authError", "Invalid Credentials", "header", "Authorization"}

	for _, tc := range []struct {
		name, path, bearer string
		want               *item
	}{
		{"missing", "/storage/v1/b?project=proj", "", &missing},
		{"invalid", "/storage/v1/b?project=proj", "bad", &invalid},
		{"upload", "/upload/storage/v1/b/bkt/o?name=x", "", &missing},
		{"resumable upload", "/resumable/upload/storage/v1/b/bkt/o?name=x", "", &missing},
		{"download", "/download/storage/v1/b/bkt/o/x?alt=media", "", &missing},
		{"path alias", "/storage.googleapis.com/storage/v1/b?project=proj", "", &missing},
		{"another API", saBase, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := env.getStatus(tc.path, tc.bearer)

			var got struct {
				Error struct {
					Code            int
					Message, Status string
					Errors          []item
				}
			}
			if err := json.Unmarshal([]byte(body), &got); err != nil {
				t.Fatalf("%v: %s", err, body)
			}

			if code != http.StatusUnauthorized || got.Error.Code != http.StatusUnauthorized {
				t.Fatalf("status %d: %s", code, body)
			}

			if tc.want == nil {
				if got.Error.Status != "UNAUTHENTICATED" || (len(got.Error.Errors) > 0 && got.Error.Errors[0].Location != "") {
					t.Fatalf("body %s, want the google.rpc shape", body)
				}

				return
			}

			if len(got.Error.Errors) != 1 || got.Error.Errors[0] != *tc.want || got.Error.Message != tc.want.Message {
				t.Fatalf("body %s, want errors[] %+v", body, *tc.want)
			}
		})
	}

	svc, err := storagev1.NewService(context.Background(), option.WithoutAuthentication(), option.WithEndpoint(env.ts.URL+"/storage/v1/"))
	if err != nil {
		t.Fatal(err)
	}

	var apiErr *googleapi.Error
	if _, err = svc.Buckets.List(authProject).Do(); !errors.As(err, &apiErr) || len(apiErr.Errors) != 1 || apiErr.Errors[0].Reason != "required" {
		t.Fatalf("SDK error = %#v, want reason required", err)
	}
}
