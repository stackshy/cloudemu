package elbv2

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	elbprov "github.com/stackshy/cloudemu/v2/providers/aws/elbv2"
)

// TestRefusalsAndDefaults pins the answers to requests ELBv2 refuses and the
// values it fills in.
func TestRefusalsAndDefaults(t *testing.T) {
	const golden = "testdata/refusals.golden"

	h := New(elbprov.New(config.NewOptions()))
	id := regexp.MustCompile(`[-/][0-9a-f]{16}\b|-[0-9]+\.us|<(CreatedTime|RequestId)>[^<]*`)

	var out strings.Builder

	for _, form := range []string{
		"Action=CreateLoadBalancer&Name=a&Subnets.member.1=subnet-1",
		"Action=CreateLoadBalancer&Name=n&Type=network&Scheme=internal&Subnets.member.1=subnet-1",
		"Action=CreateLoadBalancer&Subnets.member.1=subnet-1",
		"Action=DescribeLoadBalancers&Names.member.1=a",
		"Action=DescribeLoadBalancers&Names.member.1=gone&Names.member.2=a",
		"Action=DescribeLoadBalancers&Names.member.1=gone&Names.member.2=lost",
		"Action=DescribeLoadBalancers&Names.member.1=a&LoadBalancerArns.member.1=arn:gone",
		"Action=CreateTargetGroup&Name=t&Protocol=HTTP&Port=80&VpcId=vpc-1",
		"Action=CreateTargetGroup&Name=l&TargetType=lambda",
		"Action=DescribeTargetGroups&Names.member.1=t",
		"Action=DescribeTargetGroups&Names.member.1=gone",
		"Action=AddTrustStoreRevocations&TrustStoreArn=arn:gone",
		"Action=AddTrustStoreRevocations&TrustStoreArn=arn:gone&RevocationContents.member.1.RevocationType=PEM",
		"Action=AddTrustStoreRevocations&TrustStoreArn=arn:gone&RevocationContents.member.1.RevocationType=CRL",
		"Action=AddTrustStoreRevocations&TrustStoreArn=arn:gone&RevocationContents.member.1.S3Bucket=b",
		"Action=RemoveTrustStoreRevocations&TrustStoreArn=arn:gone",
		"Action=RemoveTrustStoreRevocations&TrustStoreArn=arn:gone&RevocationIds.member.1=x",
		"Action=RemoveTrustStoreRevocations&TrustStoreArn=arn:gone&RevocationIds.member.1=1",
		"Action=DescribeTrustStoreRevocations&TrustStoreArn=arn:gone",
	} {
		values, err := url.ParseQuery(form)
		if err != nil {
			t.Fatal(err)
		}

		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(values.Encode()+"&Version=2015-12-01"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		fmt.Fprintf(&out, "%s\n%d %s\n\n", form, w.Code, strings.TrimSpace(id.ReplaceAllString(w.Body.String(), "")))
	}

	if *updateErrorsGolden {
		if err := os.WriteFile(golden, []byte(out.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if out.String() != string(want) {
		t.Errorf("the answers differ from %s, got:\n%s", golden, out.String())
	}
}
