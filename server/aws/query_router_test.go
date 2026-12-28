package aws

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
)

// queryHandlerTypes is the handler each AWS query-protocol signing name
// reaches, written down here independently of the handlers' routes.
func queryHandlerTypes() map[string]string {
	return map[string]string{
		"autoscaling":          "*ec2.Handler",
		"cloudformation":       "*cloudformation.Handler",
		"ec2":                  "*ec2.Handler",
		"elasticache":          "*elasticache.Handler",
		"elasticloadbalancing": "*elbv2.Handler",
		"iam":                  "*iam.Handler",
		"monitoring":           "*cloudwatch.Handler",
		"rds":                  "*rds.Handler",
		"redshift":             "*redshift.Handler",
		"sns":                  "*sns.Handler",
		"sqs":                  "*sqs.Handler",
		"sts":                  "*sts.Handler",
	}
}

// queryVersions is the Version of each signing name's served query API.
func queryVersions() map[string]string {
	return map[string]string{
		"autoscaling": "2011-01-01", "cloudformation": "2010-05-15", "ec2": "2016-11-15",
		"elasticache": "2015-02-02", "elasticloadbalancing": "2015-12-01", "iam": "2010-05-08",
		"rds": "2014-10-31", "redshift": "2012-12-01", "sns": "2010-03-31", "sqs": "2012-11-05",
		"sts": "2011-06-15",
	}
}

// queryActions are actions of several query services, the generic ones they
// share, and one no service has.
func queryActions() []string {
	return []string{
		"CreateQueue", "CreateTopic", "CreateUser", "GetCallerIdentity", "RunInstances", "CreateAutoScalingGroup",
		"CreateLoadBalancer", "CreateStack", "CreateDBInstance", "CreateCluster", "CreateCacheCluster",
		"PutMetricData", "DescribeTags", "ListTagsForResource", "AddTagsToResource", "DescribeEvents",
		"CreateSnapshot", "DeleteUser", "FrobnicateThings",
	}
}

func newQueryServer() *server.Server { return NewFromProvider(cloudemu.NewAWS()) }

// winner is the type of the handler srv routes r to.
func winner(srv *server.Server, r *http.Request) string {
	_, _, h := srv.Resolve(r)

	return fmt.Sprintf("%T", h)
}

// queryPost is a query-protocol form POST to path with Action action, plus
// Version when set, signed (in shape; auth is off) for scope when set.
func queryPost(path, scope, action, version string) *http.Request {
	form := url.Values{"Action": {action}}
	if version != "" {
		form.Set("Version", version)
	}

	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")

	if scope != "" {
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20260101/us-east-1/"+scope+
			"/aws4_request, SignedHeaders=host;x-amz-date, Signature=0000")
	}

	return r
}

// TestGuardAWSQueryRoutesByService: an AWS query request reaches the handler
// of the service its SigV4 credential scope names, whatever its Action, and
// an unsigned one the handler of the API its Version names. A scope or
// Version of a query API no handler serves gets the not-implemented answer.
func TestGuardAWSQueryRoutesByService(t *testing.T) {
	srv := newQueryServer()

	for scope, want := range queryHandlerTypes() {
		for _, action := range queryActions() {
			if got := winner(srv, queryPost("/", scope, action, "")); got != want {
				t.Errorf("signed for %s, Action %s: handler %s, want %s", scope, action, got, want)
			}

			if got := winner(srv, queryPost("/", scope, action, queryVersions()[scope])); got != want {
				t.Errorf("signed for %s with its Version, Action %s: handler %s, want %s", scope, action, got, want)
			}
		}
	}

	for scope, version := range queryVersions() {
		want := queryHandlerTypes()[scope]

		for _, action := range queryActions() {
			if got := winner(srv, queryPost("/", "", action, version)); got != want {
				t.Errorf("unsigned, Version %s, Action %s: handler %s, want %s", version, action, got, want)
			}
		}
	}

	unserved := []struct{ scope, version string }{
		{"ses", ""}, {"sdb", ""}, {"elasticbeanstalk", ""}, {"cloudsearch", ""},
		{"elasticloadbalancing", "2012-06-01"}, {"", "2010-12-01"}, {"", "2009-04-15"},
	}

	for _, u := range unserved {
		if got := winner(srv, queryPost("/", u.scope, "CreateQueue", u.version)); got != servetest.NoHandler {
			t.Errorf("scope %q, Version %q (no handler serves it): handler %s, want none", u.scope, u.version, got)
		}
	}
}

