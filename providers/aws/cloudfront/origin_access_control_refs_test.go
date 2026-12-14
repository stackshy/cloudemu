package cloudfront_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func TestOriginAccessControlSigningValues(t *testing.T) {
	m := newMock()

	cases := []struct {
		name, protocol, behavior, origin string
		ok                               bool
	}{
		{"sigv4a", driver.SigningProtocolSigV4A, driver.SigningBehaviorAlways, driver.OriginTypeS3, true},
		{"amz-auth", driver.SigningProtocolSigV4, driver.SigningBehaviorAlwaysAmz, driver.OriginTypeLambda, true},
		{"bad-protocol", "sigv5", driver.SigningBehaviorAlways, driver.OriginTypeS3, false},
		{"bad-behavior", driver.SigningProtocolSigV4, "sometimes", driver.OriginTypeS3, false},
		{"bad-origin", driver.SigningProtocolSigV4, driver.SigningBehaviorNever, "ec2", false},
	}

	for _, tc := range cases {
		_, err := m.CreateOriginAccessControl(context.Background(), &driver.OriginAccessControlConfig{
			Name: tc.name, SigningProtocol: tc.protocol, SigningBehavior: tc.behavior, OriginType: tc.origin,
		})
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, driver.ErrInvalidArgument)) {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func oacOriginConfig(refElem string) []byte {
	return []byte(strings.Replace(sampleConfig, "</S3OriginConfig>", "</S3OriginConfig>"+refElem, 1))
}

func TestDistributionRejectsUnknownOriginAccessControl(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	unknown := oacOriginConfig("<OriginAccessControlId>ENOPE000000000</OriginAccessControlId>")

	_, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", Enabled: true, ConfigXML: unknown})
	if !errors.Is(err, driver.ErrInvalidOriginAccessControl) {
		t.Fatalf("create with unknown OAC = %v, want ErrInvalidOriginAccessControl", err)
	}

	dist := createSample(t, m, "ref-2", true)

	_, err = m.UpdateDistribution(ctx, &driver.UpdateDistributionInput{
		ID: dist.ID, IfMatch: dist.ETag, CallerReference: "ref-2", Enabled: true, ConfigXML: unknown,
	})
	if !errors.Is(err, driver.ErrInvalidOriginAccessControl) {
		t.Fatalf("update with unknown OAC = %v, want ErrInvalidOriginAccessControl", err)
	}
}

func TestOriginAccessControlReferenceParsing(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	mk := func(name string) *driver.OriginAccessControl {
		oac, err := m.CreateOriginAccessControl(ctx, &driver.OriginAccessControlConfig{
			Name: name, SigningProtocol: driver.SigningProtocolSigV4,
			SigningBehavior: driver.SigningBehaviorAlways, OriginType: driver.OriginTypeS3,
		})
		if err != nil {
			t.Fatalf("CreateOriginAccessControl: %v", err)
		}

		return oac
	}

	commented := mk("commented")

	// An id inside an XML comment is not a reference.
	if _, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{
		CallerReference: "ref-c",
		ConfigXML:       oacOriginConfig("<!-- <OriginAccessControlId>" + commented.ID + "</OriginAccessControlId> -->"),
	}); err != nil {
		t.Fatalf("CreateDistribution with commented id: %v", err)
	}

	if err := m.DeleteOriginAccessControl(ctx, commented.ID, commented.ETag); err != nil {
		t.Fatalf("delete with only a commented reference = %v, want success", err)
	}

	padded := mk("padded")

	// Whitespace around the id still counts as a reference.
	if _, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{
		CallerReference: "ref-w",
		ConfigXML:       oacOriginConfig("<OriginAccessControlId>\n  " + padded.ID + " \n</OriginAccessControlId>"),
	}); err != nil {
		t.Fatalf("CreateDistribution with padded id: %v", err)
	}

	if err := m.DeleteOriginAccessControl(ctx, padded.ID, padded.ETag); !errors.Is(err, driver.ErrOriginAccessControlInUse) {
		t.Fatalf("delete with padded reference = %v, want ErrOriginAccessControlInUse", err)
	}
}
