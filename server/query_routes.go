package server

import (
	"net/http"
	"slices"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// QueryAPI is one AWS API that speaks the query protocol: an Action parameter
// in a form body or the URL query.
type QueryAPI struct {
	// SigningName is the service of the SigV4 credential scope and the first
	// label of the endpoint host.
	SigningName string
	// Version is the API version every client sends.
	Version string
	// OtherVersions are the versions of APIs that share SigningName and that
	// this handler does not serve. Their calls are not claimed.
	OtherVersions []string
}

// QueryRoutes declares the calls of an AWS query API. Real AWS knows the
// service from the endpoint and every call is signed for it, so an action
// name, which several services may share, does not decide: a signed call goes
// to the service it is signed for, whatever its action, and an unsigned one to
// the service its host or its Version names. A call that names no service at
// all is claimed when actions, which may be nil, accepts its action.
//
// The routes read the parameters the query normalizer parsed. They do not
// claim a form that did not parse.
func QueryRoutes(api QueryAPI, actions func(action string) bool) []Route {
	mine := func(r *http.Request) bool { return !slices.Contains(api.OtherVersions, formValue(r, paramVersion)) }

	return []Route{
		{Service: api.SigningName, Match: Match{SigningName: api.SigningName}, Owns: func(r *http.Request) bool {
			return isQueryCall(r) && mine(r)
		}},
		{Service: api.SigningName, Match: Match{QueryVersion: api.Version}, Owns: IsUnsignedQuery},
		{Service: api.SigningName, Match: Match{Hosts: []string{api.SigningName + ".*"}}, Owns: func(r *http.Request) bool {
			return IsUnsignedQuery(r) && mine(r)
		}},
		{Service: api.SigningName, Owns: func(r *http.Request) bool {
			return actions != nil && IsUnsignedQuery(r) && !isQueryVersion(formValue(r, paramVersion)) &&
				actions(formValue(r, paramAction))
		}},
	}
}

// Parameters every AWS query call has.
const (
	paramAction  = "Action"
	paramVersion = "Version"
)

// IsUnsignedQuery reports whether r is an AWS query call that names an action
// and is signed for no service.
func IsUnsignedQuery(r *http.Request) bool {
	return isQueryCall(r) && formValue(r, paramAction) != "" && sigv4.Service(r) == ""
}

// isQueryCall reports whether r has the shape of an AWS query call: a parsed
// form post, or an Action in the URL query, and no JSON or CBOR protocol
// header.
func isQueryCall(r *http.Request) bool {
	if r.Header.Get("X-Amz-Target") != "" || r.Header.Get("Smithy-Protocol") != "" {
		return false
	}

	if awsquery.IsFormPost(r) {
		return r.Form != nil
	}

	return r.URL.Query().Get(paramAction) != ""
}

// isQueryVersion reports whether v is the version of an AWS query API, served
// or not, from the AWS service models.
func isQueryVersion(v string) bool {
	switch v {
	case "2009-04-15", // SimpleDB
		"2010-03-31", // SNS
		"2010-05-08", // IAM
		"2010-05-15", // CloudFormation
		"2010-08-01", // CloudWatch
		"2010-12-01", // SES, Elastic Beanstalk
		"2011-01-01", // Auto Scaling
		"2011-06-15", // STS
		"2012-06-01", // Classic Load Balancing
		"2012-11-05", // SQS
		"2012-12-01", // Redshift
		"2013-01-01", // CloudSearch
		"2014-10-31", // RDS, Neptune, DocumentDB
		"2015-02-02", // ElastiCache
		"2015-12-01", // Elastic Load Balancing v2
		"2016-11-15": // EC2
		return true
	}

	return false
}
