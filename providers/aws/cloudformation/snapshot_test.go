package cloudformation

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// TestSnapshotKeepsCreateTimeout checks a stack's create timeout survives a
// restore.
func TestSnapshotKeepsCreateTimeout(t *testing.T) {
	ctx := context.Background()
	src := newTestMock(newBacking())

	_, err := src.CreateStack(ctx, &cfn.CreateStackInput{
		StackName: "s", TemplateBody: twoResourceTemplate, TimeoutInMinutes: 15,
	})
	requireNoError(t, err)

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newTestMock(newBacking())
	requireNoError(t, dst.Restore(ctx, raw))

	stacks, err := dst.DescribeStacks(ctx, "s")
	requireNoError(t, err)
	assertEqual(t, len(stacks), 1, "stacks")
	assertEqual(t, stacks[0].TimeoutInMinutes, 15, "timeout")
}
