package aws

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// Names of the query-protocol APIs a handler serves.
const (
	queryAutoScaling    = "autoscaling"
	queryCloudFormation = "cloudformation"
	queryCloudWatch     = "cloudwatch"
	queryEC2            = "ec2"
	queryElastiCache    = "elasticache"
	queryELBv2          = "elbv2"
	queryIAM            = "iam"
	queryRDS            = "rds"
	queryRedshift       = "redshift"
	querySNS            = "sns"
	querySQS            = "sqs"
	querySTS            = "sts"
)

// maxQueryFormBytes is how much of a form body the router reads to find the
// Action and Version: the limit net/http puts on a form it parses.
const maxQueryFormBytes = 10 << 20

// queuePath is the path of an SQS queue URL (/<account>/<queue>), where older
// SQS clients send query requests for that queue.
var queuePath = regexp.MustCompile(`^/\d{12}/[A-Za-z0-9_-]{1,80}(\.fifo)?/?$`)

// queryAPI is one AWS API that speaks the query protocol: an Action parameter
// in the form body or the URL query.
type queryAPI struct {
	name        string
	signingName string // service of the SigV4 credential scope
	version     string // the Version every request carries
	host        string // first label of the endpoint host, when not the signing name
	// scopeOnly marks an API whose handler tells its query requests apart from
	// its other protocols only by the credential scope, so unsigned requests
	// are not routed to it.
	scopeOnly bool
}

// queryAPIs lists the AWS query-protocol APIs, served or not, from the AWS
// service models. ELB and ELBv2 share a signing name, SES and Elastic
// Beanstalk a version; RDS, Neptune and DocumentDB share both, and the RDS
// handler serves all three.
//
//nolint:goconst // the table of AWS query APIs, one row each
func queryAPIs() []queryAPI {
	return []queryAPI{
		{name: queryAutoScaling, signingName: "autoscaling", version: "2011-01-01"},
		{name: queryCloudFormation, signingName: "cloudformation", version: "2010-05-15"},
		{name: "cloudsearch", signingName: "cloudsearch", version: "2013-01-01"},
		{name: queryCloudWatch, signingName: "monitoring", version: "2010-08-01", scopeOnly: true},
		{name: queryEC2, signingName: "ec2", version: "2016-11-15"},
		{name: queryElastiCache, signingName: "elasticache", version: "2015-02-02"},
		{name: "elasticbeanstalk", signingName: "elasticbeanstalk", version: "2010-12-01"},
		{name: queryELBv2, signingName: "elasticloadbalancing", version: "2015-12-01"},
		{name: "elb", signingName: "elasticloadbalancing", version: "2012-06-01"},
		{name: queryIAM, signingName: "iam", version: "2010-05-08"},
		{name: queryRDS, signingName: "rds", version: "2014-10-31"},
		{name: queryRedshift, signingName: "redshift", version: "2012-12-01"},
		{name: "sdb", signingName: "sdb", version: "2009-04-15"},
		{name: "ses", signingName: "ses", version: "2010-12-01", host: "email"},
		{name: querySNS, signingName: "sns", version: "2010-03-31"},
		{name: querySQS, signingName: "sqs", version: "2012-11-05"},
		{name: querySTS, signingName: "sts", version: "2011-06-15"},
	}
}

// queryRouter routes AWS query-protocol requests to the handler of the service
// they are meant for. Real AWS knows the service from the endpoint, and every
// request is signed for it, so an action name says nothing about the service:
// several services share action names, and a service answers an action it
// does not have itself.
type queryRouter struct {
	apis     []queryAPI
	handlers map[string]server.Handler // by API name; a missing API is not served
}

func newQueryRouter(handlers map[string]server.Handler) *queryRouter {
	return &queryRouter{apis: queryAPIs(), handlers: handlers}
}

