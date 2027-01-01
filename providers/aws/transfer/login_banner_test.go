package transfer

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

// TestLoginBanners: a server keeps its login banners, and an update of one
// leaves the other alone.
func TestLoginBanners(t *testing.T) {
	m := newMock(t)

	id, err := m.CreateServer(t.Context(), driver.Server{PreAuthenticationLoginBanner: "before", PostAuthenticationLoginBanner: "after"})
	requireNoError(t, err, "CreateServer")
	requireNoError(t, m.UpdateServer(t.Context(), id, driver.ServerUpdate{PreAuthenticationLoginBanner: ptr("changed")}), "UpdateServer")

	s, err := m.DescribeServer(t.Context(), id)
	requireNoError(t, err, "DescribeServer")

	if s.PreAuthenticationLoginBanner != "changed" || s.PostAuthenticationLoginBanner != "after" {
		t.Fatalf("banners = %q, %q; want changed, after", s.PreAuthenticationLoginBanner, s.PostAuthenticationLoginBanner)
	}
}
