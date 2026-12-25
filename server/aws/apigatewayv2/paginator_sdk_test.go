package apigatewayv2_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// TestSDKGetApisPaginator pages GetApis two at a time through the SDK, which
// has no paginator for it. The change deletes the first API of the first page.
func TestSDKGetApisPaginator(t *testing.T) {
	c := newSDK(t)
	ctx := context.Background()

	for range 5 {
		sdkAPI(t, c, types.ProtocolTypeHttp)
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		return drivertest.TokenPager(func(token *string) ([]string, *string, error) {
			out, err := c.GetApis(ctx, &apigatewayv2.GetApisInput{MaxResults: aws.String("2"), NextToken: token})
			if err != nil {
				return nil, nil, err
			}

			ids := make([]string, 0, len(out.Items))
			for _, a := range out.Items {
				ids = append(ids, aws.ToString(a.ApiId))
			}

			return ids, out.NextToken, nil
		})
	}, func(first []string) {
		if _, err := c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(first[0])}); err != nil {
			t.Fatalf("DeleteApi: %v", err)
		}
	})

	if _, err := c.GetApis(ctx, &apigatewayv2.GetApisInput{NextToken: aws.String("not-a-token")}); err == nil {
		t.Fatal("GetApis accepted a bad NextToken")
	}
}
