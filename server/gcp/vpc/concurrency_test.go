package vpc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	computev1 "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	// concurrentCalls is how many requests each race sends at once.
	concurrentCalls = 16
	// raceRounds repeats a short race so a missing lock shows up reliably.
	raceRounds = 20
)

// frontEnds returns n compute/v1 clients, each talking to its own server over
// one shared provider. Two servers stand for the library and serve, or two
// listeners, writing the same state: only a provider lock covers both.
func frontEnds(t *testing.T, n int) []*computev1.Service {
	t.Helper()

	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	out := make([]*computev1.Service, 0, n)

	for range n {
		ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Networking: cloudP.VPC, Compute: cloudP.GCE, Operations: cloudP.Operations}))
		t.Cleanup(ts.Close)

		svc, err := computev1.NewService(context.Background(), option.WithEndpoint(ts.URL+"/compute/v1/"),
			option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
		if err != nil {
			t.Fatalf("compute.NewService: %v", err)
		}

		out = append(out, svc)
	}

	return out
}

// race runs call(i) concurrentCalls times at once and returns the errors.
func race(call func(i int) error) []error {
	errs := make([]error, concurrentCalls)

	var wg sync.WaitGroup

	for i := range concurrentCalls {
		wg.Add(1)

		go func() {
			defer wg.Done()

			errs[i] = call(i)
		}()
	}

	wg.Wait()

	return errs
}

type frontEndCase struct {
	name string
	n    int
}

func frontEndCases() []frontEndCase {
	return []frontEndCase{{"one-server", 1}, {"two-servers", 2}}
}

// TestConcurrentPeeringKeepsEveryEntry sends parallel addPeering calls for one
// network and checks that every peering lands in its peerings[].
func TestConcurrentPeeringKeepsEveryEntry(t *testing.T) {
	for _, tc := range frontEndCases() {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			svcs := frontEnds(t, tc.n)

			insertCustomNet(ctx, t, svcs[0], "hub")

			for i := range concurrentCalls {
				insertCustomNet(ctx, t, svcs[0], fmt.Sprintf("spoke%d", i))
			}

			errs := race(func(i int) error {
				return addPeeringTo(ctx, svcs[i%tc.n], "hub", fmt.Sprintf("p%d", i), fmt.Sprintf("spoke%d", i), false)
			})

			for _, err := range errs {
				if err != nil {
					t.Fatalf("addPeering: %v", err)
				}
			}

			hub, err := svcs[0].Networks.Get(testProject, "hub").Context(ctx).Do()
			if err != nil {
				t.Fatalf("get hub: %v", err)
			}

			if len(hub.Peerings) != concurrentCalls {
				t.Fatalf("hub has %d peerings, want %d", len(hub.Peerings), concurrentCalls)
			}
		})
	}
}

// patchRound sends concurrentCalls patches of fp-s0 carrying the fingerprint
// read now, spread over svcs, and returns how many applied. A loser must get
// 412 conditionNotMet.
func patchRound(ctx context.Context, t *testing.T, svcs []*computev1.Service, round int) int {
	t.Helper()

	sub, err := svcs[0].Subnetworks.Get(testProject, testRegion, "fp-s0").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get subnet: %v", err)
	}

	errs := race(func(i int) error {
		_, perr := svcs[i%len(svcs)].Subnetworks.Patch(testProject, testRegion, "fp-s0", &computev1.Subnetwork{
			Description: fmt.Sprintf("round %d patch %d", round, i), Fingerprint: sub.Fingerprint,
			SecondaryIpRanges: []*computev1.SubnetworkSecondaryRange{
				{RangeName: fmt.Sprintf("alias-%d", i), IpCidrRange: fmt.Sprintf("10.3.%d.0/24", i)},
			},
		}).Context(ctx).Do()

		return perr
	})

	wins := 0

	for _, err := range errs {
		var gerr *googleapi.Error

		switch {
		case err == nil:
			wins++
		case errors.As(err, &gerr) && gerr.Code == http.StatusPreconditionFailed:
		default:
			t.Fatalf("patch: %v, want success or 412", err)
		}
	}

	return wins
}

// TestConcurrentFingerprintPatchOneWins sends parallel subnetwork patches that
// all carry the same fingerprint: exactly one applies, the rest get 412.
func TestConcurrentFingerprintPatchOneWins(t *testing.T) {
	for _, tc := range frontEndCases() {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			svcs := frontEnds(t, tc.n)

			// Neighbour subnetworks give each patch's range check real work.
			cidrs := []string{"10.1.0.0/24"}
			for i := range concurrentCalls {
				cidrs = append(cidrs, fmt.Sprintf("10.2.%d.0/24", i))
			}

			insertCustomNet(ctx, t, svcs[0], "fp", cidrs...)

			for round := range raceRounds {
				if wins := patchRound(ctx, t, svcs, round); wins != 1 {
					t.Fatalf("round %d: %d patches applied with one fingerprint, want 1", round, wins)
				}
			}
		})
	}
}

// TestConcurrentPeeringRangeReservationsDistinct reserves VPC_PEERING ranges in
// parallel and checks that no two share a range.
func TestConcurrentPeeringRangeReservationsDistinct(t *testing.T) {
	for _, tc := range frontEndCases() {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			svcs := frontEnds(t, tc.n)

			insertCustomNet(ctx, t, svcs[0], "psa")

			errs := race(func(i int) error {
				_, ierr := svcs[i%tc.n].GlobalAddresses.Insert(testProject, &computev1.Address{
					Name: fmt.Sprintf("range-%d", i), Purpose: "VPC_PEERING", AddressType: "INTERNAL",
					PrefixLength: 16, Network: "global/networks/psa",
				}).Context(ctx).Do()

				return ierr
			})

			for _, err := range errs {
				if err != nil {
					t.Fatalf("reserve range: %v", err)
				}
			}

			list, err := svcs[0].GlobalAddresses.List(testProject).Context(ctx).Do()
			if err != nil {
				t.Fatalf("list: %v", err)
			}

			seen := map[string]string{}

			for _, a := range list.Items {
				if other, dup := seen[a.Address]; dup {
					t.Fatalf("%s and %s both hold %s/16", other, a.Name, a.Address)
				}

				seen[a.Address] = a.Name
			}

			if len(seen) != concurrentCalls {
				t.Fatalf("%d ranges reserved, want %d", len(seen), concurrentCalls)
			}
		})
	}
}
