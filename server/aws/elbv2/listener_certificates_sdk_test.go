package elbv2_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/smithy-go"
)

const defaultCertARN = "arn:aws:acm:us-east-1:123456789012:certificate/default"

func certARN(n int) string {
	return fmt.Sprintf("arn:aws:acm:us-east-1:123456789012:certificate/extra-%d", n)
}

func certs(arns ...string) []elbtypes.Certificate {
	out := make([]elbtypes.Certificate, 0, len(arns))
	for _, a := range arns {
		out = append(out, elbtypes.Certificate{CertificateArn: aws.String(a)})
	}

	return out
}

func newHTTPSListener(t *testing.T, client *elb.Client, name string) string {
	t.Helper()

	lbARN := createTestLBForListener(t, client, name)

	out, err := client.CreateListener(context.Background(), &elb.CreateListenerInput{
		LoadBalancerArn: aws.String(lbARN),
		Protocol:        elbtypes.ProtocolEnumHttps,
		Port:            aws.Int32(443),
		Certificates:    certs(defaultCertARN),
		DefaultActions: []elbtypes.Action{{
			Type:                elbtypes.ActionTypeEnumFixedResponse,
			FixedResponseConfig: &elbtypes.FixedResponseActionConfig{StatusCode: aws.String("200")},
		}},
	})
	if err != nil {
		t.Fatalf("CreateListener: %v", err)
	}

	return aws.ToString(out.Listeners[0].ListenerArn)
}

func requireAPIErrorCode(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func describeCerts(t *testing.T, client *elb.Client, arn string) []elbtypes.Certificate {
	t.Helper()

	out, err := client.DescribeListenerCertificates(context.Background(), &elb.DescribeListenerCertificatesInput{
		ListenerArn: aws.String(arn),
	})
	if err != nil {
		t.Fatalf("DescribeListenerCertificates: %v", err)
	}

	return out.Certificates
}

func TestSDKListenerCertificatesAddDescribeRemove(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	li := newHTTPSListener(t, client, "cert-alb")

	added, err := client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(certARN(1), certARN(2)),
	})
	if err != nil {
		t.Fatalf("AddListenerCertificates: %v", err)
	}

	if len(added.Certificates) != 2 {
		t.Fatalf("add returned %d certs, want 2", len(added.Certificates))
	}

	// Re-adding an existing certificate succeeds without a duplicate.
	if _, err = client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(certARN(1)),
	}); err != nil {
		t.Fatalf("idempotent re-add: %v", err)
	}

	got := describeCerts(t, client, li)
	if len(got) != 3 {
		t.Fatalf("describe returned %d certs, want default + 2: %v", len(got), got)
	}

	if aws.ToString(got[0].CertificateArn) != defaultCertARN || !aws.ToBool(got[0].IsDefault) {
		t.Fatalf("first cert = %+v, want default", got[0])
	}

	for _, c := range got[1:] {
		if aws.ToBool(c.IsDefault) {
			t.Fatalf("list entry %s flagged default", aws.ToString(c.CertificateArn))
		}
	}

	if _, err = client.RemoveListenerCertificates(ctx, &elb.RemoveListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(certARN(1)),
	}); err != nil {
		t.Fatalf("RemoveListenerCertificates: %v", err)
	}

	got = describeCerts(t, client, li)
	if len(got) != 2 || aws.ToString(got[1].CertificateArn) != certARN(2) {
		t.Fatalf("after remove = %v, want default + extra-2", got)
	}
}

func TestSDKListenerCertificatesPagination(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	li := newHTTPSListener(t, client, "cert-page-alb")

	if _, err := client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(certARN(1), certARN(2), certARN(3)),
	}); err != nil {
		t.Fatalf("add: %v", err)
	}

	var (
		total  int
		marker *string
		pages  int
	)

	for {
		out, err := client.DescribeListenerCertificates(ctx, &elb.DescribeListenerCertificatesInput{
			ListenerArn: aws.String(li), PageSize: aws.Int32(3), Marker: marker,
		})
		if err != nil {
			t.Fatalf("describe page: %v", err)
		}

		total += len(out.Certificates)
		pages++

		if out.NextMarker == nil {
			break
		}

		marker = out.NextMarker
	}

	if total != 4 || pages != 2 {
		t.Fatalf("paged %d certs over %d pages, want 4 over 2", total, pages)
	}
}

func TestSDKListenerCertificatesRemoveDefaultNotPermitted(t *testing.T) {
	client := newSDKClient(t)
	li := newHTTPSListener(t, client, "cert-default-alb")

	_, err := client.RemoveListenerCertificates(context.Background(), &elb.RemoveListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(defaultCertARN),
	})
	requireAPIErrorCode(t, err, "OperationNotPermitted")

	if got := describeCerts(t, client, li); len(got) != 1 {
		t.Fatalf("default cert disturbed: %v", got)
	}
}

func TestSDKListenerCertificatesUnknownListener(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	bogus := aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/x/y/z")

	_, err := client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: bogus, Certificates: certs(certARN(1)),
	})
	requireAPIErrorCode(t, err, "ListenerNotFound")

	_, err = client.RemoveListenerCertificates(ctx, &elb.RemoveListenerCertificatesInput{
		ListenerArn: bogus, Certificates: certs(certARN(1)),
	})
	requireAPIErrorCode(t, err, "ListenerNotFound")

	_, err = client.DescribeListenerCertificates(ctx, &elb.DescribeListenerCertificatesInput{ListenerArn: bogus})
	requireAPIErrorCode(t, err, "ListenerNotFound")
}

func TestSDKListenerCertificatesQuota(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	li := newHTTPSListener(t, client, "cert-quota-alb")

	all := make([]string, 0, 25)
	for i := range 25 {
		all = append(all, certARN(i))
	}

	if _, err := client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(all...),
	}); err != nil {
		t.Fatalf("adding 25 certs: %v", err)
	}

	_, err := client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(certARN(100)),
	})
	requireAPIErrorCode(t, err, "TooManyCertificates")

	if got := describeCerts(t, client, li); len(got) != 26 {
		t.Fatalf("after rejected add got %d certs, want default + 25", len(got))
	}
}

func TestSDKListenerCertificatesModifyAndDescribeListeners(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	li := newHTTPSListener(t, client, "cert-modify-alb")

	if _, err := client.AddListenerCertificates(ctx, &elb.AddListenerCertificatesInput{
		ListenerArn: aws.String(li), Certificates: certs(certARN(1)),
	}); err != nil {
		t.Fatalf("add: %v", err)
	}

	newDefault := "arn:aws:acm:us-east-1:123456789012:certificate/new-default"

	if _, err := client.ModifyListener(ctx, &elb.ModifyListenerInput{
		ListenerArn: aws.String(li), Certificates: certs(newDefault),
	}); err != nil {
		t.Fatalf("ModifyListener: %v", err)
	}

	got := describeCerts(t, client, li)
	if len(got) != 2 || aws.ToString(got[0].CertificateArn) != newDefault || aws.ToString(got[1].CertificateArn) != certARN(1) {
		t.Fatalf("after ModifyListener = %v, want new default + extra-1", got)
	}

	desc, err := client.DescribeListeners(ctx, &elb.DescribeListenersInput{ListenerArns: []string{li}})
	if err != nil {
		t.Fatalf("DescribeListeners: %v", err)
	}

	lc := desc.Listeners[0].Certificates
	if len(lc) != 1 || aws.ToString(lc[0].CertificateArn) != newDefault {
		t.Fatalf("DescribeListeners certs = %v, want only the default", lc)
	}
}
