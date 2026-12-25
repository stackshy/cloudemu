package appsync_test

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/acm"
	"github.com/stackshy/cloudemu/v2/providers/aws/appsync"
	acmdriver "github.com/stackshy/cloudemu/v2/services/acm/driver"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const testCertARN = "arn:aws:acm:us-east-1:123456789012:certificate/abc"

func newDomain(t *testing.T, m *appsync.Mock, name string) *driver.DomainName {
	t.Helper()

	d, err := m.CreateDomainName(context.Background(), &driver.DomainNameInput{DomainName: name, CertificateArn: testCertARN, Description: "d"})
	if err != nil {
		t.Fatalf("create domain: %v", err)
	}

	return d
}

func TestDomainNameLifecycle(t *testing.T) {
	ctx := context.Background()
	m := appsync.New(config.NewOptions())
	d := newDomain(t, m, "api.example.com")

	if d.DomainNameArn != "arn:aws:appsync:us-east-1:123456789012:domainnames/api.example.com" {
		t.Errorf("arn = %s", d.DomainNameArn)
	}

	if !regexp.MustCompile(`^d[0-9a-f]{13}\.cloudfront\.net$`).MatchString(d.AppsyncDomainName) || d.HostedZoneID != "Z2FDTNDATAQYW2" {
		t.Errorf("computed fields: %+v", d)
	}

	if _, err := m.CreateDomainName(ctx, &driver.DomainNameInput{DomainName: "api.example.com", CertificateArn: testCertARN}); exceptionOf(err) != driver.ExBadRequest {
		t.Errorf("duplicate: %v", err)
	}

	u, err := m.UpdateDomainName(ctx, &driver.DomainNameInput{DomainName: "api.example.com", Description: "new", CertificateArn: "ignored"})
	if err != nil || u.Description != "new" || u.CertificateArn != testCertARN || u.AppsyncDomainName != d.AppsyncDomainName {
		t.Errorf("update: %+v %v", u, err)
	}

	if _, err = m.GetDomainName(ctx, "nope.example.com"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("get missing: %v", err)
	}

	if err = m.DeleteDomainName(ctx, "api.example.com"); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteDomainName(ctx, "api.example.com"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("delete missing: %v", err)
	}
}

