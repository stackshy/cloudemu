package searchcluster

import (
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// twoTypes is a cluster whose indexes map n as a number and as a keyword.
func twoTypes(t *testing.T) *Cluster {
	t.Helper()

	c, _ := newTestCluster(t)
	mustIndex(t, c, "a", `{"settings":{"number_of_shards":2},"mappings":{"properties":{"n":{"type":"long"}}}}`)
	mustIndex(t, c, "b", `{"settings":{"number_of_shards":3},"mappings":{"properties":{"n":{"type":"keyword"}}}}`)
	put(t, c, "a", "1", `{"n":1}`)
	put(t, c, "b", "2", `{"n":"abc"}`)

	return c
}

func TestPartialResults(t *testing.T) {
	c := twoTypes(t)
	query := []byte(`{"query":{"term":{"n":"abc"}}}`)
	want := driver.SearchShards{Total: 5, Successful: 3, Failed: 2}

	check := func(what string, got driver.SearchShards, hits int) {
		t.Helper()

		failures := got.Failures
		got.Failures = nil

		if hits != 1 || !reflect.DeepEqual(got, want) || len(failures) != 1 || failures[0].Index != "a" ||
			failures[0].Reason["type"] != "query_shard_exception" || failures[0].Reason["index"] != "a" {
			t.Errorf("%s = %d hits of %+v with the failures %+v", what, hits, got, failures)
		}
	}

	res, err := c.Search("a,b", query, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	check("search", res.Shards, len(res.Hits.Hits))

	n, err := c.Count("a,b", query, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	check("count", n.Shards, n.Count)

	_, err = c.SearchAllShards("a,b", query, ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, "query_shard_exception")

	if f, _ := cerrors.DetailOf[driver.SearchFailure](err); !f.Partial || !f.Shard || f.ShardIndex != "a" {
		t.Errorf("failure = %+v", f)
	}

	// Every shard fails, or the query is wrong for all of them.
	_, err = c.Search("a", query, ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, "query_shard_exception")

	if f, _ := cerrors.DetailOf[driver.SearchFailure](err); f.Partial {
		t.Errorf("failure = %+v", f)
	}

	_, err = c.Search("a,b", []byte(`{"query":{"fuzzy":{"n":"abc"}}}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)

	_, err = c.DeleteByQuery("a,b", query, nil, ResolveOptions{})
	wantError(t, err, cerrors.InvalidArgument, "query_shard_exception")

	if n := c.Stats().Documents; n != 2 {
		t.Errorf("%d documents after a failed delete by query, want 2", n)
	}
}

func TestHealthOfMissingIndexes(t *testing.T) {
	c := twoTypes(t)

	for _, tt := range []struct {
		names         string
		skip, forbid  bool
		status        string
		primary       int
		timedOut, bad bool
	}{
		{names: "a", status: driver.HealthGreen, primary: 2},
		{names: "a,nope", skip: true, status: driver.HealthRed, primary: 2, timedOut: true},
		{names: "a,nope", status: driver.HealthRed, timedOut: true},
		{names: "zz*", status: driver.HealthGreen},
		{names: "zz*", forbid: true, status: driver.HealthRed},
		{names: "-a", bad: true},
	} {
		h, err := c.Health(driver.ClusterHealthInput{IndexSelector: driver.IndexSelector{
			Names: tt.names, IgnoreUnavailable: tt.skip, ForbidNoIndices: tt.forbid,
		}})

		switch {
		case tt.bad:
			wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
		case err != nil || h.Status != tt.status || h.ActivePrimaryShards != tt.primary || h.TimedOut != tt.timedOut:
			t.Errorf("health of %+v = %+v, %v", tt, h, err)
		}
	}
}

func TestCatOfMissingIndexes(t *testing.T) {
	c := twoTypes(t)

	if rows, err := c.CatIndices("a,nope", ResolveOptions{IgnoreUnavailable: true}); err != nil || len(rows) != 1 {
		t.Errorf("rows = %+v, %v", rows, err)
	}

	_, err := c.CatIndices("nope", ResolveOptions{})
	wantError(t, err, cerrors.NotFound, "index_not_found_exception")
	_, err = c.CatIndices("zz*", ResolveOptions{ForbidNoIndices: true})
	wantError(t, err, cerrors.NotFound, "index_not_found_exception")
}
