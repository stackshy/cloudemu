package catalog

import "testing"

func TestValidScope(t *testing.T) {
	for scope, want := range map[string]bool{
		"https://www.googleapis.com/auth/cloud-platform":          true,
		"https://www.googleapis.com/auth/devstorage.full_control": true,
		"https://www.googleapis.com/auth/sqlservice.login":        true,
		"https://www.googleapis.com/auth/firebase.database":       true,
		"https://mail.google.com/":                                true,
		"openid":                                                  true,
		"":                                                        false,
		"cloud-platform":                                          false,
		"https://www.googleapis.com/auth/":                        false,
		"https://www.googleapis.com/auth/not-a-real-scope":        false,
		"http://www.googleapis.com/auth/cloud-platform":           false,
		"https://www.googleapis.com/auth/cloud-platform,openid":   false,
		"https://www.googleapis.com/auth/CLOUD-PLATFORM":          false,
	} {
		if got := ValidScope(scope); got != want {
			t.Errorf("ValidScope(%q) = %v, want %v", scope, got, want)
		}
	}
}
