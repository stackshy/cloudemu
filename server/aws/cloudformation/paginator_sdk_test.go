package cloudformation_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscfn "github.com/aws/aws-sdk-go-v2/service/cloudformation"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// exportStack creates a stack whose outputs export the given names.
func exportStack(t *testing.T, c *awscfn.Client, stack string, names ...string) {
	t.Helper()

	var b strings.Builder

	fmt.Fprintf(&b, "Resources:\n  Param:\n    Type: AWS::SSM::Parameter\n    Properties:\n      Name: /%s\n      Type: String\n      Value: v\n", stack)
	b.WriteString("Outputs:\n")

	for i, name := range names {
		fmt.Fprintf(&b, "  Out%d:\n    Value: v%d\n    Export:\n      Name: %s\n", i, i, name)
	}

	if _, err := c.CreateStack(context.Background(), &awscfn.CreateStackInput{
		StackName: aws.String(stack), TemplateBody: aws.String(b.String()),
	}); err != nil {
		t.Fatalf("CreateStack %s: %v", stack, err)
	}
}

// TestListExportsPaginator walks ListExports with the SDK paginator. A page
// holds 100 exports and the request has no size, so the stack exports 150.
// The change adds an export whose name sorts before the first page.
func TestListExportsPaginator(t *testing.T) {
	ctx := context.Background()
	c, _ := bootWithProvider(t)

	names := make([]string, 150)
	for i := range names {
		names[i] = fmt.Sprintf("export-%03d", i)
	}

	exportStack(t, c, "exporter", names...)

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awscfn.NewListExportsPaginator(c, &awscfn.ListExportsInput{})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awscfn.ListExportsOutput) []string {
			ids := make([]string, 0, len(o.Exports))
			for _, e := range o.Exports {
				ids = append(ids, aws.ToString(e.Name))
			}

			return ids
		})
	}, func([]string) { exportStack(t, c, "early", "a-first-export") })

	if _, err := c.ListExports(ctx, &awscfn.ListExportsInput{NextToken: aws.String("not-a-token")}); err == nil {
		t.Fatal("ListExports accepted a bad NextToken")
	}
}
