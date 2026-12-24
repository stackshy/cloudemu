package elasticache

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// extendedOp is an ElastiCache operation dispatched through extendedOps: the
// shard, failover, RBAC and serverless families. scoped operations share their
// Action name with another service on the query wire (IAM CreateUser/DeleteUser)
// and are claimed only when the SigV4 credential scope names "elasticache".
type extendedOp struct {
	serve  func(*Handler, http.ResponseWriter, *http.Request)
	scoped bool
}

var extendedOps = map[string]extendedOp{ //nolint:gochecknoglobals // static dispatch table
	"ModifyReplicationGroupShardConfiguration": {serve: (*Handler).modifyReplicationGroupShardConfiguration},
	"TestFailover":                     {serve: (*Handler).testFailover},
	"CreateUser":                       {serve: (*Handler).createUser, scoped: true},
	"DescribeUsers":                    {serve: (*Handler).describeUsers},
	"ModifyUser":                       {serve: (*Handler).modifyUser},
	"DeleteUser":                       {serve: (*Handler).deleteUser, scoped: true},
	"CreateUserGroup":                  {serve: (*Handler).createUserGroup},
	"DescribeUserGroups":               {serve: (*Handler).describeUserGroups},
	"ModifyUserGroup":                  {serve: (*Handler).modifyUserGroup},
	"DeleteUserGroup":                  {serve: (*Handler).deleteUserGroup},
	"CreateServerlessCache":            {serve: (*Handler).createServerlessCache},
	"DescribeServerlessCaches":         {serve: (*Handler).describeServerlessCaches},
	"ModifyServerlessCache":            {serve: (*Handler).modifyServerlessCache},
	"DeleteServerlessCache":            {serve: (*Handler).deleteServerlessCache},
	"CreateServerlessCacheSnapshot":    {serve: (*Handler).createServerlessCacheSnapshot},
	"DescribeServerlessCacheSnapshots": {serve: (*Handler).describeServerlessCacheSnapshots},
	"DeleteServerlessCacheSnapshot":    {serve: (*Handler).deleteServerlessCacheSnapshot},
	"CopyServerlessCacheSnapshot":      {serve: (*Handler).copyServerlessCacheSnapshot},
	"ExportServerlessCacheSnapshot":    {serve: (*Handler).exportServerlessCacheSnapshot},
}

// claimsExtendedOp reports whether the request names one of extendedOps and,
// for the scoped ones, is signed for ElastiCache.
func claimsExtendedOp(r *http.Request, action string) bool {
	op, ok := extendedOps[action]
	if !ok {
		return false
	}

	if op.scoped {
		return ownsScopedRequest(r)
	}

	return true
}

// ownsScopedRequest decides a verb ElastiCache shares with IAM. A signed request
// belongs to the service named in its credential scope. An unsigned one is
// decided by the API version: ElastiCache's, not IAM's 2010-05-08.
func ownsScopedRequest(r *http.Request) bool {
	if svc := awsquery.CredentialScopeService(r.Header.Get("Authorization")); svc != "" {
		return svc == scopeElastiCache
	}

	return r.Form.Get("Version") == apiVersion
}
