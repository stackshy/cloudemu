package cosmosdb_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
)

func patchDoc(
	ctx context.Context, cc *azcosmos.ContainerClient, id string, ops azcosmos.PatchOperations, o *azcosmos.ItemOptions,
) (map[string]any, azcosmos.ItemResponse, error) {
	resp, err := cc.PatchItem(ctx, azcosmos.NewPartitionKeyString("p1"), id, ops, o)
	if err != nil {
		return nil, resp, err
	}

	var doc map[string]any
	if uerr := json.Unmarshal(resp.Value, &doc); uerr != nil {
		return nil, resp, uerr
	}

	return doc, resp, nil
}

func TestSDKPatchItemOperations(t *testing.T) {
	ctx := context.Background()
	env := newCosmosEnv(t)
	cc := env.container(ctx, t, "patchdb", "items")

	createDoc(ctx, t, cc, "p1", map[string]any{
		"id": "d1", "pk": "p1", "name": "a", "count": 1, "tags": []any{"x", "y"},
		"nested": map[string]any{"k": "v"}, "old": "o",
	})

	ops := azcosmos.PatchOperations{}
	ops.AppendSet("/name", "b")
	ops.AppendAdd("/tags/1", "inserted")
	ops.AppendReplace("/nested/k", "v2")
	ops.AppendRemove("/old")
	ops.AppendIncrement("/count", 5)
	ops.AppendAdd("/fresh", true)

	doc, resp, err := patchDoc(ctx, cc, "d1", ops, nil)
	if err != nil {
		t.Fatalf("PatchItem: %v", err)
	}

	if resp.ETag == "" {
		t.Error("PatchItem returned no ETag")
	}

	tags, _ := doc["tags"].([]any)
	nested, _ := doc["nested"].(map[string]any)

	switch {
	case doc["name"] != "b":
		t.Errorf("name=%v", doc["name"])
	case doc["count"] != float64(6):
		t.Errorf("count=%v", doc["count"])
	case len(tags) != 3 || tags[1] != "inserted" || tags[2] != "y":
		t.Errorf("tags=%v", tags)
	case nested["k"] != "v2":
		t.Errorf("nested=%v", nested)
	case doc["fresh"] != true:
		t.Errorf("fresh=%v", doc["fresh"])
	}

	if _, present := doc["old"]; present {
		t.Error("removed field still present")
	}

	if got := readDoc(ctx, t, cc, "p1", "d1"); got["count"] != float64(6) {
		t.Errorf("stored count=%v, want 6", got["count"])
	}

	// A condition that holds applies the patch; one that does not is a 412.
	cond := azcosmos.PatchOperations{}
	cond.SetCondition("from c where c.count = 6")
	cond.AppendSet("/name", "c")

	if _, _, err := patchDoc(ctx, cc, "d1", cond, nil); err != nil {
		t.Fatalf("conditional patch: %v", err)
	}

	stale := azcosmos.PatchOperations{}
	stale.SetCondition("from c where c.count = 100")
	stale.AppendSet("/name", "d")
	_, _, err = patchDoc(ctx, cc, "d1", stale, nil)
	wantRespErr(t, err, 412, "patch with a false condition")

	etag := azcore.ETag(`"stale"`)
	_, _, err = patchDoc(ctx, cc, "d1", cond, &azcosmos.ItemOptions{IfMatchEtag: &etag})
	wantRespErr(t, err, 412, "patch with a stale If-Match")

	if got := readDoc(ctx, t, cc, "p1", "d1"); got["name"] != "c" {
		t.Errorf("rejected patches changed the document: name=%v", got["name"])
	}
}

