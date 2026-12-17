package iam_test

import (
	"net/http"
	"strings"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
)

func TestCreateServiceAccountValidatesAccountID(t *testing.T) {
	tests := []struct {
		name      string
		accountID string
		wantErr   bool
	}{
		{"uppercase", "Bad-account", true},
		{"too short", "abcde", true},
		{"starts with a digit", "1abcdef", true},
		{"ends with a hyphen", "abcdef-", true},
		{"underscore", "abc_def", true},
		{"31 characters", "a" + strings.Repeat("b", 30), true},
		{"30 characters", "a" + strings.Repeat("b", 29), false},
		{"6 characters", "abcdef", false},
		{"digits and hyphens", "a-b-c-1-2", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSDKService(t)

			_, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject,
				&iamv1.CreateServiceAccountRequest{AccountId: tc.accountID}).Do()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("create %q: %v", tc.accountID, err)
				}

				return
			}

			if !roleIsStatus(err, http.StatusBadRequest) {
				t.Fatalf("create %q: err = %v, want 400", tc.accountID, err)
			}
		})
	}
}
