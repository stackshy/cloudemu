package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestProjectNumberInNames names a project by its number in the path and in the
// full resource names of the body, as a client set up with the number does.
func TestProjectNumberInNames(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(clock))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	p := "projects/" + cloud.ResourceManager.NumberForID("demo")
	queue := p + "/locations/us-central1/queues/q1"
	docs := p + "/databases/(default)/documents"
	spanner := p + "/instances/inst-1"

	// send stops at the first refusal: each step builds on the one before.
	send := func(name, method, path, body, want string) string {
		t.Helper()

		code, got := do(t, ts, method, path, body)
		if code != http.StatusOK || !strings.Contains(strings.ReplaceAll(got, `": `, `":`), want) {
			t.Fatalf("%s: %d %s, want %s", name, code, got, want)
		}

		return got
	}

	send("create queue", http.MethodPost, "/v2/"+p+"/locations/us-central1/queues", `{"name":"`+queue+`"}`, `/queues/q1"`)
	send("create task", http.MethodPost, "/v2/"+queue+"/tasks",
		`{"task":{"name":"`+queue+`/tasks/t1","httpRequest":{"url":"http://127.0.0.1:1/"}}}`, `/tasks/t1"`)

	// The Firestore client looks for the names it sent in the answer.
	send("commit", http.MethodPost, "/v1/"+docs+":commit",
		`{"writes":[{"update":{"name":"`+docs+`/users/ann","fields":{"age":{"integerValue":"7"}}}}]}`, `"commitTime"`)
	send("batchGet", http.MethodPost, "/v1/"+docs+":batchGet", `{"documents":["`+docs+`/users/ann"]}`, `"name":"`+docs+`/users/ann"`)

	send("create instance", http.MethodPost, "/v1/"+p+"/instances",
		`{"instanceId":"inst-1","instance":{"config":"`+p+`/instanceConfigs/regional-us-central1","displayName":"Inst 1","nodeCount":1}}`, `"config":"projects/demo/instanceConfigs/regional-us-central1"`)
	send("create database", http.MethodPost, "/v1/"+spanner+"/databases", "{\"createStatement\":\"CREATE DATABASE `db-1`\"}", "projects/demo/instances/inst-1/databases/db-1")
	send("create backup", http.MethodPost, "/v1/"+spanner+"/backups?backupId=bk-1",
		`{"database":"`+spanner+`/databases/db-1","expireTime":"`+clock.Now().Add(72*time.Hour).Format(time.RFC3339)+`"}`,
		`"database":"projects/demo/instances/inst-1/databases/db-1"`)
	send("restore backup", http.MethodPost, "/v1/"+spanner+"/databases:restore",
		`{"databaseId":"db-2","backup":"`+spanner+`/backups/bk-1"}`, "projects/demo/instances/inst-1/databases/db-2")

	for _, want := range []string{`"name":"projects/demo/instances/inst-1/databases/db-2"`, `"backup":"projects/demo/instances/inst-1/backups/bk-1"`} {
		send("read restored database", http.MethodGet, "/v1/"+spanner+"/databases/db-2", "", want)
	}

	channel := send("create channel", http.MethodPost, "/v3/"+p+"/notificationChannels",
		`{"type":"email","displayName":"mail","labels":{"email_address":"a@example.com"}}`, `"name"`)
	_, id, _ := strings.Cut(channel, "/notificationChannels/")
	id, _, _ = strings.Cut(id, `"`)

	send("create alert policy", http.MethodPost, "/v3/"+p+"/alertPolicies", `{"displayName":"cpu","combiner":"OR","conditions":[{"displayName":"high",`+
		`"conditionThreshold":{"filter":"metric.type=\"compute.googleapis.com/instance/cpu/utilization\" AND resource.type=\"gce_instance\"",`+
		`"comparison":"COMPARISON_GT","thresholdValue":0.5,"duration":"60s"}}],"notificationChannels":["`+p+`/notificationChannels/`+id+`"]}`,
		"projects/demo/notificationChannels/"+id)

	send("write log", http.MethodPost, "/v2/entries:write",
		`{"logName":"`+p+`/logs/app","resource":{"type":"global"},"entries":[{"textPayload":"hi"}]}`, "{}")
	send("list logs", http.MethodGet, "/v2/"+p+"/logs", "", p+"/logs/app")
}
