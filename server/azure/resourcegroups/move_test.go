package resourcegroups_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// waitForBlocked is how long a test gives a request that should be blocked to
// (wrongly) finish.
const waitForBlocked = 200 * time.Millisecond

const (
	mvSub    = "sub-mv"
	mvAPI    = "?api-version=2021-04-01"
	mvPrefix = "/providers/Microsoft.Fake/things/"
)

// fakeMover owns ids it was seeded with. It records moves and fails the move
// of failOn.
type fakeMover struct {
	mu     sync.RWMutex
	owned  map[string]bool
	moved  []string
	failOn string
	reject string
}

func newFakeMover(ids ...string) *fakeMover {
	f := &fakeMover{owned: map[string]bool{}}
	for _, id := range ids {
		f.owned[strings.ToLower(id)] = true
	}

	return f
}

func (f *fakeMover) CheckMove(_ context.Context, id string, _ resourcegroups.MoveTarget) (bool, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	if !f.owned[strings.ToLower(id)] {
		return false, nil
	}

	if strings.EqualFold(id, f.reject) {
		return true, cerrors.Newf(cerrors.AlreadyExists, "a thing named %q already exists", id)
	}

	return true, nil
}

func (f *fakeMover) MoveResource(_ context.Context, id string, _ resourcegroups.MoveTarget) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if strings.EqualFold(id, f.failOn) {
		return cerrors.Newf(cerrors.Internal, "move of %q failed", id)
	}

	f.moved = append(f.moved, id)

	return nil
}

func (f *fakeMover) movedIDs() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()

	return append([]string(nil), f.moved...)
}

func groupPath(rg string) string { return "/subscriptions/" + mvSub + "/resourceGroups/" + rg }

