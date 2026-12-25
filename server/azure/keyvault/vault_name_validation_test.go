package keyvault_test

import (
	"net/http"
	"strings"
	"testing"
)

func errorCode(body map[string]any) string {
	errObj, _ := body["error"].(map[string]any)
	code, _ := errObj["code"].(string)

	return code
}

func TestCreateVaultValidatesName(t *testing.T) {
	tests := []struct {
		name    string
		vault   string
		invalid bool
	}{
		{"too short", "ab", true},
		{"underscore and bang", "bad_name!", true},
		{"starts with a digit", "1abc", true},
		{"ends with a hyphen", "abc-", true},
		{"consecutive hyphens", "ab--cd", true},
		{"25 characters", strings.Repeat("a", 25), true},
		{"24 characters", strings.Repeat("a", 24), false},
		{"3 characters", "abc", false},
		{"letters digits and single hyphens", "My-Vault-01", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := newVaultServer(t)

			status, body := doJSON(t, http.MethodPut, vaultURL(ts.URL, vaultSub, vaultRG, tc.vault), map[string]any{
				"location": "eastus",
				"properties": map[string]any{
					"tenantId": "00000000-0000-0000-0000-000000000000",
					"sku":      map[string]any{"family": "A", "name": "standard"},
				},
			})

			if !tc.invalid {
				if status != http.StatusCreated {
					t.Fatalf("PUT %q = %d, want 201", tc.vault, status)
				}

				return
			}

			if status != http.StatusBadRequest || errorCode(body) != "VaultNameNotValid" {
				t.Fatalf("PUT %q = %d %v, want 400 VaultNameNotValid", tc.vault, status, body)
			}
		})
	}
}
