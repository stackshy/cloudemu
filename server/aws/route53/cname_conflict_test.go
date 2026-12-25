package route53_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53 "github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
)

// TestSDKCNAMEBesideAnotherTypeRejected: a CNAME beside an A of the same name
// is InvalidChangeBatch with nothing applied, in either order. One batch may
// swap the A for the CNAME.
func TestSDKCNAMEBesideAnotherTypeRejected(t *testing.T) {
	client := newRoute53Client(t)
	ctx := context.Background()
	zoneID := createRoutingZone(t, client, "cname.com.")

	set := func(rtype r53types.RRType, value string) *r53types.ResourceRecordSet {
		return &r53types.ResourceRecordSet{
			Name: aws.String("a.cname.com."), Type: rtype, TTL: aws.Int64(60),
			ResourceRecords: []r53types.ResourceRecord{{Value: aws.String(value)}},
		}
	}
	a, cname := set(r53types.RRTypeA, "192.0.2.1"), set(r53types.RRTypeCname, "b.cname.com.")

	send := func(changes ...r53types.Change) error {
		_, err := client.ChangeResourceRecordSets(ctx, &awsr53.ChangeResourceRecordSetsInput{
			HostedZoneId: aws.String(zoneID), ChangeBatch: &r53types.ChangeBatch{Changes: changes},
		})

		return err
	}

	// Each step leaves one record set at the name and then tries the other type.
	for _, step := range []struct{ old, now *r53types.ResourceRecordSet }{{nil, a}, {a, cname}} {
		batch := []r53types.Change{{Action: r53types.ChangeActionCreate, ResourceRecordSet: step.now}}
		other := cname

		if step.old != nil {
			batch = append([]r53types.Change{{Action: r53types.ChangeActionDelete, ResourceRecordSet: step.old}}, batch...)
			other = step.old
		}

		if err := send(batch...); err != nil {
			t.Fatalf("create %s: %v", step.now.Type, err)
		}

		var invalid *r53types.InvalidChangeBatch
		if err := send(r53types.Change{Action: r53types.ChangeActionCreate, ResourceRecordSet: other}); !errors.As(err, &invalid) {
			t.Errorf("create %s beside %s = %v, want InvalidChangeBatch", other.Type, step.now.Type, err)
		}

		out, err := client.ListResourceRecordSets(ctx, &awsr53.ListResourceRecordSetsInput{
			HostedZoneId: aws.String(zoneID), StartRecordName: aws.String("a.cname.com."),
		})
		if err != nil {
			t.Fatalf("ListResourceRecordSets: %v", err)
		}

		if len(out.ResourceRecordSets) != 1 || out.ResourceRecordSets[0].Type != step.now.Type {
			t.Errorf("record sets at the name = %+v, want only the %s", out.ResourceRecordSets, step.now.Type)
		}
	}
}
