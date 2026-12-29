package cosmosdb_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// newLimitedSQLEnv serves a provider with chain in its interceptors and a
// container app/users with its own throughput. The clock moves one second
// before every request, which refills one token of a limiter that allows one
// request per second.
func newLimitedSQLEnv(t *testing.T, chain func(config.Clock) config.Interceptor) sqlEnv {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := cloudemu.NewAzure(config.WithClock(clock), config.WithInterceptors(chain(clock)))
	h := azureserver.New(azureserver.Drivers{CosmosDB: p.CosmosDB})

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clock.Advance(time.Second)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	env := newSQLEnvAt(t, ts)
	env.createAccount(t, "rg-1", "limited", "eastus")
	env.putDatabase(t, "rg-1", "limited", "app", nil)
	env.putContainer(t, "rg-1", "limited", "app", &armcosmos.SQLContainerResource{
		ID:           to.Ptr("users"),
		PartitionKey: &armcosmos.ContainerPartitionKey{Paths: []*string{to.Ptr("/pk")}, Kind: to.Ptr(armcosmos.PartitionKindHash)},
	}, &armcosmos.CreateUpdateOptions{Throughput: to.Ptr[int32](400)})

	return env
}

// TestThroughputTakesOneToken: finding the container and serving its
// throughput is one request, so it takes one token of the rate limit.
func TestThroughputTakesOneToken(t *testing.T) {
	env := newLimitedSQLEnv(t, func(c config.Clock) config.Interceptor { return ratelimit.New(1, 1, c) })

	got, err := env.sql.GetSQLContainerThroughput(context.Background(), "rg-1", "limited", "app", "users", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(400), *got.Properties.Resource.Throughput)
}

// TestThroughputKeepsTheLookupError: a throttled lookup of the container
// answers 429, and only a container that does not exist answers 404.
func TestThroughputKeepsTheLookupError(t *testing.T) {
	inj := inject.NewInjector()
	env := newLimitedSQLEnv(t, func(config.Clock) config.Interceptor { return inj })

	status := func(container string) int {
		var failure *azcore.ResponseError

		_, err := env.sql.GetSQLContainerThroughput(context.Background(), "rg-1", "limited", "app", container, nil)
		require.True(t, errors.As(err, &failure), "%v", err)

		return failure.StatusCode
	}

	assert.Equal(t, http.StatusNotFound, status("absent"))

	inj.Set(inject.Rule{Operation: "DescribeTable"}, cerrors.New(cerrors.Throttled, "injected"), inject.Always{})
	assert.Equal(t, http.StatusTooManyRequests, status("users"))

	_, err := env.sql.BeginMigrateSQLContainerToAutoscale(context.Background(), "rg-1", "limited", "app", "users", nil)

	var failure *azcore.ResponseError

	require.True(t, errors.As(err, &failure), "%v", err)
	assert.Equal(t, http.StatusTooManyRequests, failure.StatusCode)
}
