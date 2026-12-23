package dynamodb

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

func TestNormalizeNumber(t *testing.T) {
	cases := map[string]string{
		"100": "100", "100.0": "100", "1e2": "100", "-0.0100": "-0.01", "0e999999999999999999999": "0",
		"1.": "1", "123456789012345678901234567890.12345678": "123456789012345678901234567890.12345678",
	}
	for in, want := range cases {
		got, err := normalizeNumber(expr.Number(in))
		requireNoError(t, err)
		assertEqual(t, want, string(got))
	}

	for _, in := range []string{"", " 1", "1 ", ".", "+", "0x10", "NaN", "Infinity", "1/2", "1_000", "1e999999999999999999999"} {
		_, err := normalizeNumber(expr.Number(in))
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("%q: got %v, want InvalidArgument", in, err)
		}
	}
}

func TestUpdateKeyAndArithmeticRejected(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	createTestTable(m, "tbl")
	key := map[string]any{"pk": "a", "sk": "1"}
	requireNoError(t, m.PutItem(ctx, "tbl", map[string]any{"pk": "a", "sk": "1", "n": expr.Number("9E125")}))

	updates := []driver.UpdateItemInput{
		{Actions: []driver.UpdateAction{{Action: "SET", Field: "pk", Value: "b"}}},
		{Actions: []driver.UpdateAction{{Action: "REMOVE", Field: "sk"}}},
		{UpdateExpression: "SET n = n + n"},
	}
	for _, in := range updates {
		in.Table, in.Key = "tbl", key

		_, err := m.UpdateItem(ctx, in)
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("%+v: got %v, want InvalidArgument", in, err)
		}
	}

	got, err := m.GetItem(ctx, "tbl", key)
	requireNoError(t, err)

	if got["n"] != expr.Number("9"+strings.Repeat("0", maxNumberExponent)) {
		t.Errorf("item changed: %v", got["n"])
	}
}

func TestDirectWritePathsValidate(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	createTestTable(m, "tbl")

	bad := []map[string]any{{"pk": "a", "sk": "1", "v": expr.StringSet{}}}

	for _, err := range []error{
		m.BatchPutItems(ctx, "tbl", bad),
		m.TransactWriteItems(ctx, "tbl", bad, nil),
		m.ValidateBatchWrite(ctx, "tbl", bad, nil),
		m.PutItem(ctx, "tbl", map[string]any{"pk": "a", "sk": "1", "v": expr.NumberSet{"2", "2.0"}}),
	} {
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("got %v, want InvalidArgument", err)
		}
	}
}
