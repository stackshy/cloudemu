package clouddns_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
)

// Racing changes: rounds, changes per round, and the filler record sets each
// change adds besides the token, which widen the window between validating a
// change and applying it.
const (
	raceRounds   = 30
	raceChanges  = 40
	raceFillers  = 12
	raceZoneName = "race"
	raceDNSName  = "race.example.com."
	raceOldValue = "198.51.100.1"
)

// TestCloudDNSConcurrentChanges races changes.create calls on one zone: every
// change of a round deletes the same token with its old value and adds its
// own, so the changes must apply in one serial order. Exactly one wins, the
// token holds its value, and every other change is refused whole with 412
// conditionNotMet.
func TestCloudDNSConcurrentChanges(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	if _, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{Name: raceZoneName, DnsName: raceDNSName}).
		Context(ctx).Do(); err != nil {
		t.Fatalf("ManagedZones.Create: %v", err)
	}

	for round := range raceRounds {
		token := fmt.Sprintf("token-%d.%s", round, raceDNSName)

		if _, err := svc.Changes.Create(testProject, raceZoneName, &dns.Change{
			Additions: []*dns.ResourceRecordSet{raceRRSet(token, raceOldValue)},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("create %s: %v", token, err)
		}

		errs := raceChangesRound(ctx, svc, token, round)

		if err := checkRaceChanges(raceRRSetValues(t, svc), token, round, errs); err != nil {
			t.Fatal(err)
		}
	}
}

// raceChangesRound sends every change of one round at once and returns each
// change's error.
func raceChangesRound(ctx context.Context, svc *dns.Service, token string, round int) []error {
	errs := make([]error, raceChanges)
	start := make(chan struct{})

	var wg sync.WaitGroup

	for i := range raceChanges {
		wg.Go(func() {
			<-start

			adds := []*dns.ResourceRecordSet{raceRRSet(token, raceChangeValue(i))}
			for f := range raceFillers {
				adds = append(adds, raceRRSet(raceChangeFiller(round, i, f), "192.0.2.10"))
			}

			_, errs[i] = svc.Changes.Create(testProject, raceZoneName, &dns.Change{
				Deletions: []*dns.ResourceRecordSet{raceRRSet(token, raceOldValue)},
				Additions: adds,
			}).Context(ctx).Do()
		})
	}

	close(start)
	wg.Wait()

	return errs
}

func raceRRSet(name, value string) *dns.ResourceRecordSet {
	return &dns.ResourceRecordSet{Name: name, Type: "A", Ttl: 60, Rrdatas: []string{value}}
}

func raceChangeFiller(round, change, f int) string {
	return fmt.Sprintf("r%d-c%d-f%d.%s", round, change, f, raceDNSName)
}

func raceChangeValue(change int) string {
	return fmt.Sprintf("203.0.113.%d", change+1)
}

// raceRRSetValues lists every A record set of the zone as name to first value.
func raceRRSetValues(t *testing.T, svc *dns.Service) map[string]string {
	t.Helper()

	values := map[string]string{}

	err := svc.ResourceRecordSets.List(testProject, raceZoneName).Pages(context.Background(),
		func(page *dns.ResourceRecordSetsListResponse) error {
			for _, rr := range page.Rrsets {
				if rr.Type == "A" && len(rr.Rrdatas) > 0 {
					values[rr.Name] = rr.Rrdatas[0]
				}
			}

			return nil
		})
	if err != nil {
		t.Fatalf("ResourceRecordSets.List: %v", err)
	}

	return values
}

// checkRaceChanges checks one round's outcome is a serial one.
func checkRaceChanges(values map[string]string, token string, round int, errs []error) error {
	winner := -1

	for i, err := range errs {
		if err != nil {
			continue
		}

		if winner >= 0 {
			return fmt.Errorf("round %d: changes %d and %d both applied against one token value (lost record)", round, winner, i)
		}

		winner = i
	}

	if winner < 0 {
		return fmt.Errorf("round %d: no change applied", round)
	}

	if got, want := values[token], raceChangeValue(winner); got != want {
		return fmt.Errorf("round %d: token holds %q, want the winner's %q (lost record)", round, got, want)
	}

	for i, err := range errs {
		for f := range raceFillers {
			if _, present := values[raceChangeFiller(round, i, f)]; present != (i == winner) {
				return fmt.Errorf("round %d: change %d (winner %v) filler %d present %v (partial change)", round, i, i == winner, f, present)
			}
		}

		var gerr *googleapi.Error
		if i != winner && (!errors.As(err, &gerr) || gerr.Code != http.StatusPreconditionFailed) {
			return fmt.Errorf("round %d: change %d refused with %v, want 412 conditionNotMet", round, i, err)
		}
	}

	return nil
}