func TestDomainNameValidation(t *testing.T) {
	m := appsync.New(config.NewOptions())

	for name, in := range map[string]driver.DomainNameInput{
		"empty name":     {CertificateArn: testCertARN},
		"uppercase name": {DomainName: "API.example.com", CertificateArn: testCertARN},
		"no cert":        {DomainName: "a.example.com"},
		"bad cert":       {DomainName: "a.example.com", CertificateArn: "nope"},
		"non us-east-1":  {DomainName: "a.example.com", CertificateArn: "arn:aws:acm:eu-west-1:123456789012:certificate/abc"},
		"long desc":      {DomainName: "a.example.com", CertificateArn: testCertARN, Description: string(make([]byte, 256))},
	} {
		in := in
		if _, err := m.CreateDomainName(context.Background(), &in); exceptionOf(err) != driver.ExBadRequest {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestDomainNameChecksACM(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()
	certs := acm.New(opts)
	m := appsync.New(opts)
	m.SetCertificateResolver(certs)

	if _, err := m.CreateDomainName(ctx, &driver.DomainNameInput{DomainName: "a.example.com", CertificateArn: testCertARN}); exceptionOf(err) != driver.ExBadRequest {
		t.Errorf("unknown cert: %v", err)
	}

	arn, err := certs.RequestCertificate(ctx, acmdriver.RequestCertificateInput{DomainName: "a.example.com"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = m.CreateDomainName(ctx, &driver.DomainNameInput{DomainName: "a.example.com", CertificateArn: arn}); err != nil {
		t.Errorf("issued cert: %v", err)
	}
}

func TestDomainNameListPaging(t *testing.T) {
	ctx := context.Background()
	m := appsync.New(config.NewOptions())

	for _, n := range []string{"c.example.com", "a.example.com", "b.example.com"} {
		newDomain(t, m, n)
	}

	p1, next, err := m.ListDomainNames(ctx, driver.Page{MaxResults: 2})
	if err != nil || len(p1) != 2 || next == "" || p1[0].DomainName != "a.example.com" {
		t.Fatalf("page1: %v %q %v", p1, next, err)
	}

	p2, next, err := m.ListDomainNames(ctx, driver.Page{NextToken: next, MaxResults: 2})
	if err != nil || len(p2) != 1 || next != "" || p2[0].DomainName != "c.example.com" {
		t.Fatalf("page2: %v %q %v", p2, next, err)
	}

	if _, _, err = m.ListDomainNames(ctx, driver.Page{MaxResults: 26}); exceptionOf(err) != driver.ExBadRequest {
		t.Errorf("maxResults 26: %v", err)
	}
}

func TestDomainAssociation(t *testing.T) {
	ctx := context.Background()
	m := appsync.New(config.NewOptions())
	api := createAPI(t, m, "a")
	api2 := createAPI(t, m, "b")
	newDomain(t, m, "api.example.com")

	if _, err := m.GetAPIAssociation(ctx, "api.example.com"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("get unassociated: %v", err)
	}

	if err := m.DisassociateAPI(ctx, "api.example.com"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("disassociate unassociated: %v", err)
	}

	if _, err := m.AssociateAPI(ctx, "missing.example.com", api.APIID); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("unknown domain: %v", err)
	}

	if _, err := m.AssociateAPI(ctx, "api.example.com", "nope"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("unknown api: %v", err)
	}

	a, err := m.AssociateAPI(ctx, "api.example.com", api.APIID)
	if err != nil || a.APIID != api.APIID || a.AssociationStatus != driver.AssociationSuccess {
		t.Fatalf("associate: %+v %v", a, err)
	}

	if err = m.DeleteDomainName(ctx, "api.example.com"); exceptionOf(err) != driver.ExBadRequest {
		t.Errorf("delete associated: %v", err)
	}

	if a, err = m.AssociateAPI(ctx, "api.example.com", api2.APIID); err != nil || a.APIID != api2.APIID {
		t.Errorf("re-associate replaces: %+v %v", a, err)
	}

	if err = m.DisassociateAPI(ctx, "api.example.com"); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteDomainName(ctx, "api.example.com"); err != nil {
		t.Errorf("delete after disassociate: %v", err)
	}
}

func TestDomainAssociationRejectsPrivateAPI(t *testing.T) {
	ctx := context.Background()
	m := appsync.New(config.NewOptions())
	newDomain(t, m, "api.example.com")

	priv, err := m.CreateGraphqlAPI(ctx, &driver.CreateGraphqlAPIInput{Name: "p", AuthenticationType: driver.AuthAPIKey, Visibility: driver.VisibilityPrivate})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = m.AssociateAPI(ctx, "api.example.com", priv.APIID); exceptionOf(err) != driver.ExBadRequest {
		t.Errorf("private api: %v", err)
	}
}

func TestDomainAssociationDroppedWithAPI(t *testing.T) {
	ctx := context.Background()
	m := appsync.New(config.NewOptions())
	api := createAPI(t, m, "a")
	newDomain(t, m, "api.example.com")

	if _, err := m.AssociateAPI(ctx, "api.example.com", api.APIID); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteGraphqlAPI(ctx, api.APIID); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetAPIAssociation(ctx, "api.example.com"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("association of deleted api: %v", err)
	}
}

func TestDomainAssociationAsyncSettle(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	m := appsync.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	api := createAPI(t, m, "a")
	newDomain(t, m, "api.example.com")

	a, err := m.AssociateAPI(ctx, "api.example.com", api.APIID)
	if err != nil || a.AssociationStatus != driver.AssociationProcessing {
		t.Fatalf("associate: %+v %v", a, err)
	}

	clock.Advance(time.Minute)

	if a, err = m.GetAPIAssociation(ctx, "api.example.com"); err != nil || a.AssociationStatus != driver.AssociationSuccess {
		t.Errorf("settled: %+v %v", a, err)
	}
}

func TestDomainTagsAndSnapshot(t *testing.T) {
	ctx := context.Background()
	m := appsync.New(config.NewOptions())
	api := createAPI(t, m, "a")

	d, err := m.CreateDomainName(ctx, &driver.DomainNameInput{
		DomainName: "api.example.com", CertificateArn: testCertARN, Tags: map[string]string{"a": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err = m.TagResource(ctx, d.DomainNameArn, map[string]string{"b": "2"}); err != nil {
		t.Fatal(err)
	}

	if err = m.UntagResource(ctx, d.DomainNameArn, []string{"a"}); err != nil {
		t.Fatal(err)
	}

	tags, err := m.ListTagsForResource(ctx, d.DomainNameArn)
	if err != nil || len(tags) != 1 || tags["b"] != "2" {
		t.Errorf("tags: %v %v", tags, err)
	}

	if _, err = m.ListTagsForResource(ctx, "arn:aws:appsync:us-east-1:123456789012:domainnames/none.example.com"); exceptionOf(err) != driver.ExNotFound {
		t.Errorf("tags on missing domain: %v", err)
	}

	if _, err = m.AssociateAPI(ctx, "api.example.com", api.APIID); err != nil {
		t.Fatal(err)
	}

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	m2 := appsync.New(config.NewOptions())
	if err = m2.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	got, err := m2.GetDomainName(ctx, "api.example.com")
	if err != nil || got.AppsyncDomainName != d.AppsyncDomainName || got.Tags["b"] != "2" {
		t.Errorf("restored domain: %+v %v", got, err)
	}
}
