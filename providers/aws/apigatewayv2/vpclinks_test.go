package apigatewayv2_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	testSubnet = "subnet-0123456789abcdef0"
	testSG     = "sg-0123456789abcdef0"
)

func newVpcLink(t *testing.T, m *apigatewayv2.Mock) *driver.VpcLink {
	t.Helper()

	l, err := m.CreateVpcLink(ctx(), &driver.CreateVpcLinkInput{
		Name: "vl", SubnetIDs: []string{testSubnet}, SecurityGroupIDs: []string{testSG}, Tags: map[string]string{"a": "b"},
	})
	if err != nil {
		t.Fatalf("CreateVpcLink: %v", err)
	}

	return l
}

func TestVpcLinkLifecycle(t *testing.T) {
	m := newMock(t)
	l := newVpcLink(t, m)

	if l.VpcLinkStatus != driver.VpcLinkAvailable || l.VpcLinkVersion != "V2" || len(l.VpcLinkID) != 10 {
		t.Fatalf("unexpected link: %+v", l)
	}

	name := "renamed"

	up, err := m.UpdateVpcLink(ctx(), l.VpcLinkID, &driver.UpdateVpcLinkInput{Name: &name})
	if err != nil || up.Name != name {
		t.Fatalf("UpdateVpcLink: %v %+v", err, up)
	}

	list, next, err := m.GetVpcLinks(ctx(), nil)
	if err != nil || len(list) != 1 || next != "" {
		t.Fatalf("GetVpcLinks: %v %v %q", err, list, next)
	}

	if err := m.DeleteVpcLink(ctx(), l.VpcLinkID); err != nil {
		t.Fatalf("DeleteVpcLink: %v", err)
	}

	if _, err := m.GetVpcLink(ctx(), l.VpcLinkID); !cerrors.IsNotFound(err) {
		t.Fatalf("GetVpcLink after delete = %v, want NotFound", err)
	}

	if err := m.DeleteVpcLink(ctx(), l.VpcLinkID); !cerrors.IsNotFound(err) {
		t.Fatalf("second delete = %v, want NotFound", err)
	}
}

func TestVpcLinkValidation(t *testing.T) {
	m := newMock(t)

	tests := map[string]driver.CreateVpcLinkInput{
		"no name":       {SubnetIDs: []string{testSubnet}},
		"no subnets":    {Name: "x"},
		"bad subnet":    {Name: "x", SubnetIDs: []string{"vpc-123"}},
		"bad sg":        {Name: "x", SubnetIDs: []string{testSubnet}, SecurityGroupIDs: []string{"subnet-0123456789abcdef0"}},
		"duplicate sg":  {Name: "x", SubnetIDs: []string{testSubnet}, SecurityGroupIDs: []string{testSG, testSG}},
		"duplicate sub": {Name: "x", SubnetIDs: []string{testSubnet, testSubnet}},
		"reserved tag":  {Name: "x", SubnetIDs: []string{testSubnet}, Tags: map[string]string{"aws:x": "y"}},
		"overlong name": {Name: string(make([]byte, 129)), SubnetIDs: []string{testSubnet}},
	}

	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := m.CreateVpcLink(ctx(), &in); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("CreateVpcLink = %v, want InvalidArgument", err)
			}
		})
	}

	empty := ""
	l := newVpcLink(t, m)

	if _, err := m.UpdateVpcLink(ctx(), l.VpcLinkID, &driver.UpdateVpcLinkInput{Name: &empty}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("empty rename = %v, want InvalidArgument", err)
	}

	if _, err := m.UpdateVpcLink(ctx(), "nope", &driver.UpdateVpcLinkInput{}); !cerrors.IsNotFound(err) {
		t.Fatalf("update unknown = %v, want NotFound", err)
	}
}

