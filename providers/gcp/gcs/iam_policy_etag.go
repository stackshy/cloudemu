package gcs

import (
	"encoding/json"

	riamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// bucketIAMPolicyEtag returns the etag of a bucket's stored IAM policy
// document, or the initial-version etag when the bucket has none (raw nil).
func bucketIAMPolicyEtag(raw []byte) string {
	if raw != nil {
		var cur struct {
			Etag string `json:"etag"`
		}

		if json.Unmarshal(raw, &cur) == nil && cur.Etag != "" {
			return cur.Etag
		}
	}

	return riamdriver.InitialEtag()
}

// kindPolicy is the resource kind of a bucket IAM policy.
const kindPolicy = "storage#policy"

// stampIAMPolicy sets the server-owned fields on a validated bucket policy.
func stampIAMPolicy(raw []byte, bucket, etag string) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}

	doc["kind"] = kindPolicy
	doc["resourceId"] = "projects/_/buckets/" + bucket
	doc["etag"] = etag

	if _, ok := doc["bindings"]; !ok {
		doc["bindings"] = []any{}
	}

	return json.Marshal(doc)
}

// defaultBucketIAMPolicy renders the policy a new bucket carries before any
// setIamPolicy call, as real GCS reports it.
func defaultBucketIAMPolicy(bucket, project string) ([]byte, error) {
	type binding struct {
		Role    string   `json:"role"`
		Members []string `json:"members"`
	}

	editorsOwners := []string{"projectEditor:" + project, "projectOwner:" + project}
	viewers := []string{"projectViewer:" + project}

	return json.Marshal(map[string]any{
		"kind":       kindPolicy,
		"resourceId": "projects/_/buckets/" + bucket,
		"version":    1,
		"bindings": []binding{
			{Role: "roles/storage.legacyBucketOwner", Members: editorsOwners},
			{Role: "roles/storage.legacyBucketReader", Members: viewers},
			{Role: "roles/storage.legacyObjectOwner", Members: editorsOwners},
			{Role: "roles/storage.legacyObjectReader", Members: viewers},
		},
		"etag": riamdriver.InitialEtag(),
	})
}
