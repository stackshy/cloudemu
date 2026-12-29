package databricks

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
)

func TestListSQLQueries(t *testing.T) {
	m := newMock(t)

	got, err := m.ListSQLQueries(t.Context(), "")
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("default workspace = %v, %v; want an empty list", got, err)
	}

	if _, err := m.ListSQLQueries(t.Context(), "no-such-workspace"); !errors.IsNotFound(err) {
		t.Errorf("unknown workspace: %v, want NotFound", err)
	}
}
