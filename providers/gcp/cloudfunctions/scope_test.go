package cloudfunctions

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	eastFn = "projects/p/locations/us-east1/functions/fn"
	westFn = "projects/p/locations/us-west1/functions/fn"
)

func TestFunctionsWithOneIDInTwoLocations(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: eastFn, Runtime: "go126"})
	require.NoError(t, err)

	// One function of the id: the id is enough to name it.
	got, err := m.GetFunction(ctx, "fn")
	require.NoError(t, err)
	assert.Equal(t, "fn", got.Name)
	assert.Equal(t, eastFn, got.ARN)

	_, err = m.GetFunction(ctx, westFn)
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.CreateFunction(ctx, driver.FunctionConfig{Name: westFn, Runtime: "go126"})
	require.NoError(t, err)

	_, err = m.GetFunction(ctx, "fn")
	assert.True(t, cerrors.IsInvalidArgument(err), "ambiguous id: %v", err)

	m.RegisterHandler("fn", func(context.Context, []byte) ([]byte, error) { return []byte("any"), nil })
	m.RegisterHandler(westFn, func(context.Context, []byte) ([]byte, error) { return []byte("west"), nil })

	for name, want := range map[string]string{eastFn: "any", westFn: "west"} {
		out, err := m.Invoke(ctx, driver.InvokeInput{FunctionName: name})
		require.NoError(t, err)
		assert.Equal(t, want, string(out.Payload))
	}

	require.NoError(t, m.DeleteFunction(ctx, westFn))

	_, err = m.GetFunction(ctx, eastFn)
	require.NoError(t, err)
}

func TestFunctionCreatedByIDTakesItEverywhere(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: "fn", Runtime: "go126"})
	require.NoError(t, err)

	_, err = m.GetFunction(ctx, eastFn)
	require.NoError(t, err)

	_, err = m.CreateFunction(ctx, driver.FunctionConfig{Name: eastFn, Runtime: "go126"})
	assert.True(t, cerrors.IsAlreadyExists(err))

	require.NoError(t, m.DeleteFunction(ctx, eastFn))

	_, err = m.CreateFunction(ctx, driver.FunctionConfig{Name: eastFn, Runtime: "go126"})
	require.NoError(t, err)

	_, err = m.CreateFunction(ctx, driver.FunctionConfig{Name: "fn", Runtime: "go126"})
	assert.True(t, cerrors.IsAlreadyExists(err))
}

// TestConcurrentCreatesOfOneID checks that a create by id and one by resource
// name never both take the id.
func TestConcurrentCreatesOfOneID(t *testing.T) {
	for range 50 {
		m := newTestMock()

		var (
			wg      sync.WaitGroup
			created atomic.Int32
		)

		for _, name := range []string{"fn", eastFn} {
			wg.Add(1)

			go func() {
				defer wg.Done()

				if _, err := m.CreateFunction(context.Background(), driver.FunctionConfig{Name: name, Runtime: "go126"}); err == nil {
					created.Add(1)
				}
			}()
		}

		wg.Wait()
		require.Equal(t, int32(1), created.Load())
	}
}
