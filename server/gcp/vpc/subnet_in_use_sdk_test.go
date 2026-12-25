package vpc_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestDeleteSubnetWithLeasedIPFails deletes a subnetwork that still leases an
// IP to an instance, an internal address or an internal forwarding rule. Each
// delete fails with 400 resourceInUseByAnotherResource naming the holder, as
// in GCP, and the subnetwork stays.
func TestDeleteSubnetWithLeasedIPFails(t *testing.T) {
	tests := []struct {
		name   string
		create func(ctx context.Context, e *leaseEnv) error
		holder string
		gap    *servetest.Gap
	}{
		{
			name:   "instance",
			create: func(ctx context.Context, e *leaseEnv) error { return e.instance(ctx, "vm", "") },
			holder: "/zones/" + zoneInRegion + "/instances/vm",
		},
		{
			name:   "address",
			create: func(ctx context.Context, e *leaseEnv) error { return e.internalAddress(ctx, "ip") },
			holder: "/regions/" + testRegion + "/addresses/ip",
		},
		{
			name:   "forwarding-rule",
			create: func(ctx context.Context, e *leaseEnv) error { return e.internalRule(ctx, "fr") },
			holder: "/regions/" + testRegion + "/forwardingRules/fr",
			gap:    &servetest.Gap{Issues: []string{"A11"}, Symptom: "delete succeeded"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			e := newLeaseEnv(t)

			if err := tt.create(ctx, e); err != nil {
				t.Fatal(err)
			}

			servetest.Expect(t, tt.gap, tt.name, func() error {
				return subnetDeleteRefused(ctx, e, tt.holder)
			})
		})
	}
}

// subnetDeleteRefused deletes the lease subnetwork and wants a 400
// resourceInUseByAnotherResource naming holder, with the subnetwork kept.
func subnetDeleteRefused(ctx context.Context, e *leaseEnv, holder string) error {
	_, err := e.subs.Delete(ctx, &computepb.DeleteSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: leaseSubnet})
	if err == nil {
		return errors.New("delete succeeded, want 400 resourceInUseByAnotherResource")
	}

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || len(gerr.Errors) == 0 ||
		gerr.Errors[0].Reason != "resourceInUseByAnotherResource" || !strings.Contains(gerr.Message, holder) {
		return errors.New("delete error " + err.Error() + ", want 400 resourceInUseByAnotherResource naming " + holder)
	}

	_, err = e.subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: leaseSubnet})

	return err
}
