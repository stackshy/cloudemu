package iam_test

import (
	"fmt"
	"testing"
)

// TestServiceAccountListPageSizeLimits pins the documented default of 20 and
// maximum of 100 accounts per page.
func TestServiceAccountListPageSizeLimits(t *testing.T) {
	svc := newSDKService(t)

	for i := range 101 {
		newSA(t, svc, fmt.Sprintf("reader-%03d", i))
	}

	for _, tc := range []struct{ size, want int64 }{{0, 20}, {5, 5}, {100, 100}, {101, 100}, {5000, 100}} {
		call := svc.Projects.ServiceAccounts.List("projects/" + testProject)
		if tc.size != 0 {
			call = call.PageSize(tc.size)
		}

		res, err := call.Do()
		if err != nil {
			t.Fatalf("pageSize %d: %v", tc.size, err)
		}

		if int64(len(res.Accounts)) != tc.want || res.NextPageToken == "" {
			t.Errorf("pageSize %d: %d accounts, token %q; want %d and a token", tc.size, len(res.Accounts), res.NextPageToken, tc.want)
		}
	}
}
