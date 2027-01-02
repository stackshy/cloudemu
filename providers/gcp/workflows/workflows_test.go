package workflows

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

func newMock(t *testing.T) *Mock {
	t.Helper()

	return New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))
}

func fields(kv map[string]string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range kv {
		out[k] = json.RawMessage(`"` + v + `"`)
	}

	return out
}

// fieldString decodes a stored string field from a resource's verbatim body.
func fieldString(t *testing.T, r *wdriver.Resource, key string) string {
	t.Helper()

	var out string
	if err := json.Unmarshal(r.Fields[key], &out); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}

	return out
}

// mustListRevisions lists a workflow's revisions, failing the test on error.
func mustListRevisions(t *testing.T, m *Mock, project, location, id string) []wdriver.Resource {
	t.Helper()

	revs, err := m.ListWorkflowRevisions(context.Background(), project, location, id)
	if err != nil {
		t.Fatalf("ListWorkflowRevisions: %v", err)
	}

	return revs
}

func TestWorkflowCRUD(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	cfg := &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{
			"description":    "hello",
			"sourceContents": `main:\n  steps: []`,
			"serviceAccount": "sa@p.iam.gserviceaccount.com",
		}),
	}

	res, op, err := m.CreateWorkflow(ctx, cfg)
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	if !op.Done || op.Type != "create" {
		t.Fatalf("op = %+v", op)
	}

	if res.State != "ACTIVE" || res.RevisionID == "" || res.CreateTime.IsZero() {
		t.Fatalf("computed fields missing: %+v", res)
	}

	if res.Revision != 1 {
		t.Fatalf("initial revision = %d, want 1", res.Revision)
	}

	got, err := m.GetWorkflow(ctx, "p", "us-central1", "wf")
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}

	if got.RevisionID != res.RevisionID || !got.CreateTime.Equal(res.CreateTime) {
		t.Fatalf("computed unstable across reads: got %+v want %+v", got, res)
	}

	// Duplicate -> AlreadyExists.
	if _, _, err := m.CreateWorkflow(ctx, cfg); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate create err = %v, want AlreadyExists", err)
	}

	// List scoping.
	all, err := m.ListWorkflows(ctx, "p", "us-central1")
	if err != nil || len(all) != 1 {
		t.Fatalf("ListWorkflows = %d,%v, want 1", len(all), err)
	}

	if _, err := m.DeleteWorkflow(ctx, "p", "us-central1", "wf"); err != nil {
		t.Fatalf("DeleteWorkflow: %v", err)
	}

	if _, err := m.GetWorkflow(ctx, "p", "us-central1", "wf"); !cerrors.IsNotFound(err) {
		t.Fatalf("get after delete err = %v, want NotFound", err)
	}
}

