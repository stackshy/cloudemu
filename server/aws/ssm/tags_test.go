package ssm_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestTagRefusals pins the answers to a resource type SSM can't tag and to an
// unknown id of each kind.
func TestTagRefusals(t *testing.T) {
	h := awsserver.New(awsserver.DriversFrom(cloudemu.NewAWS()))

	for _, tc := range []struct{ op, body, want string }{
		{"AddTagsToResource", `{"ResourceType":"Nope","ResourceId":"/gone","Tags":[{"Key":"k","Value":"v"}]}`, `{"Message":"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, the instance must be a registered managed node.","__type":"InvalidResourceType"}`},
		{"AddTagsToResource", `{"ResourceType":"","ResourceId":"/gone","Tags":[{"Key":"k","Value":"v"}]}`, `{"Message":"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, the instance must be a registered managed node.","__type":"InvalidResourceType"}`},
		{"AddTagsToResource", `{"ResourceType":"MaintenanceWindow","ResourceId":"/gone","Tags":[{"Key":"k","Value":"v"}]}`, `{"Message":"The resource ID isn't valid. Verify that you entered the correct ID and try again.","__type":"InvalidResourceId"}`},
		{"AddTagsToResource", `{"ResourceType":"Parameter","ResourceId":"/gone","Tags":[{"Key":"k","Value":"v"}]}`, `{"Message":"parameter \"/gone\" not found","__type":"InvalidResourceId"}`},
		{"AddTagsToResource", `{"ResourceType":"Document","ResourceId":"/gone","Tags":[{"Key":"k","Value":"v"}]}`, `{"Message":"document \"/gone\" not found","__type":"InvalidResourceId"}`},
		{"RemoveTagsFromResource", `{"ResourceType":"Nope","ResourceId":"/gone","TagKeys":["k"]}`, `{"Message":"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, the instance must be a registered managed node.","__type":"InvalidResourceType"}`},
		{"RemoveTagsFromResource", `{"ResourceType":"","ResourceId":"/gone","TagKeys":["k"]}`, `{"Message":"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, the instance must be a registered managed node.","__type":"InvalidResourceType"}`},
		{"RemoveTagsFromResource", `{"ResourceType":"MaintenanceWindow","ResourceId":"/gone","TagKeys":["k"]}`, `{"Message":"The resource ID isn't valid. Verify that you entered the correct ID and try again.","__type":"InvalidResourceId"}`},
		{"RemoveTagsFromResource", `{"ResourceType":"Parameter","ResourceId":"/gone","TagKeys":["k"]}`, `{"Message":"parameter \"/gone\" not found","__type":"InvalidResourceId"}`},
		{"RemoveTagsFromResource", `{"ResourceType":"Document","ResourceId":"/gone","TagKeys":["k"]}`, `{"Message":"document \"/gone\" not found","__type":"InvalidResourceId"}`},
		{"ListTagsForResource", `{"ResourceType":"Nope","ResourceId":"/gone"}`, `{"Message":"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, the instance must be a registered managed node.","__type":"InvalidResourceType"}`},
		{"ListTagsForResource", `{"ResourceType":"","ResourceId":"/gone"}`, `{"Message":"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, the instance must be a registered managed node.","__type":"InvalidResourceType"}`},
		{"ListTagsForResource", `{"ResourceType":"MaintenanceWindow","ResourceId":"/gone"}`, `{"Message":"The resource ID isn't valid. Verify that you entered the correct ID and try again.","__type":"InvalidResourceId"}`},
		{"ListTagsForResource", `{"ResourceType":"Parameter","ResourceId":"/gone"}`, `{"Message":"parameter \"/gone\" not found","__type":"InvalidResourceId"}`},
		{"ListTagsForResource", `{"ResourceType":"Document","ResourceId":"/gone"}`, `{"Message":"document \"/gone\" not found","__type":"InvalidResourceId"}`},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		r.Header.Set("X-Amz-Target", "AmazonSSM."+tc.op)
		r.Header.Set("Content-Type", "application/x-amz-json-1.1")

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusBadRequest || got != tc.want {
			t.Errorf("%s %.80s = %d %s, want 400 %s", tc.op, tc.body, w.Code, got, tc.want)
		}
	}
}
