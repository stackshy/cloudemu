package gcp

import (
	"net/http"
	"strings"
)

const (
	storageAPIPrefix = "/storage/v1/"
	bucketNamePrefix = "projects/_/buckets/"

	segmentsBucketOnly = 2
	segmentsSub        = 3
	segmentsObjectACL  = 5
)

// describeStorage names a Cloud Storage Admin Activity: bucket, IAM, ACL, HMAC
// key and notification changes. Object reads and writes are Data Access, which
// is off by default, so they are not recorded.
func (a *auditor) describeStorage(r *http.Request) (auditCall, bool) {
	rest, ok := strings.CutPrefix(r.URL.Path, storageAPIPrefix)
	if !ok {
		return auditCall{}, false
	}

	parts := strings.Split(rest, "/")

	switch {
	case parts[0] == projectsSegment:
		return describeHMACKey(r, parts)
	case parts[0] != "b":
		return auditCall{}, false
	case len(parts) == 1:
		return a.bucketCall(r, peekJSONName(r), "storage.buckets."+verbCreate, "")
	case len(parts) == segmentsBucketOnly:
		verb := verbUpdate
		if r.Method == http.MethodDelete {
			verb = verbDelete
		}

		return a.bucketCall(r, parts[1], "storage.buckets."+verb, "")
	default:
		return a.describeSubresource(r, parts)
	}
}

func (a *auditor) describeSubresource(r *http.Request, parts []string) (auditCall, bool) {
	bucket, sub := parts[1], parts[2]
	verb := aclVerb(r.Method)

	switch sub {
	case "iam":
		if len(parts) > segmentsSub {
			return auditCall{}, false
		}

		return a.bucketCall(r, bucket, "storage.setIamPermissions", "")
	case subresourceACL:
		return a.bucketCall(r, bucket, "storage.bucketAccessControls."+verb, "")
	case "defaultObjectAcl":
		return a.bucketCall(r, bucket, "storage.defaultObjectAccessControls."+verb, "")
	case "lockRetentionPolicy":
		return a.bucketCall(r, bucket, "storage.buckets."+verbUpdate, "")
	case "notificationConfigs":
		return a.bucketCall(r, bucket, "storage.notifications."+verb, "")
	case "o":
		return a.describeObjectACL(r, parts)
	default:
		return auditCall{}, false
	}
}

// describeObjectACL records /o/{object}/acl changes; other object calls are
// data access.
func (a *auditor) describeObjectACL(r *http.Request, parts []string) (auditCall, bool) {
	for i := len(parts) - 1; i >= segmentsObjectACL-1; i-- {
		if parts[i] != subresourceACL {
			continue
		}

		object := strings.Join(parts[segmentsSub:i], "/")

		return a.bucketCall(r, parts[1], "storage.objectAccessControls."+aclVerb(r.Method), "/objects/"+object)
	}

	return auditCall{}, false
}

func aclVerb(method string) string {
	switch method {
	case http.MethodPost:
		return verbCreate
	case http.MethodDelete:
		return verbDelete
	default:
		return verbUpdate
	}
}

// bucketCall builds the call on a bucket, attributed to the bucket's project.
func (a *auditor) bucketCall(r *http.Request, bucket, method, suffix string) (auditCall, bool) {
	project := r.URL.Query().Get("project")

	if a.buckets != nil && bucket != "" {
		if owner, err := a.buckets.BucketProject(r.Context(), bucket); err == nil && owner != "" {
			project = owner
		}
	}

	return auditCall{
		project: project, service: storageService, method: method, resource: bucketNamePrefix + bucket + suffix,
		resourceType: "gcs_bucket", labels: map[string]string{"bucket_name": bucket},
	}, true
}

func describeHMACKey(r *http.Request, parts []string) (auditCall, bool) {
	if len(parts) < segmentsSub || parts[2] != "hmacKeys" {
		return auditCall{}, false
	}

	return auditCall{
		project: parts[1], service: storageService, method: "storage.hmacKeys." + aclVerb(r.Method),
		resource: strings.Join(parts, "/"), resourceType: auditedResource,
		labels: map[string]string{labelService: "storage.googleapis.com"},
	}, true
}
