package chaos_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newChaosDNS(t *testing.T) (dnsdriver.DNS, *chaos.Engine) {
	t.Helper()

	e := chaos.New(config.RealClock{})
	t.Cleanup(e.Stop)

	return chaos.WrapDNS(cloudemu.NewAWS().Route53, e), e
}

func TestWrapDNSCreateZoneChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()

	if _, err := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "ok.test."}); err != nil {
		t.Fatalf("baseline: %v", err)
	}

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if _, err := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "fail.test."}); err == nil {
		t.Error("expected chaos error on CreateZone")
	}
}

func TestWrapDNSDeleteZoneChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "del.test."})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if err := d.DeleteZone(ctx, z.ID); err == nil {
		t.Error("expected chaos error on DeleteZone")
	}
}

func TestWrapDNSGetZoneChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "g.test."})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if _, err := d.GetZone(ctx, z.ID); err == nil {
		t.Error("expected chaos error on GetZone")
	}
}

func TestWrapDNSListZonesChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if _, err := d.ListZones(ctx, scope.Scope{}); err == nil {
		t.Error("expected chaos error on ListZones")
	}
}

func TestWrapDNSCreateRecordChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "r.test."})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	cfg := dnsdriver.RecordConfig{ZoneID: z.ID, Name: "x.r.test.", Type: "A", TTL: 300, Values: []string{"1.2.3.4"}}
	if _, err := d.CreateRecord(ctx, cfg); err == nil {
		t.Error("expected chaos error on CreateRecord")
	}
}

func TestWrapDNSDeleteRecordChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "dr.test."})
	_, _ = d.CreateRecord(ctx, dnsdriver.RecordConfig{ZoneID: z.ID, Name: "x.dr.test.", Type: "A", TTL: 300, Values: []string{"1.2.3.4"}})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if err := d.DeleteRecord(ctx, z.ID, "x.dr.test.", "A"); err == nil {
		t.Error("expected chaos error on DeleteRecord")
	}
}

func TestWrapDNSGetRecordChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "gr.test."})
	_, _ = d.CreateRecord(ctx, dnsdriver.RecordConfig{ZoneID: z.ID, Name: "x.gr.test.", Type: "A", TTL: 300, Values: []string{"1.2.3.4"}})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if _, err := d.GetRecord(ctx, z.ID, "x.gr.test.", "A"); err == nil {
		t.Error("expected chaos error on GetRecord")
	}
}

func TestWrapDNSListRecordsChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "lr.test."})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if _, err := d.ListRecords(ctx, z.ID); err == nil {
		t.Error("expected chaos error on ListRecords")
	}
}

func TestWrapDNSUpdateRecordChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "ur.test."})
	_, _ = d.CreateRecord(ctx, dnsdriver.RecordConfig{ZoneID: z.ID, Name: "x.ur.test.", Type: "A", TTL: 300, Values: []string{"1.2.3.4"}})

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	cfg := dnsdriver.RecordConfig{ZoneID: z.ID, Name: "x.ur.test.", Type: "A", TTL: 600, Values: []string{"5.6.7.8"}}
	if _, err := d.UpdateRecord(ctx, cfg); err == nil {
		t.Error("expected chaos error on UpdateRecord")
	}
}

// TestWrapDNSApplyRecordChangesChaos: a batch forwards to the wrapped
// provider, an outage fails it before anything applies, and a wrapped driver
// without batches answers Unimplemented.
func TestWrapDNSApplyRecordChangesChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ctx := context.Background()
	z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "batch.test."})
	b, ok := d.(dnsdriver.RecordChangeBatcher)

	if !ok {
		t.Fatal("the wrapped Route 53 does not apply batches")
	}

	rec := dnsdriver.RecordConfig{Name: "a.batch.test.", Type: "A", TTL: 60, Values: []string{"192.0.2.1"}}
	if err := b.ApplyRecordChanges(ctx, z.ID, []dnsdriver.RecordChange{{Action: dnsdriver.RecordCreate, Record: rec}}); err != nil {
		t.Fatalf("baseline: %v", err)
	}

	e.Apply(chaos.ServiceOutage("dns", time.Hour))

	if err := b.ApplyRecordChanges(ctx, z.ID, []dnsdriver.RecordChange{{Action: dnsdriver.RecordDelete, Record: rec}}); err == nil {
		t.Error("expected chaos error on ApplyRecordChanges")
	}

	plain, ok := chaos.WrapDNS(plainDNS{cloudemu.NewAWS().Route53}, e).(dnsdriver.RecordChangeBatcher)
	if !ok {
		t.Fatal("the chaos wrapper does not offer batches")
	}

	if err := plain.ApplyRecordChanges(ctx, z.ID, nil); cerrors.GetCode(err) != cerrors.Unimplemented {
		t.Errorf("batch on a driver without batches = %v, want Unimplemented", err)
	}
}

