package route53_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53 "github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// Racing change batches: rounds, batches per client per round, and the
// filler records each batch creates before it swaps the token, which widen
// the window between validating a batch and applying it.
const (
	raceRounds   = 30
	raceBatches  = 20
	raceFillers  = 12
	raceZone     = "race.example.com."
	raceOldValue = "198.51.100.1"
)

// TestRoute53ConcurrentChangeBatches races change batches through one region:
// every batch of a round deletes the same token with its old value and writes
// its own, so the batches must apply in one serial order.
func TestRoute53ConcurrentChangeBatches(t *testing.T) {
	client := newRoute53Client(t)

	raceChangeBatches(t, []*awsr53.Client{client, client})
}

// TestRoute53ConcurrentChangeBatchesAcrossRegions races change batches through
// two region servers built over one provider, the way serve builds a server
// per region over the shared global Route 53: the batches still apply in one
// serial order.
func TestRoute53ConcurrentChangeBatchesAcrossRegions(t *testing.T) {
	cloud := cloudemu.NewAWS()

	var clients []*awsr53.Client

	for _, region := range []string{"us-east-1", "eu-west-1"} {
		ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Route53: cloud.Route53}))
		t.Cleanup(ts.Close)

		clients = append(clients, awsr53.NewFromConfig(sdkconfig.AWS(ts.URL, region, "test", "test", "")))
	}

	raceChangeBatches(t, clients)
}

// raceChangeBatches runs raceRounds rounds of raceBatches batches from each
// client at once against one zone and checks each round: one batch won, the
// token holds its value, its fillers exist, and every refused batch was
// refused whole with InvalidChangeBatch.
func raceChangeBatches(t *testing.T, clients []*awsr53.Client) {
	t.Helper()

	ctx := context.Background()
	zoneID := createRoutingZone(t, clients[0], raceZone)

	for round := range raceRounds {
		token := fmt.Sprintf("token-%d.%s", round, raceZone)
		changeRecordSet(t, clients[0], zoneID, r53types.ChangeActionCreate, raceRecord(token, raceOldValue))

		errs := raceRound(ctx, clients, zoneID, token, round)
		values := raceValues(t, clients[0], zoneID)

		if err := checkRaceRound(values, token, round, errs); err != nil {
			t.Fatal(err)
		}
	}
}

// raceRound sends every client's batches of one round at once and returns
// each batch's error.
func raceRound(ctx context.Context, clients []*awsr53.Client, zoneID, token string, round int) [][]error {
	errs := make([][]error, len(clients))
	start := make(chan struct{})

	var wg sync.WaitGroup

	for c, client := range clients {
		errs[c] = make([]error, raceBatches)

		for b := range raceBatches {
			wg.Go(func() {
				<-start

				changes := make([]r53types.Change, 0, raceFillers+2)
				for f := range raceFillers {
					changes = append(changes, r53types.Change{
						Action: r53types.ChangeActionCreate, ResourceRecordSet: raceRecord(raceFiller(round, c, b, f), "192.0.2.10"),
					})
				}

				changes = append(changes,
					r53types.Change{Action: r53types.ChangeActionDelete, ResourceRecordSet: raceRecord(token, raceOldValue)},
					r53types.Change{Action: r53types.ChangeActionCreate, ResourceRecordSet: raceRecord(token, raceValue(c, b))})

				_, errs[c][b] = client.ChangeResourceRecordSets(ctx, &awsr53.ChangeResourceRecordSetsInput{
					HostedZoneId: aws.String(zoneID), ChangeBatch: &r53types.ChangeBatch{Changes: changes},
				})
			})
		}
	}

	close(start)
	wg.Wait()

	return errs
}

func raceRecord(name, value string) *r53types.ResourceRecordSet {
	return &r53types.ResourceRecordSet{
		Name: aws.String(name), Type: r53types.RRTypeA, TTL: aws.Int64(60),
		ResourceRecords: []r53types.ResourceRecord{{Value: aws.String(value)}},
	}
}

func raceFiller(round, client, batch, f int) string {
	return fmt.Sprintf("r%d-c%d-b%d-f%d.%s", round, client, batch, f, raceZone)
}

func raceValue(client, batch int) string {
	return fmt.Sprintf("203.0.%d.%d", 113+client, batch+1)
}

// raceValues lists every A record of the zone as name to first value.
func raceValues(t *testing.T, client *awsr53.Client, zoneID string) map[string]string {
	t.Helper()

	values := map[string]string{}

	pager := awsr53.NewListResourceRecordSetsPaginator(client, &awsr53.ListResourceRecordSetsInput{HostedZoneId: aws.String(zoneID)})
	for pager.HasMorePages() {
		page, err := pager.NextPage(context.Background())
		if err != nil {
			t.Fatalf("ListResourceRecordSets: %v", err)
		}

		for _, rr := range page.ResourceRecordSets {
			if rr.Type == r53types.RRTypeA && len(rr.ResourceRecords) > 0 {
				values[aws.ToString(rr.Name)] = aws.ToString(rr.ResourceRecords[0].Value)
			}
		}
	}

	return values
}

// checkRaceRound checks one round's outcome is a serial one.
func checkRaceRound(values map[string]string, token string, round int, errs [][]error) error {
	var winners [][2]int

	for c := range errs {
		for b := range errs[c] {
			if errs[c][b] == nil {
				winners = append(winners, [2]int{c, b})
			}
		}
	}

	if len(winners) != 1 {
		return fmt.Errorf("round %d: %d batches applied against one token value, want 1 (lost record)", round, len(winners))
	}

	won := winners[0]
	if got, want := values[token], raceValue(won[0], won[1]); got != want {
		return fmt.Errorf("round %d: token holds %q, want the winner's %q (lost record)", round, got, want)
	}

	for c := range errs {
		for b, err := range errs[c] {
			winner := c == won[0] && b == won[1]

			for f := range raceFillers {
				if _, present := values[raceFiller(round, c, b, f)]; present != winner {
					return fmt.Errorf("round %d: batch c%d-b%d (winner %v) filler %d present %v (partial batch)", round, c, b, winner, f, present)
				}
			}

			var ae smithy.APIError
			if !winner && (!errors.As(err, &ae) || ae.ErrorCode() != "InvalidChangeBatch") {
				return fmt.Errorf("round %d: batch c%d-b%d refused with %v, want InvalidChangeBatch", round, c, b, err)
			}
		}
	}

	return nil
}
