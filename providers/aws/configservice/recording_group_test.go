package configservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

func setGroup(t *testing.T, m *Mock, g *driver.RecordingGroup) {
	t.Helper()

	if err := m.PutConfigurationRecorder(context.Background(), recorderWith(g)); err != nil {
		t.Fatal(err)
	}
}

func recorderWith(g *driver.RecordingGroup) driver.ConfigurationRecorder {
	return driver.ConfigurationRecorder{Name: "default", RoleARN: "arn:aws:iam::123456789012:role/config", RecordingGroup: g}
}

func listed(t *testing.T, m *Mock, typ string, f driver.DiscoveredFilter) []driver.ResourceKey {
	t.Helper()

	keys, _, err := m.ListDiscoveredResources(context.Background(), typ, nil, driver.Page{Filter: &driver.Filter{Discovered: f}})
	if err != nil {
		t.Fatal(err)
	}

	return keys
}

func onlyBuckets() *driver.RecordingGroup {
	return &driver.RecordingGroup{ResourceTypes: []string{typeBucket}}
}

func everything() *driver.RecordingGroup { return &driver.RecordingGroup{AllSupported: true} }

func TestNarrowedGroupStillSeesDeletions(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-gone", nil, "0.0.0.0/0"))
	a.set(securityGroup("sg-kept", nil, "0.0.0.0/0"))
	startRecorder(t, m, "")

	if err := m.PutConfigRule(ctx, managed("ssh", "INCOMING_SSH_DISABLED", "")); err != nil {
		t.Fatal(err)
	}

	custom := driver.ConfigurationItem{ResourceType: "My::Own::Thing", ResourceID: "x", Configuration: "{}"}
	if err := m.PutResourceConfig(ctx, custom); err != nil {
		t.Fatal(err)
	}

	// Seen by nobody before the group changes: it still belongs to the old group.
	a.set(securityGroup("sg-late", nil))
	setGroup(t, m, onlyBuckets())

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{}); len(got) != 3 {
		t.Fatalf("items recorded before the change must stay: %v", got)
	}

	if got := ruleCompliance(t, m, "ssh"); got != driver.ComplianceInsufficientData {
		t.Fatalf("a type that is not recorded is still evaluated: %s", got)
	}

	a.remove(typeSecurityGroup, "sg-gone")
	a.set(securityGroup("sg-new", nil))

	for _, k := range listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{}) {
		if k.ResourceID == "sg-gone" || k.ResourceID == "sg-new" {
			t.Errorf("%s is listed", k.ResourceID)
		}
	}

	past, _, err := m.GetResourceConfigHistory(ctx, typeSecurityGroup, "sg-gone", driver.Page{})
	if err != nil || len(past) != 2 || past[0].ConfigurationState != driver.ItemStatusDeletedNotRecorded {
		t.Fatalf("history of the deleted group: %+v %v", past, err)
	}

	if err := m.PutConfigRule(ctx, managed("ssh2", "INCOMING_SSH_DISABLED", "")); err != nil {
		t.Fatal(err)
	}

	if got := ruleCompliance(t, m, "ssh2"); got != driver.ComplianceInsufficientData {
		t.Fatalf("a rule added later: %s", got)
	}

	if len(listed(t, m, "My::Own::Thing", driver.DiscoveredFilter{})) != 1 {
		t.Fatal("a resource put by the caller was removed")
	}

	// Widening records the new resource and evaluates the unchanged one again.
	setGroup(t, m, everything())

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{}); len(got) != 3 {
		t.Fatalf("after widening: %v", got)
	}

	if got := ruleCompliance(t, m, "ssh"); got != driver.ComplianceNonCompliant {
		t.Fatalf("after widening: %s", got)
	}
}

func TestWideningReevaluatesUnchangedResources(t *testing.T) {
	m, a, _ := newAccount(t)

	a.set(securityGroup("sg-1", nil, "0.0.0.0/0"))
	startRecorder(t, m, "")

	if err := m.PutConfigRule(context.Background(), managed("ssh", "INCOMING_SSH_DISABLED", "")); err != nil {
		t.Fatal(err)
	}

	setGroup(t, m, onlyBuckets())
	setGroup(t, m, everything())

	if got := ruleCompliance(t, m, "ssh"); got != driver.ComplianceNonCompliant {
		t.Fatalf("compliance %s", got)
	}
}

func TestNarrowingWhileStopped(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	a.set(securityGroup("sg-1", nil))
	startRecorder(t, m, "")

	if err := m.StopConfigurationRecorder(ctx, "default"); err != nil {
		t.Fatal(err)
	}

	setGroup(t, m, onlyBuckets())
	a.remove(typeSecurityGroup, "sg-1")

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{}); len(got) != 1 {
		t.Fatalf("a stopped recorder noticed a deletion: %v", got)
	}

	if err := m.StartConfigurationRecorder(ctx, "default"); err != nil {
		t.Fatal(err)
	}

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{}); len(got) != 0 {
		t.Fatalf("still listed after the restart: %v", got)
	}
}

