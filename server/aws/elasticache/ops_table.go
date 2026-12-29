package elasticache

import (
	"net/http"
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
