package admin_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// TestChaosApplyListStop: posted scenarios act on the calls their filter
// names until they expire on the server's clock or are stopped.
func TestChaosApplyListStop(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	c, _, engine := faultControl(clock)

	assert.JSONEq(t, `{"id":"c-1","scenario":"latency","cloud":"aws","service":"storage","latency":"200ms","expires":"2026-01-01T00:00:30Z"}`,
		send(c, http.MethodPost, "chaos", `{"scenario":"latency","cloud":"aws","service":"storage","duration":"30s","latency":"200ms"}`).Body.String())
	require.Equal(t, http.StatusOK, send(c, http.MethodPost, "chaos", `{"scenario":"outage","native":"s3","duration":"1m"}`).Code)
	require.Equal(t, http.StatusOK, send(c, http.MethodPost, "chaos", `{"scenario":"throttle","cloud":"gcp","duration":"1m","rps":5}`).Code)

	eff := engine.Check(s3Call("PutObject"))
	assert.Equal(t, 200*time.Millisecond, eff.Latency)
	assert.Equal(t, cerrors.Unavailable, cerrors.GetCode(eff.Error))

	clock.Advance(30 * time.Second)

	assert.JSONEq(t, `{"scenarios":[
		{"id":"c-2","scenario":"outage","native":"s3","expires":"2026-01-01T00:01:00Z"},
		{"id":"c-3","scenario":"throttle","cloud":"gcp","rps":5,"expires":"2026-01-01T00:01:00Z"}
	]}`, send(c, http.MethodGet, "chaos", "").Body.String())

	assert.Equal(t, http.StatusOK, send(c, http.MethodDelete, "chaos/c-2", "").Code)
	assert.Equal(t, http.StatusNotFound, send(c, http.MethodDelete, "chaos/c-2", "").Code)
	assert.NoError(t, engine.Check(s3Call("PutObject")).Error)

	assert.Equal(t, http.StatusOK, send(c, http.MethodDelete, "chaos", "").Code)
	assert.JSONEq(t, `{"scenarios":[]}`, send(c, http.MethodGet, "chaos", "").Body.String())
}

// TestChaosOneOperation: a scenario with an operation leaves the other
// operations of the service alone.
func TestChaosOneOperation(t *testing.T) {
	c, _, engine := faultControl(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))

	assert.JSONEq(t, `{"id":"c-1","scenario":"outage","native":"s3","operation":"PutObject","expires":"2026-01-01T00:00:30Z"}`,
		send(c, http.MethodPost, "chaos", `{"scenario":"outage","native":"s3","operation":"PutObject","duration":"30s"}`).Body.String())

	assert.Equal(t, cerrors.Unavailable, cerrors.GetCode(engine.Check(s3Call("PutObject")).Error))
	assert.NoError(t, engine.Check(s3Call("GetObject")).Error)
}

func TestChaosFailureRate(t *testing.T) {
	c, _, engine := faultControl(config.RealClock{})

	require.Equal(t, http.StatusOK, send(c, http.MethodPost, "chaos", `{"scenario":"failure","native":"s3","duration":"1m","rate":1}`).Code)
	assert.Equal(t, cerrors.Unavailable, cerrors.GetCode(engine.Check(s3Call("PutObject")).Error))
}

func TestChaosRefuses(t *testing.T) {
	tests := []struct {
		name, method, path, body string
		status                   int
		want                     string
	}{
		{"unknown scenario", http.MethodPost, "chaos", `{"scenario":"flood","native":"s3","duration":"1s"}`, 400, "throttle"},
		{"unknown cloud", http.MethodPost, "chaos", `{"scenario":"outage","cloud":"ibm","duration":"1s"}`, 400, "unknown cloud"},
		{"no filter", http.MethodPost, "chaos", `{"scenario":"outage","duration":"1s"}`, 400, "at least one"},
		{"operation alone", http.MethodPost, "chaos", `{"scenario":"outage","operation":"PutObject","duration":"1s"}`, 400, "at least one"},
		{"no duration", http.MethodPost, "chaos", `{"scenario":"outage","native":"s3"}`, 400, "duration"},
		{"negative duration", http.MethodPost, "chaos", `{"scenario":"outage","native":"s3","duration":"-1s"}`, 400, "duration"},
		{"no latency", http.MethodPost, "chaos", `{"scenario":"latency","native":"s3","duration":"1s"}`, 400, "latency"},
		{"no rate", http.MethodPost, "chaos", `{"scenario":"failure","native":"s3","duration":"1s"}`, 400, "rate"},
		{"no rps", http.MethodPost, "chaos", `{"scenario":"throttle","native":"s3","duration":"1s"}`, 400, "rps"},
		{"own id", http.MethodPost, "chaos", `{"id":"c-9","scenario":"outage","native":"s3","duration":"1s"}`, 400, "set by the server"},
		{"unknown field", http.MethodPost, "chaos", `{"scenario":"outage","native":"s3","duration":"1s","region":"x"}`, 400, "region"},
		{"unknown id", http.MethodDelete, "chaos/c-7", "", 404, "c-7"},
		{"id without prefix", http.MethodDelete, "chaos/1", "", 404, "no chaos scenario"},
		{"GET one", http.MethodGet, "chaos/c-1", "", 405, "DELETE"},
		{"PUT", http.MethodPut, "chaos", "", 405, "GET, POST or DELETE"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _, engine := faultControl(config.RealClock{})

			rec := send(c, tc.method, tc.path, tc.body)
			assert.Equal(t, tc.status, rec.Code, rec.Body)
			assert.Contains(t, rec.Body.String(), tc.want)
			assert.Empty(t, engine.Active())
		})
	}
}
