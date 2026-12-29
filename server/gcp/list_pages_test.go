package gcp_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest/listpages"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestListPagesContinueAfterTheLastItem deletes the item of each page before it
// asks for the next one: no item is skipped.
func TestListPagesContinueAfterTheLastItem(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(clock))))
	t.Cleanup(ts.Close)

	const (
		project  = "projects/demo"
		repos    = "/v1/" + project + "/locations/us-central1/repositories"
		docs     = "/v1/" + project + "/databases/(default)/documents/scores"
		avro     = `{"type":"AVRO","definition":"{\"type\":\"record\",\"name\":\"R\",\"fields\":[{\"name\":\"f\",\"type\":\"string\"}]}"}`
		schemaOf = `{"schema":{"name":"projects/demo/schemas/rev",` + `"type":"AVRO","definition":"{\"type\":\"record\",\"name\":\"R\",` +
			`\"fields\":[{\"name\":\"f\",\"type\":\"string\"}]}"}}`
	)

	call := func(t *testing.T, method, path, body string) []byte {
		t.Helper()
		clock.Advance(time.Second)

		out, _ := listpages.Call(t, method, ts.URL+path, body, "Content-Type", "application/json")

		return out
	}
	// paged lists path, whose items are the objects under key.
	paged := func(t *testing.T, path, key, field string) func(token string) ([]string, string) {
		t.Helper()

		return func(token string) ([]string, string) {
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}

			out := call(t, http.MethodGet, path+sep+"pageSize=1&pageToken="+url.QueryEscape(token), "")

			return listpages.Items(t, out, key, field, "nextPageToken")
		}
	}
	deleter := func(t *testing.T, version string) func(name string) {
		t.Helper()

		return func(name string) { call(t, http.MethodDelete, version+name, "") }
	}
	names := func(collection string) []string {
		return []string{project + collection + "aaa", project + collection + "bbb", project + collection + "ccc"}
	}
	reversed := func(s []string) []string { return []string{s[2], s[1], s[0]} }

	tests := []struct {
		name string
		list func(t *testing.T) listpages.List
	}{
		{"pubsub topics", func(t *testing.T) listpages.List {
			want := names("/topics/")
			for _, n := range want {
				call(t, http.MethodPut, "/v1/"+n, "{}")
			}

			return listpages.List{Want: want, Page: paged(t, "/v1/"+project+"/topics", "topics", "name"), Delete: deleter(t, "/v1/")}
		}},
		{"pubsub subscriptions", func(t *testing.T) listpages.List {
			call(t, http.MethodPut, "/v1/"+project+"/topics/of-subs", "{}")

			want := names("/subscriptions/")
			for _, n := range want {
				call(t, http.MethodPut, "/v1/"+n, `{"topic":"projects/demo/topics/of-subs"}`)
			}

			return listpages.List{
				Want: want, Page: paged(t, "/v1/"+project+"/subscriptions", "subscriptions", "name"), Delete: deleter(t, "/v1/"),
			}
		}},
		{"pubsub subscriptions of a topic", func(t *testing.T) listpages.List {
			call(t, http.MethodPut, "/v1/"+project+"/topics/with-subs", "{}")

			want := names("/subscriptions/of-")
			for _, n := range want {
				call(t, http.MethodPut, "/v1/"+n, `{"topic":"projects/demo/topics/with-subs"}`)
			}

			return listpages.List{
				Want: want, Page: paged(t, "/v1/"+project+"/topics/with-subs/subscriptions", "subscriptions", ""),
				Delete: deleter(t, "/v1/"),
			}
		}},
		{"pubsub schemas", func(t *testing.T) listpages.List {
			want := names("/schemas/")
			for _, n := range want {
				call(t, http.MethodPost, "/v1/"+project+"/schemas?schemaId="+n[strings.LastIndex(n, "/")+1:], avro)
			}

			return listpages.List{Want: want, Page: paged(t, "/v1/"+project+"/schemas", "schemas", "name"), Delete: deleter(t, "/v1/")}
		}},
		{"pubsub schema revisions, newest first", func(t *testing.T) listpages.List {
			const schema = "/v1/" + project + "/schemas/rev"

			revision := func(answer []byte) string {
				ids, _ := listpages.Items(t, []byte(`{"all":[`+string(answer)+`]}`), "all", "revisionId", "")

				return ids[0]
			}
			ids := []string{
				revision(call(t, http.MethodPost, "/v1/"+project+"/schemas?schemaId=rev", avro)),
				revision(call(t, http.MethodPost, schema+":commit", schemaOf)),
				revision(call(t, http.MethodPost, schema+":commit", schemaOf)),
			}

			return listpages.List{
				Want:   reversed(ids),
				Page:   paged(t, schema+":listRevisions", "schemas", "revisionId"),
				Delete: func(id string) { call(t, http.MethodDelete, schema+":deleteRevision?revisionId="+id, "") },
			}
		}},
		{"secrets, newest first", func(t *testing.T) listpages.List {
			want := names("/secrets/")
			for _, n := range want {
				call(t, http.MethodPost, "/v1/"+project+"/secrets?secretId="+n[strings.LastIndex(n, "/")+1:], `{"replication":{"automatic":{}}}`)
			}

			return listpages.List{
				Want: reversed(want), Page: paged(t, "/v1/"+project+"/secrets", "secrets", "name"), Delete: deleter(t, "/v1/"),
			}
		}},
		{"repositories by createTime desc", func(t *testing.T) listpages.List {
			want := names("/locations/us-central1/repositories/")
			for _, n := range want {
				call(t, http.MethodPost, repos+"?repositoryId="+n[strings.LastIndex(n, "/")+1:], `{"format":"DOCKER"}`)
			}

			return listpages.List{
				Want: reversed(want), Page: paged(t, repos+"?orderBy=createTime%20desc", "repositories", "name"), Delete: deleter(t, "/v1/"),
			}
		}},
		{"firestore documents by a field desc", func(t *testing.T) listpages.List {
			var want []string

			// d and c tie, so the id orders them.
			for _, d := range []struct{ id, score string }{
				{"x", `{"integerValue":"20"}`}, {"c", `{"doubleValue":9.5}`}, {"d", `{"doubleValue":9.5}`}, {"a", `{"integerValue":"1"}`},
			} {
				call(t, http.MethodPost, docs+"?documentId="+d.id, `{"fields":{"score":`+d.score+`}}`)

				want = append(want, project+"/databases/(default)/documents/scores/"+d.id)
			}

			return listpages.List{Want: want, Page: paged(t, docs+"?orderBy=score%20desc", "documents", "name"), Delete: deleter(t, "/v1/")}
		}},
		{"firestore documents by a field of every type", func(t *testing.T) listpages.List {
			const mixed = "/v1/" + project + "/databases/(default)/documents/mixed"

			// In ascending order; the ids are the other way round.
			for i, v := range []string{
				`{"nullValue":null}`, `{"booleanValue":true}`,
				`{"doubleValue":"NaN"}`, `{"doubleValue":1}`, `{"integerValue":"3"}`,
				`{"timestampValue":"2026-01-01T12:00:00+05:30"}`, `{"timestampValue":"2026-01-01T07:00:00Z"}`,
				`{"stringValue":"a"}`, `{"bytesValue":"YQ=="}`, `{"geoPointValue":{"latitude":1,"longitude":2}}`,
				`{"arrayValue":{"values":[{"geoPointValue":{"latitude":1,"longitude":2}}]}}`,
				`{"mapValue":{"fields":{"at":{"geoPointValue":{"latitude":1,"longitude":2}}}}}`,
			} {
				call(t, http.MethodPost, fmt.Sprintf("%s?documentId=d%02d", mixed, 50-i), `{"fields":{"v":`+v+`}}`)
			}

			var want []string
			for i := range 12 {
				want = append(want, fmt.Sprintf("%s/databases/(default)/documents/mixed/d%02d", project, 50-i))
			}

			return listpages.List{Want: want, Page: paged(t, mixed+"?orderBy=v", "documents", "name"), Delete: deleter(t, "/v1/")}
		}},
		{"monitoring groups in the order of creation", func(t *testing.T) listpages.List {
			var want []string

			for i := range 5 {
				out := call(t, http.MethodPost, "/v3/"+project+"/groups",
					fmt.Sprintf(`{"displayName":"g%d","filter":"resource.type = \"gce_instance\""}`, i))
				ids, _ := listpages.Items(t, []byte(`{"all":[`+string(out)+`]}`), "all", "name", "")
				want = append(want, ids...)
			}

			return listpages.List{Want: want, Page: paged(t, "/v3/"+project+"/groups", "group", "name"), Delete: deleter(t, "/v3/")}
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { listpages.Check(t, tc.list(t)) })
	}
}
