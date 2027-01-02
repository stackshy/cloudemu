package searchcluster

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

func source(t *testing.T, c *Cluster, id string) string {
	t.Helper()

	res, err := c.GetDocument("i", id, driver.SourceFilter{})
	if err != nil || !res.Found {
		t.Fatalf("GetDocument(%s) = %+v, %v", id, res, err)
	}

	return string(res.Source)
}

func TestSourceBytesSurvive(t *testing.T) {
	c, clock := newTestCluster(t)

	docs := map[string]string{
		"html":    `{"b":"<a&b>","n":1.50}`,
		"escaped": `{"a":"\u003ca\u0026b\u003e <"}`,
		"line":    "{\"a\":\"x\u2028y\"}",
		"plain":   `{"b":"x","n":[1.0,2.0]}`,
	}
	for id, doc := range docs {
		put(t, c, "i", id, doc)
	}

	put(t, c, "i", "updated", `{"a":"<a&b>"}`)

	if _, err := c.UpdateDocument("i", "updated", []byte(`{"doc":{"b":"<c>"}}`), WriteOptions{}); err != nil {
		t.Fatal(err)
	}

	docs["updated"] = `{"a":"<a&b>","b":"<c>"}`

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	// The snapshot file is written with another json.Marshal.
	if raw, err = json.MarshalIndent(raw, "", "  "); err != nil {
		t.Fatal(err)
	}

	restored := New(clock)
	if err := restored.Restore(raw); err != nil {
		t.Fatal(err)
	}

	for id, want := range docs {
		if got := source(t, c, id); got != want {
			t.Errorf("%s = %s, want %s", id, got, want)
		}

		if got := source(t, restored, id); got != want {
			t.Errorf("%s after a restore = %s, want %s", id, got, want)
		}
	}

	res, err := restored.Search("i", []byte(`{"_source":["b"],"query":{"ids":{"values":["html"]}}}`), ResolveOptions{})
	if err != nil || len(res.Hits.Hits) != 1 || string(res.Hits.Hits[0].Source) != `{"b":"<a&b>"}` {
		t.Fatalf("filtered source = %+v, %v", res, err)
	}
}

// A snapshot holds a source as raw JSON when that keeps its bytes.
func TestRestoreSnapshotWithRawSource(t *testing.T) {
	c, _ := newTestCluster(t)

	err := c.Restore(json.RawMessage(`{"uuid":"u","indexes":[{"name":"i","uuid":"x","created":"2026-01-01T00:00:00Z","createdBy":1,
		"nextSeq":1,"docs":[{"id":"1","version":1,"seq":0,"source":{"a":"\u003cb\u003e"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}

	if got := source(t, c, "1"); got != `{"a":"\u003cb\u003e"}` {
		t.Fatalf("source = %s", got)
	}
}
