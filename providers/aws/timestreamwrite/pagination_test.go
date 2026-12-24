package timestreamwrite_test

import (
	"context"
	"encoding/base64"
	"strconv"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

func TestListNextTokenIsOpaque(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for i := range 5 {
		createDatabase(t, m, "db"+strconv.Itoa(i))
	}

	page, next, err := m.ListDatabases(ctx, driver.Page{MaxResults: 2})
	requireNoError(t, err)
	assertEqual(t, len(page), 2)

	if next == "" {
		t.Fatal("expected a NextToken")
	}

	if _, convErr := strconv.Atoi(next); convErr == nil {
		t.Fatalf("NextToken %q is a plain number; it must be opaque", next)
	}

	if _, decErr := base64.StdEncoding.DecodeString(next); decErr != nil {
		t.Fatalf("NextToken %q is not base64: %v", next, decErr)
	}

	var seen int

	for tok := ""; ; {
		got, n, err := m.ListDatabases(ctx, driver.Page{MaxResults: 2, NextToken: tok})
		requireNoError(t, err)

		seen += len(got)

		if n == "" {
			break
		}

		tok = n
	}

	assertEqual(t, seen, 5)
}

func TestListMalformedNextTokenIsValidationException(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	createDatabase(t, m, "db")

	for _, tok := range []string{"2", "not-base64!!", base64.StdEncoding.EncodeToString([]byte("nope")),
		base64.StdEncoding.EncodeToString([]byte(`{"offset":-3}`))} {
		_, _, err := m.ListDatabases(ctx, driver.Page{NextToken: tok})
		requireError(t, err)
		assertException(t, err, driver.ExValidation)

		_, _, err = m.ListTables(ctx, "db", driver.Page{NextToken: tok})
		assertException(t, err, driver.ExValidation)

		_, _, err = m.ListBatchLoadTasks(ctx, "", driver.Page{NextToken: tok})
		assertException(t, err, driver.ExValidation)
	}
}
