package resourceexplorer2_test

import (
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	rex "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	rxHome  = "us-east-1"
	rxOther = "us-west-2"
)

// goSearch returns the sorted ARNs a Go caller of p finds.
func goSearch(t *testing.T, p *awsprovider.Provider, query string) []string {
	t.Helper()

	out, err := p.ResourceExplorer.Search(t.Context(), driver.SearchInput{QueryString: &query})
	require.NoError(t, err)

	arns := make([]string, len(out.Resources))
	for i := range out.Resources {
		arns[i] = out.Resources[i].ARN
	}

	slices.Sort(arns)

	return arns
}

// TestAggregatorSearchesEveryRegionForGoCallers puts a bucket in each of two
// regions and compares what a Go caller and an SDK client of the server find,
// with the index a region starts with, a LOCAL one and an AGGREGATOR.
func TestAggregatorSearchesEveryRegionForGoCallers(t *testing.T) {
	ctx := t.Context()
	home := cloudemu.NewAWS(config.WithRegion(rxHome))
	set := awsserver.NewRegionSet(home, awsserver.DriversFrom)
	other := set.GetOrCreate(rxOther)

	require.NoError(t, home.S3.CreateBucket(ctx, "east-bucket"))
	require.NoError(t, other.S3.CreateBucket(ctx, "west-bucket"))

	ts := httptest.NewServer(set.Server())
	t.Cleanup(ts.Close)

	client := newREXClient(t, ts.URL)
	check := func(name string, want ...string) {
		t.Helper()

		out, err := client.Search(ctx, &rex.SearchInput{QueryString: aws.String("service:s3")})
		require.NoError(t, err)

		served := make([]string, len(out.Resources))
		for i := range out.Resources {
			served[i] = aws.ToString(out.Resources[i].Arn)
		}

		slices.Sort(served)

		assert.Equal(t, want, goSearch(t, home, "service:s3"), "%s: Go caller", name)
		assert.Equal(t, want, served, "%s: server", name)
	}

	check("starting index", "arn:aws:s3:::east-bucket", "arn:aws:s3:::west-bucket")

	idx, err := home.ResourceExplorer.CreateIndex(ctx, nil)
	require.NoError(t, err)
	check("LOCAL index", "arn:aws:s3:::east-bucket")

	_, err = home.ResourceExplorer.UpdateIndexType(ctx, idx.ARN, driver.IndexTypeAggregator)
	require.NoError(t, err)
	check("AGGREGATOR index", "arn:aws:s3:::east-bucket", "arn:aws:s3:::west-bucket")
}

// TestAggregatorSearchesSiblings needs no server at all.
func TestAggregatorSearchesSiblings(t *testing.T) {
	home := cloudemu.NewAWS(config.WithRegion(rxHome))
	other := home.Sibling(rxOther)

	require.NoError(t, home.S3.CreateBucket(t.Context(), "east-bucket"))
	require.NoError(t, other.S3.CreateBucket(t.Context(), "west-bucket"))

	want := []string{"arn:aws:s3:::east-bucket", "arn:aws:s3:::west-bucket"}
	assert.Equal(t, want, goSearch(t, home, "service:s3"))
	assert.Equal(t, want, goSearch(t, other, "service:s3"))
	assert.Empty(t, goSearch(t, cloudemu.NewAWS(), "service:s3"), "another account has its own registry")
}

// TestSearchNeedsQueryString gives a Go caller the refusal of the server.
func TestSearchNeedsQueryString(t *testing.T) {
	_, err := cloudemu.NewAWS().ResourceExplorer.Search(t.Context(), driver.SearchInput{})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
	assert.Equal(t, "QueryString is required", cerrors.Message(err))
}

// TestDeniedReasons tells "not signed in" from "access denied" on both sides.
func TestDeniedReasons(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewAWS()
	client := rexClientFor(t, cloud)

	_, _, err := cloud.ResourceExplorer.ListIndexesForMembers(ctx, driver.ListMemberIndexesInput{AccountIDs: []string{"123456789012"}})
	assert.Equal(t, driver.ReasonNotAdministrator, cerrors.ReasonOf(err))

	_, err = client.ListIndexesForMembers(ctx, &rex.ListIndexesForMembersInput{AccountIdList: []string{"123456789012"}})
	requireCode(t, err, "AccessDeniedException")

	idx, err := cloud.ResourceExplorer.GetIndex(ctx)
	require.NoError(t, err)
	_, _, err = cloud.ResourceExplorer.DeleteIndex(ctx, idx.ARN)
	require.NoError(t, err)

	_, err = cloud.ResourceExplorer.ListResources(ctx, driver.ListResourcesInput{})
	assert.Equal(t, driver.ReasonNoIndex, cerrors.ReasonOf(err))

	_, err = client.ListResources(ctx, &rex.ListResourcesInput{})
	requireCode(t, err, "UnauthorizedException")
}
