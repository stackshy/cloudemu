package eventgrid

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestRegenerateKeys: rotating one key of a topic or domain changes only that
// key, every time, and an unknown key name is refused.
func TestRegenerateKeys(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	createTestTopic(t, m, "orders")

	_, err := m.CreateOrUpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{})
	require.NoError(t, err)

	for name, c := range map[string]struct {
		keys       func() (*driver.EventGridKeys, error)
		regenerate func(keyName string) (*driver.EventGridKeys, error)
	}{
		"topic": {
			func() (*driver.EventGridKeys, error) { return m.TopicKeys(ctx, "orders") },
			func(k string) (*driver.EventGridKeys, error) { return m.RegenerateTopicKey(ctx, "orders", k) },
		},
		"domain": {
			func() (*driver.EventGridKeys, error) { return m.DomainKeys(ctx, ref("d1")) },
			func(k string) (*driver.EventGridKeys, error) { return m.RegenerateDomainKey(ctx, ref("d1"), k) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			first, err := c.keys()
			require.NoError(t, err)
			assert.NotEqual(t, first.Key1, first.Key2)

			second, err := c.regenerate("key1")
			require.NoError(t, err)
			assert.NotEqual(t, first.Key1, second.Key1)
			assert.Equal(t, first.Key2, second.Key2)

			third, err := c.regenerate("key1")
			require.NoError(t, err)
			assert.NotContains(t, []string{first.Key1, second.Key1}, third.Key1)

			fourth, err := c.regenerate("key2")
			require.NoError(t, err)
			assert.Equal(t, third.Key1, fourth.Key1)
			assert.NotEqual(t, third.Key2, fourth.Key2)

			_, err = c.regenerate("key3")
			assert.True(t, errors.IsInvalidArgument(err), "%v", err)

			got, err := c.keys()
			require.NoError(t, err)
			assert.Equal(t, fourth, got)
		})
	}

	_, err = m.TopicKeys(ctx, "absent")
	assert.True(t, errors.IsNotFound(err))
	_, err = m.RegenerateTopicKey(ctx, "absent", "key1")
	assert.True(t, errors.IsNotFound(err))
}