func TestVpcLinkAsyncSettle(t *testing.T) {
	clock := config.NewFakeClock(time.Unix(1700000000, 0))
	m := apigatewayv2.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle(), config.WithRegion("us-east-1")))
	l := newVpcLink(t, m)

	if l.VpcLinkStatus != driver.VpcLinkPending {
		t.Fatalf("status = %s, want PENDING", l.VpcLinkStatus)
	}

	clock.Advance(3 * time.Second)

	got, _ := m.GetVpcLink(ctx(), l.VpcLinkID)
	if got.VpcLinkStatus != driver.VpcLinkAvailable {
		t.Fatalf("after settle = %s, want AVAILABLE", got.VpcLinkStatus)
	}

	if err := m.DeleteVpcLink(ctx(), l.VpcLinkID); err != nil {
		t.Fatal(err)
	}

	got, err := m.GetVpcLink(ctx(), l.VpcLinkID)
	if err != nil || got.VpcLinkStatus != driver.VpcLinkDeleting {
		t.Fatalf("during delete = %v %+v, want DELETING", err, got)
	}

	clock.Advance(3 * time.Second)

	if _, err := m.GetVpcLink(ctx(), l.VpcLinkID); !cerrors.IsNotFound(err) {
		t.Fatalf("after delete settle = %v, want NotFound", err)
	}
}

func TestIntegrationVpcLinkConnection(t *testing.T) {
	m := newMock(t)
	api := createHTTPAPI(t, m)
	l := newVpcLink(t, m)

	base := driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationHTTPProxy, IntegrationURI: "arn:aws:elasticloadbalancing:x", IntegrationMethod: "ANY",
		ConnectionType: driver.ConnectionVpcLink, ConnectionID: l.VpcLinkID,
		TLSConfig: &driver.TLSConfig{ServerNameToVerify: "example.com"},
	}

	ig, err := m.CreateIntegration(ctx(), api.APIID, &base)
	if err != nil || ig.ConnectionID != l.VpcLinkID || ig.TLSConfig.ServerNameToVerify != "example.com" {
		t.Fatalf("CreateIntegration: %v %+v", err, ig)
	}

	bad := base
	bad.ConnectionID = ""

	if _, err := m.CreateIntegration(ctx(), api.APIID, &bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("VPC_LINK without id = %v, want InvalidArgument", err)
	}

	bad.ConnectionID = "missing"

	if _, err := m.CreateIntegration(ctx(), api.APIID, &bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("unknown VPC link = %v, want InvalidArgument", err)
	}

	bad = base
	bad.ConnectionType = driver.ConnectionInternet

	if _, err := m.CreateIntegration(ctx(), api.APIID, &bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("INTERNET with id = %v, want InvalidArgument", err)
	}

	empty := ""
	if _, err := m.UpdateIntegration(ctx(), api.APIID, ig.IntegrationID, &driver.UpdateIntegrationInput{ConnectionID: &empty}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("clearing the id = %v, want InvalidArgument", err)
	}

	// Deleting a link an integration still uses is allowed; the integration keeps its id.
	if err := m.DeleteVpcLink(ctx(), l.VpcLinkID); err != nil {
		t.Fatalf("DeleteVpcLink: %v", err)
	}

	got, _ := m.GetIntegration(ctx(), api.APIID, ig.IntegrationID)
	if got.ConnectionID != l.VpcLinkID {
		t.Fatalf("connection id = %q after link delete", got.ConnectionID)
	}
}

func TestVpcLinkTags(t *testing.T) {
	m := newMock(t)
	l := newVpcLink(t, m)
	arn := "arn:aws:apigateway:us-east-1::/vpclinks/" + l.VpcLinkID

	if err := m.TagResource(ctx(), arn, map[string]string{"c": "d"}); err != nil {
		t.Fatal(err)
	}

	if err := m.UntagResource(ctx(), arn, []string{"a"}); err != nil {
		t.Fatal(err)
	}

	tags, err := m.GetTags(ctx(), arn)
	if err != nil || len(tags) != 1 || tags["c"] != "d" {
		t.Fatalf("tags = %v %v", tags, err)
	}

	got, _ := m.GetVpcLink(ctx(), l.VpcLinkID)
	if got.Tags["c"] != "d" {
		t.Fatalf("link tags = %v", got.Tags)
	}

	if _, err := m.GetTags(ctx(), "arn:aws:apigateway:us-east-1::/vpclinks/missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing link tags = %v", err)
	}
}