func thing(rg, name string) string { return groupPath(rg) + mvPrefix + name }

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any, http.Header) {
	t.Helper()

	req := httptest.NewRequestWithContext(context.Background(), method, path+mvAPI, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	data, _ := io.ReadAll(rec.Body)

	var out map[string]any
	_ = json.Unmarshal(data, &out)

	return rec.Code, out, rec.Header()
}

func codeOf(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	c, _ := e["code"].(string)

	return c
}

func newMoveHandler(t *testing.T, groups ...string) *resourcegroups.Handler {
	t.Helper()

	h := resourcegroups.New(nil)
	for _, g := range groups {
		if code, out, _ := call(t, h, http.MethodPut, groupPath(g), `{"location":"eastus"}`); code != http.StatusCreated {
			t.Fatalf("create %s: %d %v", g, code, out)
		}
	}

	return h
}

func moveReq(target string, ids ...string) string {
	b, _ := json.Marshal(map[string]any{"targetResourceGroup": target, "resources": ids})
	return string(b)
}

// TestMoveDispatchesToOwningMovers: each id goes to the mover that owns it, an
// accepted move answers 202 with a Location, and validate moves nothing.
func TestMoveDispatchesToOwningMovers(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	a := newFakeMover(thing("src", "a"))
	b := newFakeMover(thing("src", "b"))
	h.SetMovers([]resourcegroups.ResourceMover{a, b})

	body := moveReq(groupPath("dst"), thing("src", "a"), thing("src", "b"))

	code, out, hdr := call(t, h, http.MethodPost, groupPath("src")+"/validateMoveResources", body)
	if code != http.StatusAccepted || hdr.Get("Location") == "" {
		t.Fatalf("validate: %d %v location=%q", code, out, hdr.Get("Location"))
	}

	if len(a.movedIDs())+len(b.movedIDs()) != 0 {
		t.Fatalf("validate moved resources: %v %v", a.movedIDs(), b.movedIDs())
	}

	code, out, hdr = call(t, h, http.MethodPost, groupPath("src")+"/moveResources", body)
	if code != http.StatusAccepted || hdr.Get("Location") == "" {
		t.Fatalf("move: %d %v", code, out)
	}

	if got := a.movedIDs(); len(got) != 1 || got[0] != thing("src", "a") {
		t.Errorf("mover a moved %v", got)
	}

	if got := b.movedIDs(); len(got) != 1 || got[0] != thing("src", "b") {
		t.Errorf("mover b moved %v", got)
	}

	// The Location the SDK polls reports a terminal success.
	loc := hdr.Get("Location")
	if code, _, _ := call(t, h, http.MethodGet, loc[strings.Index(loc, "/subscriptions/"):], ""); code != http.StatusNoContent {
		t.Errorf("poll %s: status %d, want 204", loc, code)
	}
}

// TestMoveStopsAtFirstFailure: like real ARM, resources moved before a failure
// stay moved and the rest are not attempted.
func TestMoveStopsAtFirstFailure(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	m := newFakeMover(thing("src", "a"), thing("src", "b"), thing("src", "c"))
	m.failOn = thing("src", "b")
	h.SetMovers([]resourcegroups.ResourceMover{m})

	code, out, _ := call(t, h, http.MethodPost, groupPath("src")+"/moveResources",
		moveReq(groupPath("dst"), thing("src", "a"), thing("src", "b"), thing("src", "c")))
	if code != http.StatusInternalServerError {
		t.Fatalf("move with a failing resource: %d %v, want 500", code, out)
	}

	if got := m.movedIDs(); len(got) != 1 || got[0] != thing("src", "a") {
		t.Errorf("moved %v, want only the resource before the failure", got)
	}
}

// TestMoveRejectionsMoveNothing covers every request check, on both actions.
func TestMoveRejectionsMoveNothing(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	m := newFakeMover(thing("src", "a"), thing("src", "taken"))
	m.reject = thing("src", "taken")
	h.SetMovers([]resourcegroups.ResourceMover{m})

	tooMany := make([]string, 801)
	for i := range tooMany {
		tooMany[i] = thing("src", fmt.Sprintf("n%d", i))
	}

	cases := []struct {
		name, group, body, code string
		status                  int
	}{
		{"unknown source group", "nope", moveReq(groupPath("dst"), thing("nope", "a")), "ResourceGroupNotFound", 404},
		{"unknown target group", "src", moveReq(groupPath("nope"), thing("src", "a")), "ResourceGroupNotFound", 404},
		{"target in another subscription missing", "src",
			moveReq("/subscriptions/other/resourceGroups/dst", thing("src", "a")), "ResourceGroupNotFound", 404},
		{"same group", "src", moveReq(groupPath("src"), thing("src", "a")), "InvalidResourceMoveRequest", 400},
		{"same group other casing", "src", moveReq(strings.ToUpper(groupPath("src")), thing("src", "a")),
			"InvalidResourceMoveRequest", 400},
		{"empty list", "src", moveReq(groupPath("dst")), "InvalidResourceMoveRequest", 400},
		{"no list", "src", `{"targetResourceGroup":"` + groupPath("dst") + `"}`, "InvalidResourceMoveRequest", 400},
		{"over 800", "src", moveReq(groupPath("dst"), tooMany...), "InvalidResourceMoveRequest", 400},
		{"no target", "src", `{"resources":["` + thing("src", "a") + `"]}`, "InvalidResourceMoveRequest", 400},
		{"target is a resource", "src", moveReq(thing("dst", "x"), thing("src", "a")), "InvalidResourceMoveRequest", 400},
		{"target missing group", "src", moveReq("/subscriptions/"+mvSub, thing("src", "a")), "InvalidResourceMoveRequest", 400},
		{"target with empty segment", "src", moveReq("/subscriptions//resourceGroups/dst", thing("src", "a")),
			"InvalidResourceMoveRequest", 400},
		{"not a resource id", "src", moveReq(groupPath("dst"), "not-an-id"), "InvalidResourceMoveRequest", 400},
		{"group id instead of resource", "src", moveReq(groupPath("dst"), groupPath("src")), "InvalidResourceMoveRequest", 400},
		{"provider without name", "src", moveReq(groupPath("dst"), groupPath("src")+"/providers/Microsoft.Fake/things"),
			"InvalidResourceMoveRequest", 400},
		{"resource in other group", "src", moveReq(groupPath("dst"), thing("dst", "a")), "InvalidResourceMoveRequest", 400},
		{"resource in other subscription", "src",
			moveReq(groupPath("dst"), "/subscriptions/other/resourceGroups/src"+mvPrefix+"a"), "InvalidResourceMoveRequest", 400},
		{"child resource", "src", moveReq(groupPath("dst"), thing("src", "a")+"/children/c1"), "InvalidResourceMoveRequest", 400},
		{"duplicate", "src", moveReq(groupPath("dst"), thing("src", "a"), strings.ToUpper(thing("src", "a"))),
			"InvalidResourceMoveRequest", 400},
		{"duplicate with a trailing slash", "src", moveReq(groupPath("dst"), thing("src", "a"), thing("src", "a")+"/"),
			"InvalidResourceMoveRequest", 400},
		{"unowned and not in inventory", "src", moveReq(groupPath("dst"), thing("src", "ghost")), "ResourceNotFound", 404},
		{"mover rejects", "src", moveReq(groupPath("dst"), thing("src", "a"), thing("src", "taken")),
			"ResourceMoveProviderValidationFailed", 409},
		{"bad json", "src", `{"resources":`, "InvalidRequestContent", 400},
	}

	for _, tc := range cases {
		for _, action := range []string{"/validateMoveResources", "/moveResources"} {
			code, out, _ := call(t, h, http.MethodPost, groupPath(tc.group)+action, tc.body)
			if code != tc.status || codeOf(out) != tc.code {
				t.Errorf("%s %s: %d %q, want %d %q (%v)", tc.name, action, code, codeOf(out), tc.status, tc.code, out)
			}
		}
	}

	if got := m.movedIDs(); len(got) != 0 {
		t.Errorf("rejected requests moved %v", got)
	}
}

// TestMoveRoutes: the action segment and target group match
// case-insensitively, and only POST is allowed.
func TestMoveRoutes(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	m := newFakeMover(thing("src", "a"))
	h.SetMovers([]resourcegroups.ResourceMover{m})

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if code, _, _ := call(t, h, method, groupPath("src")+"/moveResources", ""); code != http.StatusMethodNotAllowed {
			t.Errorf("%s moveResources: status %d, want 405", method, code)
		}
	}

	target := "/SUBSCRIPTIONS/" + mvSub + "/RESOURCEGROUPS/DST"

	code, out, _ := call(t, h, http.MethodPost, groupPath("src")+"/MOVERESOURCES", moveReq(target, thing("src", "a")))
	if code != http.StatusAccepted {
		t.Fatalf("upper-case route and target: %d %v", code, out)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		groupPath("src")+"/validatemoveresources"+mvAPI, nil)
	if !h.Matches(req) {
		t.Error("handler does not claim a lower-case validatemoveresources path")
	}

	other := httptest.NewRequestWithContext(context.Background(), http.MethodPost, groupPath("src")+"/moveSomething"+mvAPI, nil)
	if h.Matches(other) {
		t.Error("handler claims an unknown resource-group action")
	}
}

