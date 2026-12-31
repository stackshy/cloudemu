package ecr

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
)

var _ awsauthz.Resolver = (*DataPlane)(nil)

// IAMChecks names the ECR action of a registry request on its repository. The
// version check docker logs in with needs a valid credential and no permission;
// reading or canceling an open upload needs the permission to send its layers.
func (d *DataPlane) IAMChecks(r *http.Request, scope awsauthz.Scope) ([]awsauthz.Check, bool) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return nil, false
	}

	if rt.kind == routeBase {
		return nil, true
	}

	op := d.OperationName(r)
	if op == "" && rt.kind == routeUpload {
		op = opUploadLayerPart
	}

	if op == "" {
		return nil, false
	}

	return []awsauthz.Check{{
		Action:   iamServiceName + ":" + op,
		Resource: "arn:" + scope.Partition + ":ecr:" + scope.Region + ":" + scope.AccountID + ":repository/" + rt.name,
	}}, true
}
