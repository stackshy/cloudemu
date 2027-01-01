package aws_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// listAnswer holds the names and the tokens of the four lists, whose fields have
// different names.
type listAnswer struct {
	Users         []string `xml:"ListUsersResult>Users>member>UserName"`
	Truncated     bool     `xml:"ListUsersResult>IsTruncated"`
	Marker        string   `xml:"ListUsersResult>Marker"`
	LoadBalancers []string `xml:"DescribeLoadBalancersResult>LoadBalancers>member>LoadBalancerName"`
	NextMarker    string   `xml:"DescribeLoadBalancersResult>NextMarker"`

	QueueUrls              []string
	NextToken              string
	ResourceTagMappingList []struct{ ResourceARN string }
	PaginationToken        string
}

// names returns the last part of each listed name, and whether more follow.
func (a *listAnswer) names() (names []string, more bool) {
	all := slices.Concat(a.Users, a.LoadBalancers, a.QueueUrls)
	for _, r := range a.ResourceTagMappingList {
		all = append(all, r.ResourceARN)
	}

	for _, n := range all {
		names = append(names, n[strings.LastIndexAny(n, "/:")+1:])
	}

	return names, a.Truncated || a.Marker+a.NextMarker+a.NextToken+a.PaginationToken != ""
}

// TestHugePageSizeWithAToken: a page size near the largest int together with a
// token answers the rest of the list instead of dropping the connection.
func TestHugePageSizeWithAToken(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ctx := context.Background()

	for _, name := range []string{"one", "two"} {
		if _, err := cloud.ELB.CreateLoadBalancer(ctx, lbdriver.LBConfig{Name: name}); err != nil {
			t.Fatal(err)
		}

		if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: name}); err != nil {
			t.Fatal(err)
		}

		if _, err := cloud.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: name}); err != nil {
			t.Fatal(err)
		}
	}

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	huge := strconv.Itoa(math.MaxInt)
	second := base64.StdEncoding.EncodeToString([]byte("1"))

	for name, req := range map[string]struct{ service, target, body string }{
		"iam ListUsers": {service: "iam", body: url.Values{
			"Action": {"ListUsers"}, "Version": {"2010-05-08"}, "MaxItems": {huge}, "Marker": {second},
		}.Encode()},
		"elbv2 DescribeLoadBalancers": {service: "elasticloadbalancing", body: url.Values{
			"Action": {"DescribeLoadBalancers"}, "Version": {"2015-12-01"}, "PageSize": {huge}, "Marker": {second},
		}.Encode()},
		"sqs ListQueues": {
			service: "sqs", target: "AmazonSQS.ListQueues", body: `{"MaxResults":` + huge + `,"NextToken":"1"}`,
		},
		"tagging GetResources": {
			service: "tagging", target: "ResourceGroupsTaggingAPI_20170126.GetResources",
			body: `{"ResourcesPerPage":` + huge + `,"ResourceTypeFilters":["sqs"],"PaginationToken":"` + second + `"}`,
		},
	} {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/", strings.NewReader(req.body))
		if err != nil {
			t.Fatal(err)
		}

		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test/20270101/us-east-1/"+req.service+
			"/aws4_request, SignedHeaders=host, Signature=0")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		if req.target != "" {
			r.Header.Set("Content-Type", "application/x-amz-json-1.0")
			r.Header.Set("X-Amz-Target", req.target)
		}

		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}

		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d %s %v", name, resp.StatusCode, body, err)
			continue
		}

		// The token skips the first of the two; the second is left.
		var out listAnswer
		if req.target == "" {
			err = xml.Unmarshal(body, &out)
		} else {
			err = json.Unmarshal(body, &out)
		}

		if names, more := out.names(); err != nil || !slices.Equal(names, []string{"two"}) || more {
			t.Errorf("%s = %s, %v; want only two and no next page", name, body, err)
		}
	}
}