// TestCollectMovers keeps only handlers that implement ResourceMover, in order.
func TestCollectMovers(t *testing.T) {
	a, b := newFakeMover(), newFakeMover()
	got := resourcegroups.CollectMovers([]any{a, "not a mover", b})

	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("CollectMovers = %v", got)
	}
}

// TestConcurrentMovesAreSerialized runs moves of distinct resources at once;
// under -race this proves the move path is free of data races.
func TestConcurrentMovesAreSerialized(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")

	const n = 20

	ids := make([]string, n)
	for i := range ids {
		ids[i] = thing("src", fmt.Sprintf("c%d", i))
	}

	m := newFakeMover(ids...)
	h.SetMovers([]resourcegroups.ResourceMover{m})

	var wg sync.WaitGroup

	for _, id := range ids {
		wg.Add(1)

		go func(id string) {
			defer wg.Done()

			if code, out, _ := call(t, h, http.MethodPost, groupPath("src")+"/moveResources",
				moveReq(groupPath("dst"), id)); code != http.StatusAccepted {
				t.Errorf("move %s: %d %v", id, code, out)
			}
		}(id)
	}

	wg.Wait()

	if got := m.movedIDs(); len(got) != n {
		t.Errorf("moved %d resources, want %d", len(got), n)
	}
}

// fakeLocks blocks writes under any scope it holds.
type fakeLocks struct{ locked []string }

func (f fakeLocks) Enforce(path, method string) (string, string, bool) {
	for _, l := range f.locked {
		if method == http.MethodPut && strings.HasPrefix(strings.ToLower(path), strings.ToLower(l)) {
			return l, "ReadOnly", true
		}
	}

	return "", "", false
}

// TestMoveHonorsLocks: a write-blocking lock on the target group rejects the
// move with ScopeLocked and moves nothing on both actions; a lock on a listed
// resource does not block it, as in Azure.
func TestMoveHonorsLocks(t *testing.T) {
	h := newMoveHandler(t, "src", "dst", "free")
	m := newFakeMover(thing("src", "a"), thing("src", "b"))
	h.SetMovers([]resourcegroups.ResourceMover{m})
	h.SetLockChecker(fakeLocks{locked: []string{groupPath("dst"), thing("src", "b")}})

	for _, action := range []string{"/validateMoveResources", "/moveResources"} {
		code, out, _ := call(t, h, http.MethodPost, groupPath("src")+action, moveReq(groupPath("dst"), thing("src", "a")))
		if code != http.StatusConflict || codeOf(out) != "ScopeLocked" {
			t.Errorf("locked target %s: %d %v, want 409 ScopeLocked", action, code, out)
		}
	}

	if got := m.movedIDs(); len(got) != 0 {
		t.Fatalf("a locked move moved %v", got)
	}

	if code, out, _ := call(t, h, http.MethodPost, groupPath("src")+"/moveResources",
		moveReq(groupPath("free"), thing("src", "a"), thing("src", "b"))); code != http.StatusAccepted {
		t.Fatalf("move of a locked resource into an unlocked group: %d %v", code, out)
	}
}

