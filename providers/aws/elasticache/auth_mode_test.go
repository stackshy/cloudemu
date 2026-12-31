package elasticache

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// An unknown mode is refused before anything else in the request is looked at.
func TestUnknownAuthenticationMode(t *testing.T) {
	m, _ := newTestMock()

	_, created := m.CreateUser(context.Background(), &cachedriver.UserConfig{Engine: "none", AuthType: "magic"})
	_, modified := m.ModifyUser(context.Background(), &cachedriver.UserChange{ID: "none", AuthType: "magic"})

	for name, err := range map[string]error{"CreateUser": created, "ModifyUser": modified} {
		if cerrors.ReasonOf(err) != cachedriver.FaultInvalidParameterValue ||
			cerrors.Message(err) != "Invalid value for AuthenticationMode.Type: magic" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// The password mode may be named; the passwords still have to come with it.
func TestPasswordAuthenticationMode(t *testing.T) {
	m, _ := newTestMock()
	cfg := cachedriver.UserConfig{
		ID: "pw", Name: "pw", Engine: "redis", AccessString: "on ~* +@all", AuthType: "password",
	}

	if _, err := m.CreateUser(context.Background(), &cfg); err == nil {
		t.Error("CreateUser without passwords: no error")
	}

	cfg.Passwords = []string{"a-long-enough-password"}

	u, err := m.CreateUser(context.Background(), &cfg)
	if err != nil {
		t.Fatal(err)
	}

	if u.AuthType != "password" || u.PasswordCount != 1 {
		t.Errorf("AuthType = %q, PasswordCount = %d", u.AuthType, u.PasswordCount)
	}
}
