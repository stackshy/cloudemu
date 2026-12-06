package eks

import (
	"net/http"
	"strings"
)

// operationNames maps a request shape (method plus the /clusters path with
// each name or id segment replaced by "*") to the EKS API operation. It
// mirrors the routing in serveClusterPath.
//
//nolint:gochecknoglobals // static lookup table
var operationNames = map[string]string{
	"POST /clusters":     "CreateCluster",
	"GET /clusters":      "ListClusters",
	"GET /clusters/*":    "DescribeCluster",
	"DELETE /clusters/*": "DeleteCluster",

	"POST /clusters/*/update-config": "UpdateClusterConfig",
	"POST /clusters/*/updates":       "UpdateClusterVersion",
	"GET /clusters/*/updates":        "ListUpdates",
	"GET /clusters/*/updates/*":      "DescribeUpdate",

	"POST /clusters/*/node-groups":                  "CreateNodegroup",
	"GET /clusters/*/node-groups":                   "ListNodegroups",
	"GET /clusters/*/node-groups/*":                 "DescribeNodegroup",
	"DELETE /clusters/*/node-groups/*":              "DeleteNodegroup",
	"POST /clusters/*/node-groups/*/update-config":  "UpdateNodegroupConfig",
	"POST /clusters/*/node-groups/*/update-version": "UpdateNodegroupVersion",

	"POST /clusters/*/fargate-profiles":     "CreateFargateProfile",
	"GET /clusters/*/fargate-profiles":      "ListFargateProfiles",
	"GET /clusters/*/fargate-profiles/*":    "DescribeFargateProfile",
	"DELETE /clusters/*/fargate-profiles/*": "DeleteFargateProfile",

	"POST /clusters/*/addons":          "CreateAddon",
	"GET /clusters/*/addons":           "ListAddons",
	"GET /clusters/*/addons/*":         "DescribeAddon",
	"DELETE /clusters/*/addons/*":      "DeleteAddon",
	"POST /clusters/*/addons/*/update": "UpdateAddon",

	"POST /clusters/*/access-entries":                       "CreateAccessEntry",
	"GET /clusters/*/access-entries":                        "ListAccessEntries",
	"GET /clusters/*/access-entries/*":                      "DescribeAccessEntry",
	"POST /clusters/*/access-entries/*":                     "UpdateAccessEntry",
	"DELETE /clusters/*/access-entries/*":                   "DeleteAccessEntry",
	"POST /clusters/*/access-entries/*/access-policies":     "AssociateAccessPolicy",
	"GET /clusters/*/access-entries/*/access-policies":      "ListAssociatedAccessPolicies",
	"DELETE /clusters/*/access-entries/*/access-policies/*": "DisassociateAccessPolicy",
	"GET /access-policies":                                  "ListAccessPolicies",
	"GET /addons/supported-versions":                        "DescribeAddonVersions",
	"GET /addons/configuration-schemas":                     "DescribeAddonConfiguration",
	"POST /tags/*":                                          "TagResource",
	"DELETE /tags/*":                                        "UntagResource",
	"GET /tags/*":                                           "ListTagsForResource",
}

// OperationName returns the EKS API operation of a request for CloudTrail, or
// "" when the method and path match no operation.
func (*Handler) OperationName(r *http.Request) string {
	p := r.URL.Path

	switch {
	case p == pathAccessPolicies, p == pathAddonVersions, p == pathAddonSchemas:
		return operationNames[r.Method+" "+p]
	case strings.HasPrefix(p, tagsPrefix):
		return operationNames[r.Method+" /tags/*"]
	}

	parts, ok := splitPath(r.URL.EscapedPath())
	if !ok {
		return ""
	}

	var b strings.Builder

	b.WriteString(r.Method)
	b.WriteString(" ")
	b.WriteString(pathPrefix)

	for i, seg := range parts {
		b.WriteString("/")

		// Even positions are the cluster name and child ids; odd ones are
		// fixed collection or action names.
		if i%2 == 0 {
			b.WriteString("*")
		} else {
			b.WriteString(seg)
		}
	}

	return operationNames[b.String()]
}
