package route53resolver

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// TestConcurrentFirewallDomainsAndOutposts adds domains to one list and edits
// one Outpost resolver from several goroutines while others read them and
// scribble on what they got. A stored value is never written in place and a
// caller only gets copies, so the race detector must stay quiet and no domain
// may be lost.
func TestConcurrentFirewallDomainsAndOutposts(t *testing.T) {
	const workers, edits = 4, 10

	m, ctx := newTestMock(), context.Background()

	dl, err := m.CreateFirewallDomainList(ctx, "", "race", nil)
	require.NoError(t, err)

	op, err := m.CreateOutpostResolver(ctx, &driver.CreateOutpostResolverInput{Name: "race"})
	require.NoError(t, err)

	var wg sync.WaitGroup

	for w := range workers {
		wg.Go(func() {
			for i := range edits {
				got, err := m.UpdateFirewallDomains(ctx, dl.ID, domainOpAdd, []string{fmt.Sprintf("w%d-%d.example.com", w, i)})
				if assert.NoError(t, err) {
					got.Name = "scribble"
				}

				out, err := m.UpdateOutpostResolver(ctx, &driver.UpdateOutpostResolverInput{ID: op.ID, InstanceCount: ptr(int32(edits))})
				if assert.NoError(t, err) {
					out.Name = "scribble"
				}
			}
		})
		wg.Go(func() {
			for range edits {
				got, err := m.GetFirewallDomainList(ctx, dl.ID)
				if assert.NoError(t, err) {
					got.DomainCount, got.Name = -1, "scribble"
				}

				domains, _, err := m.ListFirewallDomains(ctx, dl.ID, driver.ListOptions{})
				if assert.NoError(t, err) {
					clear(domains)
				}

				out, err := m.GetOutpostResolver(ctx, op.ID)
				if assert.NoError(t, err) {
					out.InstanceCount, out.Name = -1, "scribble"
				}
			}
		})
	}

	wg.Wait()

	got, err := m.GetFirewallDomainList(ctx, dl.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(workers*edits), got.DomainCount)
	assert.Equal(t, "race", got.Name)

	domains, _, err := m.ListFirewallDomains(ctx, dl.ID, driver.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, domains, workers*edits)
	assert.NotContains(t, domains, "")

	out, err := m.GetOutpostResolver(ctx, op.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(edits), out.InstanceCount)
	assert.Equal(t, "race", out.Name)
}
