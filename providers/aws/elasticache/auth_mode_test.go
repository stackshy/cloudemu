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
