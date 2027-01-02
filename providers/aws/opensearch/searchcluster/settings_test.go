package searchcluster

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

func TestNullSettings(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"number_of_shards":null,"index":{"number_of_replicas":null,"refresh_interval":null,"sort.field":null}}}`)

	desc, err := c.GetIndex("i", IndexParts{Settings: true}, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(desc)
	got := string(raw)

	if !strings.Contains(got, `"number_of_shards":"5"`) || !strings.Contains(got, `"number_of_replicas":"1"`) || strings.Contains(got, "refresh") {
		t.Fatalf("settings = %s, want the defaults", got)
	}

	if err := c.PutSettings("i", []byte(`{"index.blocks.read_only_allow_delete":null}`), ResolveOptions{}); err != nil {
		t.Fatalf("resetting a setting that is never set: %v", err)
	}

	err = c.PutSettings("i", []byte(`{"index.blocks.read_only":true}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
	wantError(t, c.CreateIndex("j", []byte(`{"settings":{"index.uuid":null}}`)), cerrors.InvalidArgument, driver.TypeIllegalArgument)
}

func TestTermsCountLimit(t *testing.T) {
	c := seedBooks(t)

	if err := c.PutSettings("i", []byte(`{"index.max_terms_count":1}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	wantIDs(t, c, `{"terms":{"tag":["a"]}}`, "1")

	for _, field := range []string{"tag", "_id"} {
		_, err := c.Search("i", []byte(`{"query":{"terms":{"`+field+`":["a","b"]}}}`), ResolveOptions{})
		wantError(t, err, cerrors.InvalidArgument, "query_shard_exception")
	}

	if err := c.PutSettings("i", []byte(`{"index.max_terms_count":null}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	wantIDs(t, c, `{"terms":{"tag":["a","nosuch"]}}`, "1")
}

func TestMappingDepthLimit(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"index.mapping.depth.limit":2}}`)
	put(t, c, "i", "1", `{"a":{"b":1}}`)

	_, err := c.IndexDocument("i", "2", []byte(`{"a":{"b2":{"c":1}}}`), WriteOptions{})
	wantError(t, err, cerrors.InvalidArgument, driver.TypeIllegalArgument)

	deep := []byte(`{"properties":{"x":{"properties":{"y":{"properties":{"z":{"type":"long"}}}}}}}`)
	wantError(t, c.PutMapping("i", deep, ResolveOptions{}), cerrors.InvalidArgument, driver.TypeIllegalArgument)

	if err := c.PutSettings("i", []byte(`{"index.mapping.depth.limit":null}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	if err := c.PutMapping("i", deep, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	put(t, c, "i", "2", `{"x":{"y":{"z":5}}}`)

	// A lower limit is for new fields: what is stored is restored.
	if err := c.PutSettings("i", []byte(`{"index.mapping.depth.limit":1}`), ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	raw, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	dst, _ := newTestCluster(t)
	if err := dst.Restore(raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	wantIDs(t, dst, `{"term":{"x.y.z":5}}`, "2")
}

func TestGCDeletes(t *testing.T) {
	for _, tt := range []struct {
		keep string
		wait time.Duration
		want int64
	}{
		{"5m", 61 * time.Second, 3}, {"5m", 5*time.Minute + time.Millisecond, 1}, {"60s", 61 * time.Second, 1},
		{"60s", time.Minute, 3}, {"0", 0, 3}, {"-1", 0, 1}, {"9223372036854775807d", 24 * time.Hour, 3},
	} {
		c, clock := newTestCluster(t)
		mustIndex(t, c, "i", `{"settings":{"index.gc_deletes":"`+tt.keep+`"}}`)
		put(t, c, "i", "1", `{}`)

		if _, err := c.DeleteDocument("i", "1", WriteOptions{}); err != nil {
			t.Fatal(err)
		}

		clock.Advance(tt.wait)

		if got := put(t, c, "i", "1", `{}`).Version; got != tt.want {
			t.Errorf("gc_deletes %s after %s: version %d, want %d", tt.keep, tt.wait, got, tt.want)
		}
	}

	// A sweep keeps what the setting keeps.
	c, clock := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"gc_deletes":"5m"}}`)

	x := c.indexes["i"]
	x.remove("first", clock.Now())
	clock.Advance(2 * time.Minute)

	for i := range minSweep + 1 {
		x.remove(strconv.Itoa(i), clock.Now())
	}

	if _, ok := x.deleted["first"]; !ok || x.sweepAt == 0 {
		t.Errorf("after a sweep at %d the first tombstone is kept: %v", x.sweepAt, ok)
	}
}

func TestSettingsOutOfRange(t *testing.T) {
	c, _ := newTestCluster(t)

	for _, s := range []string{
		`"index.max_terms_count":0`, `"index.mapping.depth.limit":0`, `"index.mapping.depth.limit":"deep"`, `"index.gc_deletes":"5"`,
		`"index.gc_deletes":"-2s"`, `"index.gc_deletes":"-1d"`, `"index.gc_deletes":"1.5s"`,
	} {
		wantError(t, c.CreateIndex("i", []byte(`{"settings":{`+s+`}}`)), cerrors.InvalidArgument, driver.TypeIllegalArgument)
	}
}
