package cloudformation

import (
	"context"
	"sync"
	"testing"

	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

type tickKey struct{}

// ctxProv records whether the ctx of each Delete came from the tick.
type ctxProv struct {
	mu       *sync.Mutex
	fromTick *[]bool
}

func (ctxProv) Create(_ context.Context, req cfn.ResourceRequest) (*cfn.ProvisionedResource, error) {
	return &cfn.ProvisionedResource{PhysicalID: cfn.PropString(req.Properties, "Name")}, nil
}

func (p ctxProv) Delete(ctx context.Context, _ string, _ map[string]any) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	*p.fromTick = append(*p.fromTick, ctx.Value(tickKey{}) != nil)

	return nil
}

func (ctxProv) RequiresReplacement(string) bool { return false }

// The last phase of a stack operation runs on the tick's ctx, so the calls it
// makes to other services carry the tick's write scope.
func TestSettleUsesTickContext(t *testing.T) {
	var fromTick []bool

	p := ctxProv{mu: &sync.Mutex{}, fromTick: &fromTick}
	m, fc := newSlowAsyncMock(newSlowProv())
	m.SetRegistry(cfn.Registry{"Test::Slow": p})

	ctx := context.Background()

	_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a")})
	requireNoError(t, err)
	fc.Advance(settled)
	m.Tick(ctx, fc.Now())

	requireNoError(t, m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
	fc.Advance(settled)

	if !m.Tick(context.WithValue(ctx, tickKey{}, true), fc.Now()) {
		t.Fatal("Tick finished nothing, want the stack delete")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if len(fromTick) != 1 || !fromTick[0] {
		t.Fatalf("deletes from the tick ctx = %v, want [true]", fromTick)
	}
}
