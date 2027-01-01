package resourceexplorer2

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

func TestARNLength(t *testing.T) {
	m, ctx := newTestMock(config.RealClock{}), context.Background()

	calls := map[string]func(arn string) error{
		"DeleteIndex": func(arn string) error {
			_, _, err := m.DeleteIndex(ctx, arn)
			return err
		},
		"AssociateDefaultView": func(arn string) error { return m.AssociateDefaultView(ctx, arn) },
		"UpdateView": func(arn string) error {
			_, err := m.UpdateView(ctx, arn, driver.ViewUpdate{})
			return err
		},
	}

	for name, call := range calls {
		for arn, want := range map[string]cerrors.Code{
			"": cerrors.InvalidArgument, strings.Repeat("x", 1012): cerrors.InvalidArgument, strings.Repeat("x", 1011): cerrors.NotFound,
		} {
			if err := call(arn); err == nil || cerrors.GetCode(err) != want {
				t.Errorf("%s with an ARN of %d characters: err = %v, want code %v", name, len(arn), err, want)
			}
		}
	}
}
