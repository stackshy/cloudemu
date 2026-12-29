package elbv2_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
)

// rawQuery posts a form-encoded ELBv2 query request and returns the status and body.
func (e *trustEnv) rawQuery(t *testing.T, form url.Values) (int, string) {
	t.Helper()

	form.Set("Version", "2015-12-01")

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.url, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential=t/20260101/us-east-1/elasticloadbalancing/aws4_request, SignedHeaders=host, Signature=x")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body)
}

func TestSDKMutualAuthenticationNetworkLoadBalancer(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client
	tsARN := env.createStore(t, "nlb-mtls")

	nlb, err := c.CreateLoadBalancer(ctx, &awselbv2.CreateLoadBalancerInput{
		Name: aws.String("mtls-nlb"), Type: elbv2types.LoadBalancerTypeEnumNetwork, Subnets: []string{"subnet-1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	tg, err := c.CreateTargetGroup(ctx, &awselbv2.CreateTargetGroupInput{
		Name: aws.String("mtls-tcp"), Protocol: elbv2types.ProtocolEnumTcp, Port: aws.Int32(443), VpcId: aws.String("vpc-1"),
	})
	if err != nil {
		t.Fatal(err)
	}

	listener := func(proto elbv2types.ProtocolEnum, port int32, ma *elbv2types.MutualAuthenticationAttributes) (*awselbv2.CreateListenerOutput, error) {
		in := &awselbv2.CreateListenerInput{
			LoadBalancerArn: nlb.LoadBalancers[0].LoadBalancerArn, Protocol: proto, Port: aws.Int32(port),
			DefaultActions: []elbv2types.Action{{
				Type: elbv2types.ActionTypeEnumForward, TargetGroupArn: tg.TargetGroups[0].TargetGroupArn,
			}},
			MutualAuthentication: ma,
		}
		if proto == elbv2types.ProtocolEnumTls {
			in.Certificates = []elbv2types.Certificate{{CertificateArn: aws.String("arn:aws:acm:us-east-1:123456789012:certificate/x")}}
		}

		return c.CreateListener(ctx, in)
	}

	out, err := listener(elbv2types.ProtocolEnumTls, 443,
		&elbv2types.MutualAuthenticationAttributes{Mode: aws.String("verify"), TrustStoreArn: aws.String(tsARN)})
	if err != nil {
		t.Fatalf("TLS verify listener: %v", err)
	}

	if ma := out.Listeners[0].MutualAuthentication; aws.ToString(ma.Mode) != "verify" || aws.ToString(ma.TrustStoreArn) != tsARN {
		t.Fatalf("mutual auth = %+v", ma)
	}

	if _, err = listener(elbv2types.ProtocolEnumTls, 8443,
		&elbv2types.MutualAuthenticationAttributes{Mode: aws.String("passthrough")}); apiCode(err) != "ValidationError" {
		t.Fatalf("NLB passthrough: %v", err)
	}

	if _, err = listener(elbv2types.ProtocolEnumTcp, 80,
		&elbv2types.MutualAuthenticationAttributes{Mode: aws.String("verify"), TrustStoreArn: aws.String(tsARN)}); apiCode(err) != "ValidationError" {
		t.Fatalf("NLB TCP verify: %v", err)
	}
}

func TestSDKTrustStoreDuplicateTagKeys(t *testing.T) {
	env := newTrustEnv(t)

	_, err := env.client.CreateTrustStore(context.Background(), &awselbv2.CreateTrustStoreInput{
		Name: aws.String("dup"), CaCertificatesBundleS3Bucket: aws.String("pki"), CaCertificatesBundleS3Key: aws.String("ca.pem"),
		Tags: []elbv2types.Tag{{Key: aws.String("k"), Value: aws.String("a")}, {Key: aws.String("k"), Value: aws.String("b")}},
	})
	if apiCode(err) != "DuplicateTagKeys" {
		t.Fatalf("duplicate tag keys: %v", err)
	}
}

func TestRevocationIDValidation(t *testing.T) {
	env := newTrustEnv(t)
	arn := env.createStore(t, "ids")

	tests := []struct {
		name string
		form url.Values
	}{
		{"remove non-numeric", url.Values{"Action": {"RemoveTrustStoreRevocations"}, "TrustStoreArn": {arn}, "RevocationIds.member.1": {"abc"}}},
		{"remove none", url.Values{"Action": {"RemoveTrustStoreRevocations"}, "TrustStoreArn": {arn}}},
		{"describe non-numeric", url.Values{"Action": {"DescribeTrustStoreRevocations"}, "TrustStoreArn": {arn}, "RevocationIds.member.1": {"x"}}},
		{"content non-numeric", url.Values{"Action": {"GetTrustStoreRevocationContent"}, "TrustStoreArn": {arn}, "RevocationId": {"abc"}}},
		{"content missing", url.Values{"Action": {"GetTrustStoreRevocationContent"}, "TrustStoreArn": {arn}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, body := env.rawQuery(t, tc.form)
			if code != http.StatusBadRequest || !strings.Contains(body, "ValidationError") {
				t.Fatalf("%d %s", code, body)
			}
		})
	}
}

func TestSDKTrustStoreRevocationPaging(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client
	arn := env.createStore(t, "page")

	for i := 0; i < 3; i++ {
		if _, err := c.AddTrustStoreRevocations(ctx, &awselbv2.AddTrustStoreRevocationsInput{
			TrustStoreArn:      aws.String(arn),
			RevocationContents: []elbv2types.RevocationContent{{S3Bucket: aws.String("pki"), S3Key: aws.String("dir/my crl.pem")}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	var ids []int64

	p := awselbv2.NewDescribeTrustStoreRevocationsPaginator(c, &awselbv2.DescribeTrustStoreRevocationsInput{
		TrustStoreArn: aws.String(arn), PageSize: aws.Int32(2),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for _, r := range page.TrustStoreRevocations {
			ids = append(ids, aws.ToInt64(r.RevocationId))
		}
	}

	if len(ids) != 3 || ids[0] != 1 || ids[2] != 3 {
		t.Fatalf("paged ids = %v", ids)
	}

	if code, body := env.rawQuery(t, url.Values{
		"Action": {"DescribeTrustStoreRevocations"}, "TrustStoreArn": {arn}, "Marker": {"!!"},
	}); code != http.StatusBadRequest || !strings.Contains(body, "ValidationError") {
		t.Fatalf("bad marker: %d %s", code, body)
	}

	if code, body := env.rawQuery(t, url.Values{
		"Action": {"DescribeTrustStoreRevocations"}, "TrustStoreArn": {arn}, "PageSize": {"0"},
	}); code != http.StatusBadRequest || !strings.Contains(body, "ValidationError") {
		t.Fatalf("bad page size: %d %s", code, body)
	}
}