func TestMissingIDAndLocation(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateWorkflow(ctx, &wdriver.Config{Project: "p", Location: "us-central1"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("missing id err = %v, want InvalidArgument", err)
	}

	if _, _, err := m.CreateWorkflow(ctx, &wdriver.Config{Project: "p", ID: "wf"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("missing location err = %v, want InvalidArgument", err)
	}
}

// TestRevisionBumpOnSourceChange is the drift-critical behavior: a Patch that
// changes sourceContents (or serviceAccount) mints a new revisionId and
// revisionCreateTime, while a Patch that touches only labels/description leaves
// them stable, matching real GCP and keeping a Terraform plan clean.
func TestRevisionBumpOnSourceChange(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	create := &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{
			"description":    "v1",
			"sourceContents": "SOURCE-A",
			"serviceAccount": "sa-a@p.iam.gserviceaccount.com",
		}),
	}

	res, _, err := m.CreateWorkflow(ctx, create)
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	rev1 := res.RevisionID
	createTime := res.CreateTime
	revCreate1 := res.RevisionCreateTime

	// Patch only description -> revision UNCHANGED.
	patchDesc := &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"description": "v2"}),
	}

	res2, _, err := m.PatchWorkflow(ctx, patchDesc, []string{"description"})
	if err != nil {
		t.Fatalf("PatchWorkflow(description): %v", err)
	}

	if res2.RevisionID != rev1 {
		t.Fatalf("description-only patch bumped revision: %q -> %q", rev1, res2.RevisionID)
	}

	if !res2.RevisionCreateTime.Equal(revCreate1) {
		t.Fatalf("description-only patch changed revisionCreateTime")
	}

	if res2.Revision != 1 {
		t.Fatalf("description-only patch bumped revision counter to %d", res2.Revision)
	}

	// Patch sourceContents -> revision CHANGES, createTime stable.
	patchSrc := &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"sourceContents": "SOURCE-B"}),
	}

	res3, _, err := m.PatchWorkflow(ctx, patchSrc, []string{"sourceContents"})
	if err != nil {
		t.Fatalf("PatchWorkflow(sourceContents): %v", err)
	}

	if res3.RevisionID == rev1 {
		t.Fatalf("sourceContents patch did not bump revision (still %q)", rev1)
	}

	if res3.Revision != 2 {
		t.Fatalf("revision counter = %d, want 2", res3.Revision)
	}

	if !res3.CreateTime.Equal(createTime) {
		t.Fatalf("createTime changed on source patch: %v -> %v", createTime, res3.CreateTime)
	}

	// Re-patch with the SAME source -> no further bump (idempotent revision).
	res4, _, err := m.PatchWorkflow(ctx, patchSrc, []string{"sourceContents"})
	if err != nil {
		t.Fatalf("PatchWorkflow(same source): %v", err)
	}

	if res4.RevisionID != res3.RevisionID {
		t.Fatalf("same-source patch bumped revision: %q -> %q", res3.RevisionID, res4.RevisionID)
	}

	// Patch serviceAccount -> revision CHANGES.
	patchSA := &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"serviceAccount": "sa-b@p.iam.gserviceaccount.com"}),
	}

	res5, _, err := m.PatchWorkflow(ctx, patchSA, []string{"serviceAccount"})
	if err != nil {
		t.Fatalf("PatchWorkflow(serviceAccount): %v", err)
	}

	if res5.Revision != 3 {
		t.Fatalf("serviceAccount patch revision = %d, want 3", res5.Revision)
	}
}

func TestPatchNotFound(t *testing.T) {
	m := newMock(t)

	_, _, err := m.PatchWorkflow(context.Background(),
		&wdriver.Config{Project: "p", Location: "us-central1", ID: "nope", Fields: fields(map[string]string{"description": "x"})},
		[]string{"description"})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("patch missing err = %v, want NotFound", err)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"sourceContents": "SRC", "description": "d"}),
	}); err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	orig, err := m.GetWorkflow(ctx, "p", "us-central1", "wf")
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}

	blob, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock(t)
	if err := restored.Restore(ctx, blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := restored.GetWorkflow(ctx, "p", "us-central1", "wf")
	if err != nil {
		t.Fatalf("GetWorkflow after restore: %v", err)
	}

	if got.RevisionID != orig.RevisionID || got.Revision != orig.Revision || !got.CreateTime.Equal(orig.CreateTime) {
		t.Fatalf("restored resource differs: %+v vs %+v", got, orig)
	}
}