// TestQueryRouterUnknownActionAnswersAsService: an action a query service does
// not have, signed for it, gets that service's InvalidAction, not EC2's.
func TestQueryRouterUnknownActionAnswersAsService(t *testing.T) {
	srv := newQueryServer()

	cases := map[string]string{
		"sqs": "<ErrorResponse xmlns=\"http://queue.amazonaws.com/doc/2012-11-05/\">",
		"sns": "unknown SNS action", "iam": "unknown IAM action", "sts": "unknown STS action",
		"elasticloadbalancing": "unknown ELBv2 action", "cloudformation": "unknown CloudFormation action",
		"rds": "unknown RDS action", "redshift": "unknown Redshift action", "elasticache": "unknown ElastiCache action",
	}

	for scope, want := range cases {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, queryPost("/", scope, "FrobnicateThings", ""))

		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "InvalidAction") ||
			!strings.Contains(rec.Body.String(), want) {
			t.Errorf("signed for %s: status %d, body %s; want 400 InvalidAction with %q", scope, rec.Code, rec.Body, want)
		}
	}
}

// TestQueryRouterFallbacks covers an unsigned request routed by its endpoint
// host or its SQS queue URL path, a presigned URL, a GET, and requests the
// router leaves to the declared routes.
func TestQueryRouterFallbacks(t *testing.T) {
	srv := newQueryServer()

	hosted := queryPost("/", "", "ListQueues", "")
	hosted.Host = "sqs.us-east-1.amazonaws.com"

	legacyHost := queryPost("/", "", "GetCallerIdentity", "")
	legacyHost.Host = "sts.amazonaws.com:443"

	presigned := httptest.NewRequest(http.MethodGet,
		"/?Action=GetCallerIdentity&Version=2011-06-15&X-Amz-Credential=AKID%2F20260101%2Fus-east-1%2Fsts%2Faws4_request", nil)

	get := httptest.NewRequest(http.MethodGet, "/?Action=ListUsers&Version=2010-05-08", nil)

	cases := []struct {
		name string
		r    *http.Request
		want string
	}{
		{"endpoint host", hosted, "*sqs.Handler"},
		{"endpoint host with port", legacyHost, "*sts.Handler"},
		{"queue URL path", queryPost("/000000000000/my-queue.fifo", "", "SendMessage", ""), "*sqs.Handler"},
		{"presigned URL scope", presigned, "*sts.Handler"},
		{"GET with Action in the URL", get, "*iam.Handler"},
		// No service named: the action-based routes decide.
		{"unsigned without Version", queryPost("/", "", "CreateUser", ""), "*iam.Handler"},
		{"unsigned unknown action", queryPost("/", "", "FrobnicateThings", ""), servetest.NoHandler},
	}

	for _, tc := range cases {
		if got := winner(srv, tc.r); got != tc.want {
			t.Errorf("%s: handler %s, want %s", tc.name, got, tc.want)
		}
	}
}

// TestQueryRouterLeavesOtherBodiesUnread: a form that is no query call goes to
// the REST service it is meant for, with its body whole.
func TestQueryRouterLeavesOtherBodiesUnread(t *testing.T) {
	srv := newQueryServer()

	cases := map[string]struct {
		r    *http.Request
		want string
	}{
		"signed for a REST service": {queryPost("/2015-03-31/functions", "lambda", "CreateQueue", ""), "*lambda.Handler"},
		"naming no service": {
			queryPost("/restapis/abc/prod/_user_request_/hook", "", "Frob", ""), "*apigateway.DataPlane",
		},
	}

	for name, tc := range cases {
		routed, _, h := srv.Resolve(tc.r)
		if got := fmt.Sprintf("%T", h); got != tc.want {
			t.Errorf("%s: routed to %s, want %s", name, got, tc.want)
		}

		if body, err := io.ReadAll(routed.Body); err != nil || !strings.Contains(string(body), "Action=") {
			t.Errorf("%s: body after routing = %q, %v; want it whole", name, body, err)
		}
	}
}