func TestSDKPatchItemErrors(t *testing.T) {
	ctx := context.Background()
	env := newCosmosEnv(t)
	cc := env.container(ctx, t, "patcherr", "items")

	createDoc(ctx, t, cc, "p1", map[string]any{"id": "d1", "pk": "p1", "s": "text"})

	cases := []struct {
		name  string
		build func(*azcosmos.PatchOperations)
		want  int
	}{
		{"replace missing path", func(p *azcosmos.PatchOperations) { p.AppendReplace("/nope", 1) }, 400},
		{"remove missing path", func(p *azcosmos.PatchOperations) { p.AppendRemove("/nope") }, 400},
		{"incr a string", func(p *azcosmos.PatchOperations) { p.AppendIncrement("/s", 1) }, 400},
		{"patch the partition key", func(p *azcosmos.PatchOperations) { p.AppendSet("/pk", "p2") }, 400},
		{"patch the id", func(p *azcosmos.PatchOperations) { p.AppendSet("/id", "d2") }, 400},
		{"missing parent", func(p *azcosmos.PatchOperations) { p.AppendSet("/a/b", 1) }, 400},
		{"too many operations", func(p *azcosmos.PatchOperations) {
			for range 11 {
				p.AppendSet("/s", "x")
			}
		}, 400},
	}

	for _, tc := range cases {
		ops := azcosmos.PatchOperations{}
		tc.build(&ops)

		_, _, err := patchDoc(ctx, cc, "d1", ops, nil)
		wantRespErr(t, err, tc.want, tc.name)
	}

	ok := azcosmos.PatchOperations{}
	ok.AppendSet("/s", "x")
	_, _, err := patchDoc(ctx, cc, "missing", ok, nil)
	wantRespErr(t, err, 404, "patch a missing document")

	if got := readDoc(ctx, t, cc, "p1", "d1"); got["s"] != "text" {
		t.Errorf("failed patches changed the document: %v", got)
	}
}

// TestSDKPatchAndReplaceHonorUniqueKeys checks that patch and replace run the
// container's unique key policy like create does: a write that would give two
// documents in one partition the same /email is a 409 and changes nothing.
func TestSDKPatchAndReplaceHonorUniqueKeys(t *testing.T) {
	ctx := context.Background()
	env := newCosmosEnv(t)
	cc := uniqueKeyContainer(ctx, t, env, "ukpatchdb", "users")

	createDoc(ctx, t, cc, "p1", map[string]any{"id": "d1", "pk": "p1", "email": "e1"})
	createDoc(ctx, t, cc, "p1", map[string]any{"id": "d2", "pk": "p1", "email": "e2"})

	dup := azcosmos.PatchOperations{}
	dup.AppendSet("/email", "e2")
	_, _, err := patchDoc(ctx, cc, "d1", dup, nil)
	wantRespErr(t, err, 409, "patch to a duplicate unique key")

	same := azcosmos.PatchOperations{}
	same.AppendSet("/email", "e1")

	if _, _, err := patchDoc(ctx, cc, "d1", same, nil); err != nil {
		t.Fatalf("patch keeping its own unique key: %v", err)
	}

	body, _ := json.Marshal(map[string]any{"id": "d1", "pk": "p1", "email": "e2"})
	_, err = cc.ReplaceItem(ctx, azcosmos.NewPartitionKeyString("p1"), "d1", body, nil)
	wantRespErr(t, err, 409, "replace to a duplicate unique key")

	if got := readDoc(ctx, t, cc, "p1", "d1"); got["email"] != "e1" {
		t.Errorf("rejected writes changed the document: %v", got)
	}
}

// TestSDKPatchPastSizeLimit checks a patch whose result exceeds 2 MB is a 413.
func TestSDKPatchPastSizeLimit(t *testing.T) {
	ctx := context.Background()
	env := newCosmosEnv(t)
	cc := env.container(ctx, t, "patchbig", "items")

	createDoc(ctx, t, cc, "p1", map[string]any{"id": "d1", "pk": "p1", "a": strings.Repeat("x", 1<<20)})

	ops := azcosmos.PatchOperations{}
	ops.AppendSet("/b", strings.Repeat("y", 1<<20+1024))
	_, _, err := patchDoc(ctx, cc, "d1", ops, nil)
	wantRespErr(t, err, 413, "patch past the item size limit")

	if got := readDoc(ctx, t, cc, "p1", "d1"); got["b"] != nil {
		t.Error("rejected patch was stored")
	}
}