// TestListWorkflowRevisions covers the retained-revision history :listRevisions
// returns: the current revision first, then superseded revisions newest-first,
// with a new entry only when a revision-defining field changes.
func TestListWorkflowRevisions(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	res, _, err := m.CreateWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{
			"description":    "v1",
			"sourceContents": "SOURCE-A",
			"serviceAccount": "sa-a@p.iam.gserviceaccount.com",
		}),
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	rev1 := res.RevisionID

	revs := mustListRevisions(t, m, "p", "us-central1", "wf")
	if len(revs) != 1 {
		t.Fatalf("revisions after create = %d, want 1", len(revs))
	}

	if revs[0].RevisionID != rev1 || revs[0].Revision != 1 {
		t.Fatalf("current revision = %+v, want revision 1 / %q", revs[0], rev1)
	}

	if got := fieldString(t, &revs[0], "sourceContents"); got != "SOURCE-A" {
		t.Fatalf("current sourceContents = %q, want SOURCE-A", got)
	}

	// A description-only patch is not a revision-defining change.
	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"description": "v2"}),
	}, []string{"description"}); err != nil {
		t.Fatalf("PatchWorkflow(description): %v", err)
	}

	revs = mustListRevisions(t, m, "p", "us-central1", "wf")
	if len(revs) != 1 {
		t.Fatalf("revisions after description patch = %d, want 1", len(revs))
	}

	// Changing sourceContents supersedes revision 1 and adds revision 2.
	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"sourceContents": "SOURCE-B"}),
	}, []string{"sourceContents"}); err != nil {
		t.Fatalf("PatchWorkflow(sourceContents): %v", err)
	}

	revs = mustListRevisions(t, m, "p", "us-central1", "wf")
	if len(revs) != 2 {
		t.Fatalf("revisions after source patch = %d, want 2", len(revs))
	}

	newest, oldest := revs[0], revs[1]

	if newest.Revision != 2 || oldest.Revision != 1 {
		t.Fatalf("revision order = [%d %d], want [2 1]", newest.Revision, oldest.Revision)
	}

	if newest.RevisionID == rev1 || oldest.RevisionID != rev1 {
		t.Fatalf("revision ids = [%q %q], want new then %q", newest.RevisionID, oldest.RevisionID, rev1)
	}

	if got := fieldString(t, &newest, "sourceContents"); got != "SOURCE-B" {
		t.Fatalf("newest sourceContents = %q, want SOURCE-B", got)
	}

	if got := fieldString(t, &oldest, "sourceContents"); got != "SOURCE-A" {
		t.Fatalf("oldest sourceContents = %q, want SOURCE-A", got)
	}

	if !newest.CreateTime.Equal(oldest.CreateTime) {
		t.Fatalf("createTime differs across revisions: %v vs %v", newest.CreateTime, oldest.CreateTime)
	}

	// Changing serviceAccount adds a third revision and preserves history.
	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"serviceAccount": "sa-b@p.iam.gserviceaccount.com"}),
	}, []string{"serviceAccount"}); err != nil {
		t.Fatalf("PatchWorkflow(serviceAccount): %v", err)
	}

	revs = mustListRevisions(t, m, "p", "us-central1", "wf")
	if len(revs) != 3 {
		t.Fatalf("revisions after serviceAccount patch = %d, want 3", len(revs))
	}

	if revs[0].Revision != 3 || revs[1].Revision != 2 || revs[2].Revision != 1 {
		t.Fatalf("revision order = [%d %d %d], want [3 2 1]",
			revs[0].Revision, revs[1].Revision, revs[2].Revision)
	}

	if got := fieldString(t, &revs[0], "serviceAccount"); got != "sa-b@p.iam.gserviceaccount.com" {
		t.Fatalf("newest serviceAccount = %q", got)
	}

	if got := fieldString(t, &revs[2], "serviceAccount"); got != "sa-a@p.iam.gserviceaccount.com" {
		t.Fatalf("oldest serviceAccount = %q", got)
	}

	if got := fieldString(t, &revs[2], "sourceContents"); got != "SOURCE-A" {
		t.Fatalf("oldest sourceContents = %q, want SOURCE-A", got)
	}

	// Re-patching the same revision-defining value is idempotent.
	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"sourceContents": "SOURCE-B"}),
	}, []string{"sourceContents"}); err != nil {
		t.Fatalf("PatchWorkflow(same source): %v", err)
	}

	if revs = mustListRevisions(t, m, "p", "us-central1", "wf"); len(revs) != 3 {
		t.Fatalf("revisions after idempotent patch = %d, want 3", len(revs))
	}

	// The list returns copies: mutating one must not change stored state.
	revs[0].Fields["sourceContents"] = json.RawMessage(`"MUTATED"`)

	fresh, err := m.GetWorkflow(ctx, "p", "us-central1", "wf")
	if err != nil {
		t.Fatalf("GetWorkflow after mutation: %v", err)
	}

	if got := fieldString(t, fresh, "sourceContents"); got != "SOURCE-B" {
		t.Fatalf("stored sourceContents changed through a returned revision: %q", got)
	}
}

