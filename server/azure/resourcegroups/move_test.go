package resourcegroups_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	lockdriver "github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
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

func (f *fakeMover) CheckMove(_ context.Context, mv scope.Move) error {
	f.mu.RLock()
	defer f.mu.RUnlock()

	if !f.owned[strings.ToLower(mv.ResourceID)] {
		return cerrors.Newf(cerrors.NotFound, "no thing %q", mv.ResourceID)
	}

	if strings.EqualFold(mv.ResourceID, f.reject) {
		return cerrors.Newf(cerrors.AlreadyExists, "a thing named %q already exists", mv.ResourceID)
	}

	return nil
}

func (f *fakeMover) Move(_ context.Context, mv scope.Move) error {
	id := mv.ResourceID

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

func newMoveHandler(t *testing.T, groups ...string) *groupServer {
	t.Helper()

	h := serveGroups(t)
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
	h.registry.Register(a)
	h.registry.Register(b)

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
	h.registry.Register(m)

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
	h.registry.Register(m)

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
	h.registry.Register(m)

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
	if !servetest.Claims(h, req) {
		t.Error("handler does not claim a lower-case validatemoveresources path")
	}

	other := httptest.NewRequestWithContext(context.Background(), http.MethodPost, groupPath("src")+"/moveSomething"+mvAPI, nil)
	if servetest.Claims(h, other) {
		t.Error("handler claims an unknown resource-group action")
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
	h.registry.Register(m)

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

func (f fakeLocks) Covering(path string) []lockdriver.Lock {
	var out []lockdriver.Lock

	for _, l := range f.locked {
		if strings.HasPrefix(strings.ToLower(path), strings.ToLower(l)) {
			out = append(out, lockdriver.Lock{Scope: l, Level: lockdriver.LevelReadOnly})
		}
	}

	return out
}

// TestMoveHonorsLocks: a write-blocking lock on the target group rejects the
// move with ScopeLocked and moves nothing on both actions; a lock on a listed
// resource does not block it, as in Azure.
func TestMoveHonorsLocks(t *testing.T) {
	h := newMoveHandler(t, "src", "dst", "free")
	m := newFakeMover(thing("src", "a"), thing("src", "b"))
	h.registry.Register(m)
	h.groups.SetLocks(fakeLocks{locked: []string{groupPath("dst"), thing("src", "b")}})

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

// moveRecorder keeps state by resource id and records the moves it is told of.
type moveRecorder struct{ moves []scope.Move }

func (m *moveRecorder) MoveTree(_ context.Context, mv scope.Move) error {
	m.moves = append(m.moves, mv)

	return nil
}

// TestMoveObserverGetsOldAndNewIDs: after each resource moves, a service that
// keeps state by its id is told its old and new id, across subscriptions too, and not for a resource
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
	h.registry.Register(m)

	seen := &moveRecorder{}
	h.registry.Register(seen)

	call(t, h, http.MethodPost, groupPath("src")+"/moveResources",
		moveReq("/subscriptions/"+otherSub+"/resourceGroups/dst", thing("src", "a"), thing("src", "b")))

	want := scope.Move{
		ResourceID: thing("src", "a"),
		OldRoot:    groupPath("src"),
		NewRoot:    "/subscriptions/" + otherSub + "/resourceGroups/dst",
	}
	if len(seen.moves) != 1 || seen.moves[0] != want {
		t.Fatalf("the extension member saw %v, want [%v]", seen.moves, want)
	}
}

// faultyMover fails CheckMove with a backend fault.
type faultyMover struct{}

func (faultyMover) CheckMove(context.Context, scope.Move) error {
	return cerrors.Newf(cerrors.Internal, "backend unavailable")
}

func (faultyMover) Move(context.Context, scope.Move) error { return nil }

// TestMoveBackendFaultIsNotAValidationRefusal: a mover's backend fault is
// answered as a server error, not as ResourceMoveProviderValidationFailed.
func TestMoveBackendFaultIsNotAValidationRefusal(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	h.registry.Register(faultyMover{})

	code, out, _ := call(t, h, http.MethodPost, groupPath("src")+"/validateMoveResources",
		moveReq(groupPath("dst"), thing("src", "a")))
	if code != http.StatusInternalServerError || codeOf(out) == "ResourceMoveProviderValidationFailed" {
		t.Fatalf("backend fault: %d %v, want 500", code, out)
	}
}

// blockingMover holds Move until release is closed.
type blockingMover struct {
	started chan struct{}
	release chan struct{}
}

func (blockingMover) CheckMove(context.Context, scope.Move) error { return nil }

func (b blockingMover) Move(context.Context, scope.Move) error {
	close(b.started)
	<-b.release

	return nil
}

// TestGroupDeleteWaitsForMove: deleting the target group while a move into it
// runs waits for the move, so the delete's cascade then reaches what moved.
func TestGroupDeleteWaitsForMove(t *testing.T) {
	h := newMoveHandler(t, "src", "dst")
	b := blockingMover{started: make(chan struct{}), release: make(chan struct{})}
	h.registry.Register(b)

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

// TestConcurrentWriteDuringMove: while resources move between two groups, a write
// and a delete in either group get 409 ResourcesBeingMoved and a read shows the
// state.
func TestConcurrentWriteDuringMove(t *testing.T) {
	cloud := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	slow := blockingMover{started: make(chan struct{}), release: make(chan struct{})}
	registry := containers.NewRegistry(containers.Cascade)
	registry.Register(slow)
	cloud.ResourceGroups.SetMembers(registry)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	ctx, opts := t.Context(), armOpts(ts)

	groups, err := armresources.NewResourceGroupsClient(subID, sdkconfig.AzureCredential(), opts)
	mustDo(t, err)

	resources, err := armresources.NewClient(subID, sdkconfig.AzureCredential(), opts)
	mustDo(t, err)

	networks, err := armnetwork.NewVirtualNetworksClient(subID, sdkconfig.AzureCredential(), opts)
	mustDo(t, err)

	network := armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}
	create := func(group, name string) error {
		poller, err := networks.BeginCreateOrUpdate(ctx, group, name, network, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}

		return err
	}

	for _, g := range []string{"from", "into"} {
		_, err = groups.CreateOrUpdate(ctx, g, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
		mustDo(t, err)
		mustDo(t, create(g, "kept"))
	}

	group := "/subscriptions/" + subID + "/resourceGroups/"
	moved := make(chan error, 1)

	go func() {
		poller, err := resources.BeginMoveResources(ctx, "from", armresources.MoveInfo{
			Resources:           []*string{to.Ptr(group + "from" + mvPrefix + "a")},
			TargetResourceGroup: to.Ptr(group + "into"),
		}, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}

		moved <- err
	}()

	<-slow.started

	for _, g := range []string{"from", "into"} {
		_, delErr := networks.BeginDelete(ctx, g, "kept", nil)

		for call, err := range map[string]error{"create": create(g, "late"), "delete": delErr} {
			var respErr *azcore.ResponseError
			if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusConflict || respErr.ErrorCode != "ResourcesBeingMoved" {
				t.Errorf("%s in %s during the move = %v, want 409 ResourcesBeingMoved", call, g, err)
			}
		}

		got, err := groups.Get(ctx, g, nil)
		if err != nil || got.Properties == nil || *got.Properties.ProvisioningState != "MovingResources" {
			t.Errorf("group %s during the move = %+v, %v; want MovingResources", g, got.ResourceGroup, err)
		}
	}

	close(slow.release)
	mustDo(t, <-moved)

	for _, g := range []string{"from", "into"} {
		if err := create(g, "after"); err != nil {
			t.Errorf("create in %s after the move: %v", g, err)
		}
	}
}
