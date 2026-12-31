package admin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/server/admin"
)

// faultControl is a control plane with the inject and chaos endpoints on.
func faultControl(clock config.Clock) (*admin.Control, *inject.Injector, *chaos.Engine) {
	c, _ := tokenControl("")
	inj, engine := inject.NewInjector(), chaos.New(clock)
	c.SetFaults(inj, engine)

	return c, inj, engine
}

func send(c http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(method, admin.Prefix+path, strings.NewReader(body)))

	return rec
}

func s3Call(operation string) *config.Call {
	return &config.Call{Op: config.Op{Service: "storage", Native: "s3", Operation: operation, CanFail: true}, Cloud: "aws"}
}

// TestInjectSetListDelete: a posted rule fails the call it names with its
// code and message, GET lists it, and DELETE removes only what its query
// names.
func TestInjectSetListDelete(t *testing.T) {
	c, inj, _ := faultControl(config.RealClock{})

	const put = `{"cloud":"aws","service":"storage","native":"s3","operation":"PutObject","code":"Throttled",` +
		`"message":"slow down","policy":{"type":"countdown","n":2}}`

	require.Equal(t, http.StatusOK, send(c, http.MethodPost, "inject", put).Code)
	require.Equal(t, http.StatusOK, send(c, http.MethodPost, "inject", `{"native":"s3","operation":"GetObject","code":"Unavailable"}`).Code)

	err := inj.Check(s3Call("PutObject"))
	assert.True(t, cerrors.IsThrottled(err))
	assert.Equal(t, "slow down", cerrors.Message(err))

	assert.JSONEq(t, `{"rules":[
		{"cloud":"aws","service":"storage","native":"s3","operation":"PutObject","code":"Throttled","message":"slow down",
		 "policy":{"type":"countdown","n":1}},
		{"native":"s3","operation":"GetObject","code":"Unavailable","message":"injected Unavailable","policy":{"type":"always"}}
	]}`, send(c, http.MethodGet, "inject", "").Body.String())

	assert.JSONEq(t, `{"removed":0}`, send(c, http.MethodDelete, "inject?native=gcs", "").Body.String())
	assert.JSONEq(t, `{"removed":1}`, send(c, http.MethodDelete, "inject?native=s3&operation=PutObject", "").Body.String())
	assert.NoError(t, inj.Check(s3Call("PutObject")))
	assert.Error(t, inj.Check(s3Call("GetObject")))

	assert.JSONEq(t, `{"removed":1}`, send(c, http.MethodDelete, "inject", "").Body.String())
	assert.JSONEq(t, `{"rules":[]}`, send(c, http.MethodGet, "inject", "").Body.String())
}

func TestInjectPolicies(t *testing.T) {
	tests := []struct {
		policy string
		want   []bool // which of the first four calls fail
	}{
		{`{"type":"always"}`, []bool{true, true, true, true}},
		{`{"type":"nth","n":2}`, []bool{false, true, false, true}},
		{`{"type":"countdown","n":2}`, []bool{true, true, false, false}},
		{`{"type":"probabilistic","p":1}`, []bool{true, true, true, true}},
	}

	for _, tc := range tests {
		t.Run(tc.policy, func(t *testing.T) {
			c, inj, _ := faultControl(config.RealClock{})

			rec := send(c, http.MethodPost, "inject", `{"native":"s3","code":"Internal","policy":`+tc.policy+`}`)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body)

			var got struct{ Policy json.RawMessage }
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.JSONEq(t, tc.policy, string(got.Policy))

			for i, want := range tc.want {
				assert.Equal(t, want, inj.Check(s3Call("PutObject")) != nil, "call %d", i+1)
			}
		})
	}
}

// TestInjectRefuses: a request that could not do what it says answers 400
// with the reason, and changes nothing.
func TestInjectRefuses(t *testing.T) {
	tests := []struct {
		name, method, path, body string
		status                   int
		want                     string
	}{
		{"unknown code", http.MethodPost, "inject", `{"native":"s3","code":"Frob"}`, 400, "Throttled"},
		{"no code", http.MethodPost, "inject", `{"native":"s3"}`, 400, "unknown code"},
		{"code OK", http.MethodPost, "inject", `{"native":"s3","code":"OK"}`, 400, "unknown code"},
		{"unknown cloud", http.MethodPost, "inject", `{"cloud":"ibm","code":"Internal"}`, 400, "openshift"},
		{"no filter", http.MethodPost, "inject", `{"operation":"PutObject","code":"Internal"}`, 400, "at least one"},
		{"unknown policy", http.MethodPost, "inject", `{"native":"s3","code":"Internal","policy":{"type":"often"}}`, 400, "countdown"},
		{"nth of zero", http.MethodPost, "inject", `{"native":"s3","code":"Internal","policy":{"type":"nth"}}`, 400, "1 or more"},
		{"countdown below one", http.MethodPost, "inject", `{"native":"s3","code":"Internal","policy":{"type":"countdown","n":-1}}`, 400, "1 or more"},
		{"probability above one", http.MethodPost, "inject", `{"native":"s3","code":"Internal","policy":{"type":"probabilistic","p":2}}`, 400, "at most 1"},
		{"unknown field", http.MethodPost, "inject", `{"native":"s3","op":"PutObject","code":"Internal"}`, 400, `unknown field`},
		{"not JSON", http.MethodPost, "inject", `native=s3`, 400, "invalid"},
		{"two values", http.MethodPost, "inject", `{"native":"s3","code":"Internal"} {}`, 400, "more than one"},
		{"too large", http.MethodPost, "inject", `{"message":"` + strings.Repeat("x", 1<<20) + `"}`, 400, "1 MiB"},
		{"mistyped delete", http.MethodDelete, "inject?nativ=s3", "", 400, "nativ"},
		{"empty delete value", http.MethodDelete, "inject?native=", "", 400, "not empty"},
		{"PUT", http.MethodPut, "inject", "", 405, "GET, POST or DELETE"},
		{"path below", http.MethodGet, "inject/1", "", 200, ""}, // the extra handler's
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, inj, _ := faultControl(config.RealClock{})
			inj.Set(inject.Rule{Native: "sqs"}, cerrors.New(cerrors.Internal, "kept"), inject.Always{})

			rec := send(c, tc.method, tc.path, tc.body)
			assert.Equal(t, tc.status, rec.Code, rec.Body)
			assert.Contains(t, rec.Body.String(), tc.want)
			assert.Len(t, inj.Rules(), 1)
		})
	}
}

// TestInjectAndChaosNeedToken: with an admin token set, both endpoints refuse
// a caller without it.
func TestInjectAndChaosNeedToken(t *testing.T) {
	c, inj, engine := faultControl(config.RealClock{})
	c.RequireToken(testToken)

	for _, path := range []string{"inject", "chaos", "chaos/c-1"} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			assert.Equal(t, http.StatusUnauthorized, serve(c, method, admin.Prefix+path, "").Code, "%s %s", method, path)
		}
	}

	assert.Empty(t, inj.Rules())
	assert.Empty(t, engine.Active())
	assert.Equal(t, http.StatusOK, serve(c, http.MethodGet, admin.Prefix+"inject", "Bearer "+testToken).Code)
	assert.Equal(t, http.StatusOK, serve(c, http.MethodGet, admin.Prefix+"chaos", "Bearer "+testToken).Code)
}