// TestListWorkflowRevisionsUsesCurrentWorkflowWideFields proves old revisions
// carry current workflow-wide fields (description, updateTime, ...) while
// keeping their own revision-scoped sourceContents, serviceAccount and
// userEnvVars.
func TestListWorkflowRevisionsUsesCurrentWorkflowWideFields(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithProjectID("p"), config.WithClock(clock)),
		operations.New(config.RealClock{}, operations.Limits{}))
	ctx := context.Background()

	createFields := fields(map[string]string{
		"description":    "v1",
		"sourceContents": "SOURCE-A",
		"serviceAccount": "sa-a@p.iam.gserviceaccount.com",
	})
	createFields["userEnvVars"] = json.RawMessage(`{"MODE":"old"}`)

	if _, _, err := m.CreateWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf", Fields: createFields,
	}); err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	clock.Advance(time.Hour)

	patchFields := fields(map[string]string{"sourceContents": "SOURCE-B"})
	patchFields["userEnvVars"] = json.RawMessage(`{"MODE":"new"}`)

	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf", Fields: patchFields,
	}, []string{"sourceContents", "userEnvVars"}); err != nil {
		t.Fatalf("PatchWorkflow(sourceContents,userEnvVars): %v", err)
	}

	clock.Advance(time.Hour)

	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"description": "v2"}),
	}, []string{"description"}); err != nil {
		t.Fatalf("PatchWorkflow(description): %v", err)
	}

	current, err := m.GetWorkflow(ctx, "p", "us-central1", "wf")
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}

	revs := mustListRevisions(t, m, "p", "us-central1", "wf")
	if len(revs) != 2 {
		t.Fatalf("revisions = %d, want 2", len(revs))
	}

	oldest := revs[1]
	if got := fieldString(t, &oldest, "description"); got != "v2" {
		t.Fatalf("old revision description = %q, want current v2", got)
	}

	if !oldest.UpdateTime.Equal(current.UpdateTime) {
		t.Fatalf("old revision updateTime = %v, want current %v", oldest.UpdateTime, current.UpdateTime)
	}

	if got := fieldString(t, &oldest, "sourceContents"); got != "SOURCE-A" {
		t.Fatalf("old revision sourceContents = %q, want SOURCE-A", got)
	}

	if got := fieldString(t, &oldest, "serviceAccount"); got != "sa-a@p.iam.gserviceaccount.com" {
		t.Fatalf("old revision serviceAccount = %q", got)
	}

	var oldEnv map[string]string
	if err := json.Unmarshal(oldest.Fields["userEnvVars"], &oldEnv); err != nil {
		t.Fatalf("decode old userEnvVars: %v", err)
	}

	if oldEnv["MODE"] != "old" {
		t.Fatalf("old revision userEnvVars = %v, want MODE=old", oldEnv)
	}

	fetched, err := m.GetWorkflowRevision(ctx, "p", "us-central1", "wf", oldest.RevisionID)
	if err != nil {
		t.Fatalf("GetWorkflowRevision: %v", err)
	}

	if !fetched.UpdateTime.Equal(current.UpdateTime) ||
		string(fetched.Fields["userEnvVars"]) != `{"MODE":"old"}` {
		t.Fatalf("historical GET = %+v, want current updateTime and old userEnvVars", fetched)
	}
}

// TestListWorkflowRevisionsNotFound proves a missing workflow reports NOT_FOUND
// rather than an empty revision list.
func TestListWorkflowRevisionsNotFound(t *testing.T) {
	m := newMock(t)

	_, err := m.ListWorkflowRevisions(context.Background(), "p", "us-central1", "nope")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("ListWorkflowRevisions(missing) err = %v, want NotFound", err)
	}
}

// TestSnapshotRoundTripPreservesRevisions proves superseded revisions survive
// the generic store snapshot, so `cloudemu serve --persist` does not lose
// :listRevisions history.
func TestSnapshotRoundTripPreservesRevisions(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"sourceContents": "SOURCE-A"}),
	}); err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	if _, _, err := m.PatchWorkflow(ctx, &wdriver.Config{
		Project: "p", Location: "us-central1", ID: "wf",
		Fields: fields(map[string]string{"sourceContents": "SOURCE-B"}),
	}, []string{"sourceContents"}); err != nil {
		t.Fatalf("PatchWorkflow: %v", err)
	}

	before := mustListRevisions(t, m, "p", "us-central1", "wf")
	if len(before) != 2 {
		t.Fatalf("pre-snapshot revisions = %d, want 2", len(before))
	}

	blob, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock(t)
	if err := restored.Restore(ctx, blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	after := mustListRevisions(t, restored, "p", "us-central1", "wf")
	if len(after) != len(before) {
		t.Fatalf("restored revisions = %d, want %d", len(after), len(before))
	}

	for i := range before {
		if after[i].RevisionID != before[i].RevisionID || after[i].Revision != before[i].Revision {
			t.Fatalf("revision %d differs after restore: %+v vs %+v", i, after[i], before[i])
		}

		if !after[i].RevisionCreateTime.Equal(before[i].RevisionCreateTime) {
			t.Fatalf("revision %d revisionCreateTime differs after restore", i)
		}

		if got, want := fieldString(t, &after[i], "sourceContents"), fieldString(t, &before[i], "sourceContents"); got != want {
			t.Fatalf("revision %d sourceContents = %q, want %q", i, got, want)
		}
	}
}