func TestRecordingGroupValidation(t *testing.T) {
	buckets := []string{typeBucket}

	valid := map[string]*driver.RecordingGroup{
		"none":               nil,
		"all":                everything(),
		"all, explicit":      {AllSupported: true, IncludeGlobalResourceTypes: true, RecordingStrategy: strategyAll},
		"all, empty lists":   {AllSupported: true, ResourceTypes: []string{}, ExclusionByResources: []string{}},
		"list":               onlyBuckets(),
		"list, explicit":     {ResourceTypes: buckets, RecordingStrategy: strategyInclusion},
		"exclusion":          {ExclusionByResources: buckets, RecordingStrategy: strategyExclusion},
		"exclusion, global":  {ExclusionByResources: buckets, RecordingStrategy: strategyExclusion, IncludeGlobalResourceTypes: true},
		"exclusion override": {ExclusionByResources: buckets, RecordingStrategy: strategyExclusion, ResourceTypes: buckets},
	}

	for name, g := range valid {
		if err := newMock(t).PutConfigurationRecorder(context.Background(), recorderWith(g)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	invalid := map[string]*driver.RecordingGroup{
		"empty":                     {},
		"unknown strategy":          {ResourceTypes: buckets, RecordingStrategy: "BOGUS"},
		"all with a list":           {AllSupported: true, ResourceTypes: buckets},
		"all with exclusions":       {AllSupported: true, ExclusionByResources: buckets},
		"all, exclusion strategy":   {AllSupported: true, RecordingStrategy: strategyExclusion},
		"all, exclusion both":       {AllSupported: true, RecordingStrategy: strategyExclusion, ExclusionByResources: buckets},
		"all, inclusion strategy":   {AllSupported: true, RecordingStrategy: strategyInclusion},
		"strategy all without all":  {RecordingStrategy: strategyAll},
		"exclusions, inclusion":     {ExclusionByResources: buckets, RecordingStrategy: strategyInclusion},
		"exclusions, no strategy":   {ExclusionByResources: buckets},
		"inclusion without a list":  {RecordingStrategy: strategyInclusion},
		"list with global resource": {ResourceTypes: buckets, IncludeGlobalResourceTypes: true},
	}

	for name, g := range invalid {
		m := newMock(t)
		if got := apiException(t, m.PutConfigurationRecorder(context.Background(), recorderWith(g))); got != driver.ExInvalidRecordingGroup {
			t.Errorf("%s: %s", name, got)
		}

		if m.recorders.Len() != 0 {
			t.Errorf("%s: the recorder was stored", name)
		}
	}
}

func TestRestoreRepairsInvalidGroup(t *testing.T) {
	groups := map[string]*driver.RecordingGroup{
		"unknown strategy":           {RecordingStrategy: "BOGUS"},
		"unknown strategy with list": {RecordingStrategy: "BOGUS", ResourceTypes: []string{typeSecurityGroup}},
		"empty":                      {},
		"all with a list":            {AllSupported: true, RecordingStrategy: strategyAll, ResourceTypes: []string{typeBucket}},
	}

	for name, g := range groups {
		t.Run(name, func(t *testing.T) {
			m, a, _ := newAccount(t)
			a.set(securityGroup("sg-1", nil))
			startRecorder(t, m, "")

			rd, _ := m.recorders.Get("default")
			rec := copyRecorder(&rd.rec)
			rec.RecordingGroup = g

			data, err := json.Marshal(configSnapshot{
				Recorders: map[string]*recorderSnapshot{"default": {Rec: rec}},
			})
			if err != nil {
				t.Fatal(err)
			}

			n, b, _ := newAccount(t)
			b.items = a.items

			if err := n.Restore(context.Background(), snapshot.Segment{State: data}); err != nil {
				t.Fatal(err)
			}

			if got := listed(t, n, typeSecurityGroup, driver.DiscoveredFilter{}); len(got) != 1 {
				t.Fatalf("the restored recorder records nothing: %v", got)
			}
		})
	}
}

func TestAssociateResourceTypesFollowsTheStrategy(t *testing.T) {
	ctx := context.Background()
	groups := map[string]*driver.RecordingGroup{
		"inclusion": onlyBuckets(),
		"exclusion": {RecordingStrategy: strategyExclusion, ExclusionByResources: []string{typeSecurityGroup}},
	}

	for name, g := range groups {
		t.Run(name, func(t *testing.T) {
			m, a, _ := newAccount(t)
			a.set(securityGroup("sg-1", nil))
			startRecorder(t, m, "")
			setGroup(t, m, g)

			recs, _ := m.DescribeConfigurationRecorders(ctx, nil)

			for _, record := range []bool{true, false} {
				change := m.DisassociateResourceTypes
				if record {
					change = m.AssociateResourceTypes
				}

				rec, err := change(ctx, recs[0].Arn, []string{typeSecurityGroup})
				if err != nil {
					t.Fatal(err)
				}

				if got := groupRecords(rec.RecordingGroup, typeSecurityGroup); got != record {
					t.Errorf("records the type: %v, want %v (%+v)", got, record, rec.RecordingGroup)
				}

				if !groupRecords(rec.RecordingGroup, typeBucket) {
					t.Errorf("the other type is lost: %+v", rec.RecordingGroup)
				}
			}
		})
	}

	m := newMock(t)
	putRecorder(t, m, "default")

	recs, _ := m.DescribeConfigurationRecorders(ctx, nil)

	_, err := m.AssociateResourceTypes(ctx, recs[0].Arn, []string{typeBucket})
	if got := apiException(t, err); got != driver.ExValidation {
		t.Fatalf("recorder of all types: %s", got)
	}

	if after, _ := m.DescribeConfigurationRecorders(ctx, nil); !after[0].RecordingGroup.AllSupported {
		t.Fatalf("the group changed: %+v", after[0].RecordingGroup)
	}
}

func TestListDiscoveredResourcesFilters(t *testing.T) {
	m, a, clock := newAccount(t)
	ctx := context.Background()

	for _, id := range []string{"a", "b"} {
		sg := securityGroup("sg-"+id, nil)
		sg.ResourceName = "name-" + id
		a.set(sg)
	}

	startRecorder(t, m, "")
	clock.Advance(time.Hour)
	a.remove(typeSecurityGroup, "sg-a")

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{}); len(got) != 1 || !got[0].DeletionTime.IsZero() {
		t.Fatalf("default: %+v", got)
	}

	got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{IncludeDeleted: true})
	if len(got) != 2 || got[0].ResourceID != "sg-a" || !got[0].DeletionTime.Equal(clock.Now()) || !got[1].DeletionTime.IsZero() {
		t.Fatalf("with deleted: %+v", got)
	}

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{ResourceName: "name-b"}); len(got) != 1 {
		t.Fatalf("by name: %+v", got)
	}

	if got := listed(t, m, typeBucket, driver.DiscoveredFilter{IncludeDeleted: true}); len(got) != 0 {
		t.Fatalf("other type: %+v", got)
	}

	// A resource that came back is listed once, as existing.
	a.set(securityGroup("sg-a", nil))

	if got := listed(t, m, typeSecurityGroup, driver.DiscoveredFilter{IncludeDeleted: true}); len(got) != 2 || !got[0].DeletionTime.IsZero() {
		t.Fatalf("after it came back: %+v", got)
	}

	_, _, err := m.ListDiscoveredResources(ctx, typeSecurityGroup, []string{"sg-a"}, driver.Page{
		Filter: &driver.Filter{Discovered: driver.DiscoveredFilter{ResourceName: "name-a"}},
	})
	if ex := apiException(t, err); ex != driver.ExValidation {
		t.Fatalf("ids and name: %s", ex)
	}
}

