package itemindex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math/big"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// TestKey checks that each list, in DynamoDB's documented order, has
// strictly ascending order keys, and that equal numbers spelled differently
// share one key.
func TestKey(t *testing.T) {
	ordered := [][]any{
		{
			expr.Number("-1e10"), expr.Number("-123.5"), expr.Number("-123.45"), expr.Number("-123"), expr.Number("-1"),
			expr.Number("-0.5"), expr.Number("-0.05"), expr.Number("0"), expr.Number("1e-130"), expr.Number("0.05"),
			expr.Number("0.5"), expr.Number("1"), expr.Number("1.5"), expr.Number("9"), expr.Number("10"),
			expr.Number("123"), expr.Number("123.45"), expr.Number("123.5"), expr.Number("99999999999999999999999999999999999998"),
			expr.Number("99999999999999999999999999999999999999"), expr.Number("1e125"),
		},
		{"", "\x00", "\x00\x00", "\x00a", "A", "Z", "a", "a\x00", "aa", "ab", "b", "é", "日本"},
		{[]byte{}, []byte{0}, []byte{0, 0}, []byte{0, 1}, []byte{1}, []byte{0x7f}, []byte{0x80}, []byte{0xff}, []byte{0xff, 0}},
		{expr.Number("5"), "5", false, true, nil, []byte("5"), []any{"5"}},
	}

	for _, list := range ordered {
		for i := 1; i < len(list); i++ {
			if a, b := Key(list[i-1]), Key(list[i]); a >= b {
				t.Errorf("order key of %#v (%x) is not below that of %#v (%x)", list[i-1], a, list[i], b)
			}
		}
	}

	same := [][]any{
		{expr.Number("100"), expr.Number("100.0"), expr.Number("1e2"), expr.Number("+1E+2"), expr.Number("0100"), json.Number("100"), 100, int64(100), 100.0},
		{expr.Number("0"), expr.Number("-0"), expr.Number("0.000"), expr.Number("0e5"), 0},
		{expr.Number("-0.25"), expr.Number("-2.5e-1"), -0.25},
	}

	for _, group := range same {
		for _, v := range group[1:] {
			if Key(v) != Key(group[0]) {
				t.Errorf("%#v and %#v are equal but have different order keys", group[0], v)
			}
		}
	}

	v := View{Fields: []string{"pk", ""}}
	if got, _ := v.entry("k", map[string]any{"pk": "a", "": "b"}); got != Key("a", nil)+"k" {
		t.Errorf("a key the table does not define must encode as missing, got %x", got)
	}
}

// FuzzKey checks the order key against DynamoDB's order: numbers by
// exact value, strings and binaries by unsigned bytes, and a partition key
// followed by a sort key by the first, then the second.
func FuzzKey(f *testing.F) {
	f.Add("1.5", "-2e3", "ab", "a\x00b", []byte{0, 1}, []byte{0xff})
	f.Add("0.000", "-0", "", "\x00", []byte{}, []byte{0})
	f.Add("123456789012345678901234567890123456", "123456789012345678901234567890123457", "z", "y", []byte("a"), []byte("ab"))

	f.Fuzz(func(t *testing.T, n1, n2, s1, s2 string, b1, b2 []byte) {
		r1, ok1 := new(big.Rat).SetString(n1)
		r2, ok2 := new(big.Rat).SetString(n2)

		if ok1 && ok2 && smallDecimal(n1) && smallDecimal(n2) {
			checkOrder(t, expr.Number(n1), expr.Number(n2), r1.Cmp(r2))
			checkPair(t, expr.Number(n1), s1, expr.Number(n2), s2, cmp.Or(r1.Cmp(r2), strings.Compare(s1, s2)))
		}

		checkOrder(t, s1, s2, strings.Compare(s1, s2))
		checkOrder(t, b1, b2, bytes.Compare(b1, b2))
		checkPair(t, s1, b1, s2, b2, cmp.Or(strings.Compare(s1, s2), bytes.Compare(b1, b2)))
	})
}

// smallDecimal reports whether s is decimal text the way DynamoDB writes a
// number: digits, a point, a sign and an exponent, with a small exponent.
func smallDecimal(s string) bool {
	if s == "" || strings.Trim(s, "0123456789.+-eE") != "" {
		return false
	}

	_, power, ok := strings.Cut(strings.ToLower(s), "e")

	return !ok || len(power) <= 4
}

func checkOrder(t *testing.T, a, b any, want int) {
	t.Helper()

	if got := strings.Compare(Key(a), Key(b)); got != want {
		t.Fatalf("order keys of %#v and %#v compare %d, want %d", a, b, got, want)
	}
}

func checkPair(t *testing.T, pk1, sk1, pk2, sk2 any, want int) {
	t.Helper()

	k1, k2 := Key(pk1, sk1), Key(pk2, sk2)

	if got := strings.Compare(k1, k2); got != want {
		t.Fatalf("keys (%#v, %#v) and (%#v, %#v) compare %d, want %d", pk1, sk1, pk2, sk2, got, want)
	}
}