// route picks the handler of a query request from, in order, the service in
// its SigV4 credential scope, its endpoint host, an SQS queue URL path, and
// its Version. A request that is not a query request, or names no service,
// is left to the declared routes. A query request for a service no handler
// serves gets the not-implemented answer. A form signed for a query service but
// without an Action still goes to that service, which rejects it.
func (q *queryRouter) route(r *http.Request) (server.Handler, bool) {
	if !queryShaped(r) {
		return nil, false
	}

	scope := requestScope(r)
	if scope != "" && !q.signs(scope) {
		return nil, false
	}

	form, ok := peekForm(r)
	if !ok || (form.Get("Action") == "" && scope == "") {
		return nil, false
	}

	api, ok := q.resolve(r, scope, form.Get("Version"))
	if !ok {
		return nil, false
	}

	h := q.handlers[api.name]
	if h != nil {
		// The query handlers dispatch on r.Form, which routing would
		// have parsed.
		_ = r.ParseForm()
	}

	return h, true
}

// resolve finds the API a query request names.
func (q *queryRouter) resolve(r *http.Request, scope, version string) (queryAPI, bool) {
	if scope != "" {
		return q.pick(version, func(a *queryAPI) bool { return a.signingName == scope })
	}

	if label := endpointLabel(r.Host); label != "" {
		if api, ok := q.pick(version, func(a *queryAPI) bool { return !a.scopeOnly && a.hostLabel() == label }); ok {
			return api, true
		}
	}

	if queuePath.MatchString(r.URL.Path) {
		return q.pick(version, func(a *queryAPI) bool { return a.name == querySQS })
	}

	if version == "" {
		return queryAPI{}, false
	}

	return q.pick(version, func(a *queryAPI) bool { return !a.scopeOnly && a.version == version })
}

// pick returns the API among those match accepts whose version is version,
// else the first one a handler serves, else the first one.
func (q *queryRouter) pick(version string, match func(*queryAPI) bool) (queryAPI, bool) {
	var found []queryAPI

	for i := range q.apis {
		if match(&q.apis[i]) {
			found = append(found, q.apis[i])
		}
	}

	if len(found) == 0 {
		return queryAPI{}, false
	}

	for _, a := range found {
		if a.version == version {
			return a, true
		}
	}

	for _, a := range found {
		if q.handlers[a.name] != nil {
			return a, true
		}
	}

	return found[0], true
}

// signs reports whether scope is the signing name of a query API.
func (q *queryRouter) signs(scope string) bool {
	for i := range q.apis {
		if q.apis[i].signingName == scope {
			return true
		}
	}

	return false
}

// hostLabel is the first label of the API's endpoint host.
func (a *queryAPI) hostLabel() string {
	if a.host != "" {
		return a.host
	}

	return a.signingName
}

// queryShaped reports whether r has the shape of a query request: an Action
// in the URL query, or a form POST, and no JSON or CBOR protocol header.
func queryShaped(r *http.Request) bool {
	if r.Header.Get("X-Amz-Target") != "" || r.Header.Get(awscbor.ProtocolHeader) != "" {
		return false
	}

	if r.URL.Query().Get("Action") != "" {
		return true
	}

	// A compressed form can only be read by the service that decompresses it.
	return r.Method == http.MethodPost && r.Header.Get("Content-Encoding") == "" &&
		strings.HasPrefix(r.Header.Get("Content-Type"), urlEncodedForm)
}

// requestScope is the service in the SigV4 credential scope of r, from the
// Authorization header or, for a presigned URL, the X-Amz-Credential query
// parameter.
func requestScope(r *http.Request) string {
	if svc := awsquery.CredentialScopeService(r.Header.Get("Authorization")); svc != "" {
		return svc
	}

	if cred := r.URL.Query().Get("X-Amz-Credential"); cred != "" {
		return awsquery.CredentialScopeService("Credential=" + cred)
	}

	return ""
}

// peekForm reads the parameters of a query request the way r.Form holds them
// (body values first) and leaves the body for the handler to read.
func peekForm(r *http.Request) (url.Values, bool) {
	form, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}

	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), urlEncodedForm) {
		return form, true
	}

	raw, err := wire.PeekBody(r, maxQueryFormBytes)
	if err != nil {
		return nil, false
	}

	body, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, false
	}

	for k, v := range form {
		body[k] = append(body[k], v...)
	}

	return body, true
}

// endpointLabel is the first label of a DNS host name, or "" for an IP
// address or a single-label name such as localhost.
func endpointLabel(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	if net.ParseIP(host) != nil {
		return ""
	}

	label, rest, ok := strings.Cut(host, ".")
	if !ok || rest == "" {
		return ""
	}

	return strings.ToLower(label)
}
