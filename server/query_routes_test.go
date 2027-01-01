package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// queryHandler serves one query API and the actions of its set.
type queryHandler struct {
	pathHandler
	api     QueryAPI
	actions []string
}

func (h queryHandler) Routes() []Route {
	return QueryRoutes(h.api, func(action string) bool {
		for _, a := range h.actions {
			if a == action {
				return true
			}
		}

		return false
	})
}

// TestQueryRoutes checks the order a query call is routed in: the service it
// is signed for, the endpoint host, the Version, and only then the action.
func TestQueryRoutes(t *testing.T) {
	lb := &queryHandler{api: QueryAPI{SigningName: "lb", Version: "2015-12-01", OtherVersions: []string{"2012-06-01"}}, actions: []string{"Create"}}
	users := &queryHandler{api: QueryAPI{SigningName: "users", Version: "2010-05-08"}, actions: []string{"Create", "List"}}
	srv := MustNew(testGates(), lb, users)

	const form = "application/x-www-form-urlencoded; charset=utf-8"

	cases := []struct {
		name, scope, host, action, version, contentType string
		header                                          map[string]string
		want                                            Handler
	}{
		{name: "signed, another service's action", scope: "lb", action: "List", contentType: form, want: lb},
		{name: "signed, another service's version", scope: "lb", action: "List", version: "2010-05-08", contentType: form, want: lb},
		{name: "signed, no action", scope: "lb", contentType: form, want: lb},
		{name: "signed, version of an API not served", scope: "lb", action: "Create", version: "2012-06-01", contentType: form},
		{name: "signed for no known service", scope: "other", action: "Create", version: "2010-05-08", contentType: form},
		{name: "unsigned, version", action: "Create", version: "2010-05-08", contentType: form, want: users},
		{name: "unsigned, version of an API not served", action: "Create", version: "2012-06-01", contentType: form},
		{name: "unsigned, host", host: "users.us-east-1.amazonaws.com:443", action: "Create", contentType: form, want: users},
		{name: "unsigned, host of one label", host: "users", action: "Create", contentType: form, want: lb},
		{name: "unsigned, only an action", action: "List", contentType: form, want: users},
		{name: "unsigned, unknown version", action: "List", version: "2099-01-01", contentType: form, want: users},
		{name: "unsigned, unknown action", action: "Frob", contentType: form},
		{name: "unsigned, no action", version: "2010-05-08", contentType: form},
		{name: "form that did not parse", scope: "lb", action: "Create"},
		{
			name: "JSON protocol", scope: "lb", action: "Create", contentType: form,
			header: map[string]string{"X-Amz-Target": "Lb.Create"},
		},
		{
			name: "CBOR protocol", scope: "lb", action: "Create", contentType: form,
			header: map[string]string{"Smithy-Protocol": "rpc-v2-cbor"},
		},
	}

	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Content-Type", form)

		if tc.host != "" {
			r.Host = tc.host
		}

		if tc.scope != "" {
			r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/"+tc.scope+"/aws4_request")
		}

		for k, v := range tc.header {
			r.Header.Set(k, v)
		}

		// The normalizer parses the form before routing.
		if tc.contentType != "" {
			r.Form = url.Values{}
			if tc.action != "" {
				r.Form.Set("Action", tc.action)
			}

			if tc.version != "" {
				r.Form.Set("Version", tc.version)
			}
		}

		if _, _, got := srv.Resolve(r); got != tc.want {
			t.Errorf("%s: handler %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestQueryRoutesInURL: a call may carry its parameters in the URL, and a
// request without an Action is no query call.
func TestQueryRoutesInURL(t *testing.T) {
	h := &queryHandler{api: QueryAPI{SigningName: "users", Version: "2010-05-08"}, actions: []string{"List"}}
	srv := MustNew(testGates(), h)

	for target, want := range map[string]Handler{
		"/?Action=List":                    h,
		"/?Action=Frob&Version=2010-05-08": h,
		"/?Action=Frob&X-Amz-Credential=AKID%2F20260101%2Fus-east-1%2Fusers%2Faws4_request": h,
		"/?Version=2010-05-08": nil,
		"/bucket/key":          nil,
	} {
		if _, _, got := srv.Resolve(httptest.NewRequest(http.MethodGet, target, nil)); got != want {
			t.Errorf("GET %s: handler %v, want %v", target, got, want)
		}
	}
}