// TestMoveObserverGetsOldAndNewIDs: after each resource moves, the observer is
// told its old and new id, across subscriptions too, and not for a resource
// whose move failed.
func TestMoveObserverGetsOldAndNewIDs(t *testing.T) {
	h := newMoveHandler(t, "src")

	const otherSub = "sub-other"

	if code, out, _ := call(t, h, http.MethodPut, "/subscriptions/"+otherSub+"/resourceGroups/dst",
		`{"location":"eastus"}`); code != http.StatusCreated {
		t.Fatalf("create target: %d %v", code, out)
	}

	m := newFakeMover(thing("src", "a"), thing("src", "b"))
	m.failOn = thing("src", "b")
	h.SetMovers([]resourcegroups.ResourceMover{m})

	var seen []scope.Move

	h.SetMoveObserver(func(mv scope.Move) { seen = append(seen, mv) })

	call(t, h, http.MethodPost, groupPath("src")+"/moveResources",
		moveReq("/subscriptions/"+otherSub+"/resourceGroups/dst", thing("src", "a"), thing("src", "b")))

	want := scope.Move{
		ResourceID: thing("src", "a"),
		OldRoot:    groupPath("src"),
		NewRoot:    "/subscriptions/" + otherSub + "/resourceGroups/dst",
	}
	if len(seen) != 1 || seen[0] != want {
		t.Fatalf("observer saw %v, want [%v]", seen, want)
	}
}

// faultyMover fails CheckMove with a backend fault.
type faultyMover struct{}

func (faultyMover) CheckMove(context.Context, string, resourcegroups.MoveTarget) (bool, error) {
	return false, cerrors.Newf(cerrors.Internal, "backend unavailable")
}

func (faultyMover) MoveResource(context.Context, string, resourcegroups.MoveTarget) error { return nil }

// TestMoveBackendFaultIsNotAValidationRefusal: a mover's backend fault is
// answered as a server error, not as ResourceMoveProviderValidationFailed.
func TestMoveBackendFaultIsNotAValidationRefusal(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	h.SetMovers([]resourcegroups.ResourceMover{faultyMover{}})

	code, out, _ := call(t, h, http.MethodPost, groupPath("src")+"/validateMoveResources",
		moveReq(groupPath("dst"), thing("src", "a")))
	if code != http.StatusInternalServerError || codeOf(out) == "ResourceMoveProviderValidationFailed" {
		t.Fatalf("backend fault: %d %v, want 500", code, out)
	}
}

// blockingMover holds MoveResource until release is closed.
type blockingMover struct {
	started chan struct{}
	release chan struct{}
}

func (blockingMover) CheckMove(context.Context, string, resourcegroups.MoveTarget) (bool, error) {
	return true, nil
}

func (b blockingMover) MoveResource(context.Context, string, resourcegroups.MoveTarget) error {
	close(b.started)
	<-b.release

	return nil
}

// TestGroupDeleteWaitsForMove: deleting the target group while a move into it
// runs waits for the move, so the delete's cascade then reaches what moved.
func TestGroupDeleteWaitsForMove(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	b := blockingMover{started: make(chan struct{}), release: make(chan struct{})}
	h.SetMovers([]resourcegroups.ResourceMover{b})

	moved := make(chan int, 1)

	go func() {
		code, _, _ := call(t, h, http.MethodPost, groupPath("src")+"/moveResources", moveReq(groupPath("dst"), thing("src", "a")))
		moved <- code
	}()

	<-b.started

	deleted := make(chan int, 1)

	go func() {
		code, _, _ := call(t, h, http.MethodDelete, groupPath("dst"), "")
		deleted <- code
	}()

	select {
	case code := <-deleted:
		t.Fatalf("group delete finished (%d) while a move into it was running", code)
	case <-time.After(waitForBlocked):
	}

	close(b.release)

	if code := <-moved; code != http.StatusAccepted {
		t.Errorf("move: %d, want 202", code)
	}

	if code := <-deleted; code != http.StatusAccepted {
		t.Errorf("delete after the move: %d, want 202", code)
	}
}

type fakeRekeyer struct{}

func (fakeRekeyer) MoveTree(scope.Move) {}

// TestCollectRekeyers keeps only handlers that implement IDRekeyer, in order.
func TestCollectRekeyers(t *testing.T) {
	a, b := fakeRekeyer{}, fakeRekeyer{}
	got := resourcegroups.CollectRekeyers([]any{a, newFakeMover(), b})

	if len(got) != 2 {
		t.Fatalf("CollectRekeyers = %v, want 2", got)
	}
}
