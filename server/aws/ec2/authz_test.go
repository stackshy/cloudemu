package ec2

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

func queryRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", formContentType)

	return r
}

func TestIAMChecksSplitsAutoScaling(t *testing.T) {
	h := New(nil, nil, "123456789012")

	cases := map[string]string{
		"Action=RunInstances":           "ec2:RunInstances",
		"Action=DescribeVpcs":           "ec2:DescribeVpcs",
		"Action=NoSuchAction":           "ec2:NoSuchAction",
		"Action=CreateUser":             "ec2:CreateUser",
		"Action=CreateOrUpdateTags":     "ec2:CreateOrUpdateTags",
		"Action=CreateAutoScalingGroup": "autoscaling:CreateAutoScalingGroup",
	}

	for action := range autoScalingRoutes {
		cases["Action="+action] = "autoscaling:" + action
	}

	for body, want := range cases {
		checks, ok := h.IAMChecks(queryRequest(body), awsauthz.Scope{})
		if !ok || len(checks) != 1 || checks[0].Action != want || checks[0].Resource != "" {
			t.Errorf("%s: got %+v ok=%v, want %s on an unknown resource", body, checks, ok, want)
		}
	}

	for _, body := range []string{"Version=2016-11-15", "Action=RunInstances&x=%zz"} {
		if checks, ok := h.IAMChecks(queryRequest(body), awsauthz.Scope{}); ok {
			t.Errorf("%s: got %+v, want ok=false", body, checks)
		}
	}
}

// TestDenialShape: an IAM denial answers with the code and envelope of the API
// the action belongs to.
func TestDenialShape(t *testing.T) {
	h := New(nil, nil, "123456789012")

	for body, want := range map[string][]string{
		"Action=RunInstances": {
			"<Response><Errors><Error><Code>UnauthorizedOperation</Code>",
			"You are not authorized to perform this operation. User: u is not authorized",
		},
		"Action=CreateAutoScalingGroup": {"<ErrorResponse xmlns=\"" + asgNamespace + "\">", "<Code>AccessDenied</Code>"},
	} {
		rec := servetest.Refuse(h, queryRequest(body), cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, "User: u is not authorized"))

		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", body, rec.Code)
		}

		for _, part := range want {
			if !strings.Contains(rec.Body.String(), part) {
				t.Errorf("%s: %s lacks %s", body, rec.Body, part)
			}
		}
	}
}
