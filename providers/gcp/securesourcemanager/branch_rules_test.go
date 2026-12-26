package securesourcemanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

const (
	tp  = "p"
	tl  = "us-central1"
	tin = "projects/p/locations/us-central1/instances/inst"
)

func seedRepo(t *testing.T, m *Mock, id string) {
	t.Helper()

	ctx := context.Background()
	if _, err := m.GetInstance(ctx, tp, tl, "inst"); err != nil {
		if _, _, err := m.CreateInstance(ctx, &ssmdriver.Config{Project: tp, Location: tl, ID: "inst"}); err != nil {
			t.Fatalf("CreateInstance: %v", err)
		}
	}

	if _, _, err := m.CreateRepository(ctx, &ssmdriver.Config{
		Project: tp, Location: tl, ID: id, Fields: raw(map[string]string{"instance": tin}),
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
}

func ruleCfg(repo, id string, fields map[string]json.RawMessage) *ssmdriver.Config {
	return &ssmdriver.Config{Project: tp, Location: tl, Repository: repo, ID: id, Fields: fields}
}

func rawJSON(kv map[string]string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range kv {
		out[k] = json.RawMessage(v)
	}

	return out
}

func TestBranchRuleCreateErrors(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	seedRepo(t, m, "r1")

	tests := []struct {
		name   string
		cfg    *ssmdriver.Config
		isCode func(error) bool
	}{
		{"missing id", ruleCfg("r1", "", nil), cerrors.IsInvalidArgument},
		{"missing repo", ruleCfg("nope", "b", nil), cerrors.IsNotFound},
		{"negative reviews", ruleCfg("r1", "b", rawJSON(map[string]string{"minimumReviewsCount": "-1"})), cerrors.IsInvalidArgument},
		{"negative approvals", ruleCfg("r1", "b", rawJSON(map[string]string{"minimumApprovalsCount": `"-2"`})), cerrors.IsInvalidArgument},
		{"empty status check context", ruleCfg("r1", "b",
			rawJSON(map[string]string{"requiredStatusChecks": `[{"context":""}]`})), cerrors.IsInvalidArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := m.CreateBranchRule(ctx, tc.cfg); err == nil || !tc.isCode(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}

	if _, _, err := m.CreateBranchRule(ctx, ruleCfg("r1", "ok", rawJSON(map[string]string{"includePattern": `".*"`}))); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, _, err := m.CreateBranchRule(ctx, ruleCfg("r1", "ok", nil)); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate err = %v", err)
	}
}

func TestBranchRuleLifecycleEtagMaskValidateOnly(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	seedRepo(t, m, "r1")

	res, _, err := m.CreateBranchRule(ctx, ruleCfg("r1", "b", rawJSON(map[string]string{
		"includePattern": `".*"`, "disabled": "false",
	})))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if len(res.Fields["uid"]) == 0 || len(res.Fields["etag"]) == 0 {
		t.Fatalf("uid/etag not computed: %v", res.Fields)
	}

	etag1 := string(res.Fields["etag"])

	// validateOnly does not persist.
	if _, _, err := m.PatchBranchRule(ctx, ruleCfg("r1", "b", rawJSON(map[string]string{"disabled": "true"})),
		[]string{"disabled"}, true); err != nil {
		t.Fatalf("validateOnly patch: %v", err)
	}

	got, _ := m.GetBranchRule(ctx, tp, tl, "r1", "b")
	if string(got.Fields["disabled"]) != "false" {
		t.Fatalf("validateOnly persisted: %s", got.Fields["disabled"])
	}

	// Stale etag -> sentinel.
	_, _, err = m.PatchBranchRule(ctx, ruleCfg("r1", "b", rawJSON(map[string]string{"disabled": "true", "etag": `"stale"`})),
		[]string{"disabled"}, false)
	if !errors.Is(err, ssmdriver.ErrBranchRuleEtagMismatch) || cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("stale etag err = %v", err)
	}

	// Matching etag + mask: only masked field changes, etag recomputed.
	upd, _, err := m.PatchBranchRule(ctx, ruleCfg("r1", "b", rawJSON(map[string]string{
		"disabled": "true", "includePattern": `"main"`, "etag": etag1,
	})), []string{"disabled"}, false)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if string(upd.Fields["disabled"]) != "true" || string(upd.Fields["includePattern"]) != `".*"` {
		t.Fatalf("mask not honored: %v", upd.Fields)
	}

	if string(upd.Fields["etag"]) == etag1 {
		t.Fatalf("etag not recomputed")
	}

	if _, _, err := m.PatchBranchRule(ctx, ruleCfg("r1", "b", rawJSON(map[string]string{"minimumReviewsCount": "-1"})),
		[]string{"minimumReviewsCount"}, false); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("patch validation err = %v", err)
	}

	if _, _, err := m.PatchBranchRule(ctx, ruleCfg("r1", "zz", nil), nil, false); !cerrors.IsNotFound(err) {
		t.Fatalf("patch missing err = %v", err)
	}

	// Delete: missing -> NotFound, allowMissing -> ok.
	if _, err := m.DeleteBranchRule(ctx, tp, tl, "r1", "zz", false); !cerrors.IsNotFound(err) {
		t.Fatalf("delete missing err = %v", err)
	}

	if _, err := m.DeleteBranchRule(ctx, tp, tl, "r1", "zz", true); err != nil {
		t.Fatalf("allowMissing: %v", err)
	}

	if _, err := m.DeleteBranchRule(ctx, tp, tl, "r1", "b", false); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := m.GetBranchRule(ctx, tp, tl, "r1", "b"); !cerrors.IsNotFound(err) {
		t.Fatalf("get after delete err = %v", err)
	}
}

func TestBranchRuleListScopingAndCascade(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	seedRepo(t, m, "r1")
	seedRepo(t, m, "r2")

	for _, p := range [][2]string{{"r1", "a"}, {"r1", "b"}, {"r2", "c"}} {
		if _, _, err := m.CreateBranchRule(ctx, ruleCfg(p[0], p[1], nil)); err != nil {
			t.Fatal(err)
		}
	}

	l1, err := m.ListBranchRules(ctx, tp, tl, "r1")
	if err != nil || len(l1) != 2 {
		t.Fatalf("r1 list = %d, %v", len(l1), err)
	}

	if _, err := m.ListBranchRules(ctx, tp, tl, "nope"); !cerrors.IsNotFound(err) {
		t.Fatalf("list missing repo err = %v", err)
	}

	if _, err := m.DeleteRepository(ctx, tp, tl, "r1"); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetBranchRule(ctx, tp, tl, "r1", "a"); !cerrors.IsNotFound(err) {
		t.Fatalf("rule survived repo delete: %v", err)
	}

	if _, err := m.GetBranchRule(ctx, tp, tl, "r2", "c"); err != nil {
		t.Fatalf("other repo's rule lost: %v", err)
	}

	// Instance force delete cascades through repositories to rules.
	if _, err := m.DeleteInstance(ctx, tp, tl, "inst", true); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetBranchRule(ctx, tp, tl, "r2", "c"); !cerrors.IsNotFound(err) {
		t.Fatalf("rule survived instance force delete: %v", err)
	}
}

func TestBranchRuleSnapshotAndLegacyRestore(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	seedRepo(t, m, "r1")

	if _, _, err := m.CreateBranchRule(ctx, ruleCfg("r1", "a", rawJSON(map[string]string{"disabled": "true"}))); err != nil {
		t.Fatal(err)
	}

	blob, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newMock(t)
	if err := restored.Restore(ctx, blob); err != nil {
		t.Fatal(err)
	}

	got, err := restored.GetBranchRule(ctx, tp, tl, "r1", "a")
	if err != nil || string(got.Fields["disabled"]) != "true" {
		t.Fatalf("restored rule = %+v, %v", got, err)
	}

	// An old snapshot has no branchRules key.
	var snap map[string]json.RawMessage
	_ = json.Unmarshal(blob.State, &snap)
	delete(snap, "branchRules")
	old, _ := json.Marshal(snap)

	legacy := newMock(t)
	if err := legacy.Restore(ctx, snapshot.Segment{State: old}); err != nil {
		t.Fatalf("legacy restore: %v", err)
	}

	if l, err := legacy.ListBranchRules(ctx, tp, tl, "r1"); err != nil || len(l) != 0 {
		t.Fatalf("legacy list = %d, %v", len(l), err)
	}
}

func TestBranchRuleConcurrentCreateDeleteRepo(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	seedRepo(t, m, "r1")

	var wg sync.WaitGroup

	for i := range 20 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, _, _ = m.CreateBranchRule(ctx, ruleCfg("r1", fmt.Sprintf("b%d", i), nil))
		}()
	}

	wg.Add(1)

	go func() {
		defer wg.Done()

		_, _ = m.DeleteRepository(ctx, tp, tl, "r1")
	}()

	wg.Wait()

	// No orphan rules may outlive the repository.
	if _, err := m.GetRepository(ctx, tp, tl, "r1"); err == nil {
		t.Fatal("repo should be deleted")
	}

	if n := m.branchRules.Len(); n != 0 {
		t.Fatalf("%d orphan branch rules", n)
	}
}