// TestWrapDNSApplyRecordChangesUpsertChaos: an UPSERT counts as an update when
// its record set exists when its turn comes, in the zone or by an earlier
// change of the batch, and a routing sibling is another record set.
func TestWrapDNSApplyRecordChangesUpsertChaos(t *testing.T) {
	const del, create, upsert = dnsdriver.RecordDelete, dnsdriver.RecordCreate, dnsdriver.RecordUpsert

	rec := func(name, setID string) dnsdriver.RecordConfig {
		return dnsdriver.RecordConfig{Name: name, Type: "A", TTL: 60, Values: []string{"192.0.2.1"}, SetID: setID}
	}
	old, fresh := rec("old.up.test.", ""), rec("new.up.test.", "")

	tests := []struct {
		name    string
		changes []dnsdriver.RecordChange
		faulted bool
	}{
		{"existing record set in another case", []dnsdriver.RecordChange{{Action: upsert, Record: rec("OLD.up.test.", "")}}, true},
		{"created earlier in the batch", []dnsdriver.RecordChange{{Action: create, Record: fresh}, {Action: upsert, Record: fresh}}, true},
		{"new record set", []dnsdriver.RecordChange{{Action: upsert, Record: fresh}}, false},
		{"deleted earlier in the batch", []dnsdriver.RecordChange{{Action: del, Record: old}, {Action: upsert, Record: old}}, false},
		{"routing sibling", []dnsdriver.RecordChange{{Action: upsert, Record: rec("old.up.test.", "blue")}}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, e := newChaosDNS(t)
			ctx := context.Background()
			z, _ := d.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "up.test."})
			b := d.(dnsdriver.RecordChangeBatcher)

			if err := b.ApplyRecordChanges(ctx, z.ID, []dnsdriver.RecordChange{{Action: create, Record: old}}); err != nil {
				t.Fatalf("baseline: %v", err)
			}

			boom := errors.New("boom")
			e.Apply(chaos.ProbabilisticFailure("dns", "UpdateRecord", boom, 1, time.Hour))

			if err := b.ApplyRecordChanges(ctx, z.ID, tc.changes); errors.Is(err, boom) != tc.faulted {
				t.Errorf("ApplyRecordChanges = %v, want the UpdateRecord fault: %v", err, tc.faulted)
			}
		})
	}
}

// TestSDKUpsertObservesUpdateRecordChaos: a fault on dns/UpdateRecord reaches a
// real Route 53 client that UPSERTs an existing record set, and the record set
// keeps its values.
func TestSDKUpsertObservesUpdateRecordChaos(t *testing.T) {
	d, e := newChaosDNS(t)
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Route53: d}))
	t.Cleanup(ts.Close)

	client := route53.New(route53.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL), RetryMaxAttempts: 1,
		Credentials: credentials.NewStaticCredentialsProvider("t", "t", ""),
	})
	ctx := context.Background()

	zone, err := client.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
		Name: aws.String("up.test."), CallerReference: aws.String("ref"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.GetChange(ctx, &route53.GetChangeInput{Id: zone.ChangeInfo.Id}); err != nil {
		t.Fatalf("GetChange: %v", err)
	}

	upsert := func(ip string) error {
		_, err := client.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
			HostedZoneId: zone.HostedZone.Id,
			ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{{
				Action: r53types.ChangeActionUpsert,
				ResourceRecordSet: &r53types.ResourceRecordSet{
					Name: aws.String("www.up.test."), Type: r53types.RRTypeA, TTL: aws.Int64(60),
					ResourceRecords: []r53types.ResourceRecord{{Value: aws.String(ip)}},
				},
			}}},
		})

		return err
	}

	e.Apply(chaos.ProbabilisticFailure("dns", "UpdateRecord", errors.New("boom"), 1, time.Hour))

	if err := upsert("192.0.2.1"); err != nil {
		t.Fatalf("UPSERT of a new record set: %v", err)
	}

	if err := upsert("192.0.2.2"); err == nil {
		t.Error("UPSERT of an existing record set succeeded with a certain dns/UpdateRecord fault; want the fault")
	}

	sets, err := client.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{
		HostedZoneId: zone.HostedZone.Id, StartRecordName: aws.String("www.up.test."), StartRecordType: r53types.RRTypeA,
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := aws.ToString(sets.ResourceRecordSets[0].ResourceRecords[0].Value); got != "192.0.2.1" {
		t.Errorf("record value after the faulted UPSERT = %s, want 192.0.2.1", got)
	}
}

// plainDNS hides every method beyond the DNS driver.
type plainDNS struct{ dnsdriver.DNS }
