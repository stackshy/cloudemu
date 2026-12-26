package eventgrid

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func ref(name string) driver.EventGridRef {
	return driver.EventGridRef{Subscription: "s1", ResourceGroup: "rg1", Name: name}
}

func TestDomainLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	d, err := m.CreateOrUpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{Tags: map[string]string{"env": "dev"}})
	require.NoError(t, err)
	assert.Equal(t, &driver.EventGridDomain{
		Subscription: "s1", ResourceGroup: "rg1", Name: "d1", Location: "global", Tags: map[string]string{"env": "dev"},
		InputSchema: "EventGridSchema", PublicNetworkAccess: "Enabled",
	}, d)

	d.Tags["env"] = "changed by the caller"

	// An update without tags keeps them; a replace never changes the schema.
	d, err = m.UpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{PublicNetworkAccess: "Disabled"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, d.Tags)
	assert.Equal(t, "Disabled", d.PublicNetworkAccess)

	d, err = m.UpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{Tags: map[string]string{}})
	require.NoError(t, err)
	assert.Empty(t, d.Tags)

	d, err = m.CreateOrUpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{Location: "eastus", InputSchema: "CloudEventSchemaV1_0"})
	require.NoError(t, err)
	assert.Equal(t, "eastus", d.Location)
	assert.Equal(t, "EventGridSchema", d.InputSchema)
	assert.Equal(t, "Disabled", d.PublicNetworkAccess)

	// ARM names compare case-insensitively.
	got, err := m.GetDomain(ctx, driver.EventGridRef{Subscription: "S1", ResourceGroup: "RG1", Name: "D1"})
	require.NoError(t, err)
	assert.Equal(t, "d1", got.Name)

	existed, err := m.DeleteDomain(ctx, ref("d1"))
	require.NoError(t, err)
	assert.True(t, existed)

	existed, err = m.DeleteDomain(ctx, ref("d1"))
	require.NoError(t, err)
	assert.False(t, existed)

	for name, call := range map[string]func() error{
		"get":        func() error { _, err := m.GetDomain(ctx, ref("d1")); return err },
		"update":     func() error { _, err := m.UpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{}); return err },
		"keys":       func() error { _, err := m.DomainKeys(ctx, ref("d1")); return err },
		"regenerate": func() error { _, err := m.RegenerateDomainKey(ctx, ref("d1"), "key1"); return err },
		"put topic":  func() error { return m.PutDomainTopic(ctx, ref("d1"), "t") },
		"get topic":  func() error { return m.GetDomainTopic(ctx, ref("d1"), "t") },
		"topics":     func() error { _, err := m.ListDomainTopics(ctx, ref("d1")); return err },
	} {
		assert.True(t, errors.IsNotFound(call()), "%s of an absent domain", name)
	}
}

func TestListDomainsByScope(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	for _, r := range []driver.EventGridRef{
		{Subscription: "s1", ResourceGroup: "rg1", Name: "b"},
		{Subscription: "s1", ResourceGroup: "rg2", Name: "a"},
		{Subscription: "s2", ResourceGroup: "rg1", Name: "c"},
	} {
		_, err := m.CreateOrUpdateDomain(ctx, r, driver.EventGridDomainInput{})
		require.NoError(t, err)
	}

	names := func(sub, rg string) []string {
		list, err := m.ListDomains(ctx, sub, rg)
		require.NoError(t, err)

		out := make([]string, 0, len(list))
		for i := range list {
			out = append(out, list[i].Name)
		}

		return out
	}

	assert.Equal(t, []string{"a", "b"}, names("s1", ""))
	assert.Equal(t, []string{"b"}, names("s1", "RG1"))
	assert.Empty(t, names("s3", ""))

	require.NoError(t, m.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}))
	assert.Equal(t, []string{"a"}, names("s1", ""))
	assert.Equal(t, []string{"c"}, names("s2", ""))
}

func TestDomainTopics(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateOrUpdateDomain(ctx, ref("d1"), driver.EventGridDomainInput{})
	require.NoError(t, err)

	for _, name := range []string{"b", "a", "b"} {
		require.NoError(t, m.PutDomainTopic(ctx, ref("d1"), name))
	}

	got, err := m.ListDomainTopics(ctx, ref("d1"))
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, got)
	require.NoError(t, m.GetDomainTopic(ctx, ref("d1"), "a"))

	existed, err := m.DeleteDomainTopic(ctx, ref("d1"), "a")
	require.NoError(t, err)
	assert.True(t, existed)
	assert.True(t, errors.IsNotFound(m.GetDomainTopic(ctx, ref("d1"), "a")))

	existed, err = m.DeleteDomainTopic(ctx, ref("absent"), "a")
	require.NoError(t, err)
	assert.False(t, existed)
}
