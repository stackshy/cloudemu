package reconcile

import (
	"errors"
	"slices"
	"testing"
)

var errDown = errors.New("engine down")

func TestEachGoesOnAfterAFailure(t *testing.T) {
	var seen []string

	err := Each("cache", []string{"a", "b", "c"}, func(key string) error {
		seen = append(seen, key)

		if key == "b" {
			return errDown
		}

		return nil
	})

	if !slices.Equal(seen, []string{"a", "b", "c"}) {
		t.Errorf("fn ran for %v, want every key", seen)
	}

	if !errors.Is(err, errDown) || err.Error() != "cache b: engine down" {
		t.Errorf("err = %v, want %q", err, "cache b: engine down")
	}
}