func TestDeliveryChannelBucketMustExist(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newAccount(t)
	putRecorder(t, m, "default")

	err := m.PutDeliveryChannel(ctx, driver.DeliveryChannel{Name: "default", S3BucketName: "missing"})
	if got := apiException(t, err); got != driver.ExNoSuchBucket || m.channels.Len() != 0 {
		t.Fatalf("missing bucket: %s", got)
	}

	// Without S3 behind it any name is accepted.
	alone := newMock(t)
	putRecorder(t, alone, "default")

	if err := alone.PutDeliveryChannel(ctx, driver.DeliveryChannel{Name: "default", S3BucketName: "missing"}); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotFailureUsesS3Codes(t *testing.T) {
	m, a, _ := newAccount(t)
	ctx := context.Background()

	startRecorder(t, m, "")

	for want, err := range map[string]error{
		"NoSuchBucket": cerrors.New(cerrors.NotFound, "bucket gone"), "AccessDenied": cerrors.New(cerrors.PermissionDenied, "no"),
	} {
		a.putErr = err

		if _, err := m.DeliverConfigSnapshot(ctx, "default"); err != nil {
			t.Fatal(err)
		}

		st, _ := m.DescribeDeliveryChannelStatus(ctx, nil)
		if d := st[0].SnapshotDelivery; d.LastErrorCode != want || strings.Contains(d.LastErrorMessage, ":") {
			t.Errorf("delivery: %+v, want %s", d, want)
		}
	}
}

func TestPackStatusOfUnknownPackIsEmpty(t *testing.T) {
	got, _, err := newMock(t).DescribeConformancePackStatus(context.Background(), []string{"gone"}, driver.Page{})
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}
