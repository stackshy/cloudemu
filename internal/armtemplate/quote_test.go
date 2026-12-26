package armtemplate

import (
	"strings"
	"testing"
)

func TestQuoteEscapesSingleQuote(t *testing.T) {
	cases := map[string]string{
		"plain": "'plain'",
		"it's":  "'it''s'",
		"'":     "''''",
		"":      "''",
	}

	for in, want := range cases {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorMessagesKeepSingleQuoteInValues(t *testing.T) {
	err := fnError("fn", "bad "+quote("a'b"))
	if !strings.Contains(err.Message, "'a''b'") {
		t.Errorf("message %q does not escape the embedded quote", err.Message)
	}
}

func TestUniqueStringAndGuidPinnedOutputs(t *testing.T) {
	if got := uniqueString([]any{"rg", "sub"}); got != "hljabcckkm22i" {
		t.Errorf("uniqueString = %q", got)
	}

	if got := uniqueString([]any{"it's", 1}); got != "sfotdhgeizigm" {
		t.Errorf("uniqueString quote = %q", got)
	}

	if got := guidFrom([]any{"x", "y"}); got != "cc96fed8-b030-120e-59a6-a0372a92de2d" {
		t.Errorf("guid = %q", got)
	}
}

func TestCopyCountLimit(t *testing.T) {
	c := &Context{params: map[string]any{}, vars: map[string]any{}, resolving: map[string]bool{}}

	if _, err := c.copyCount(int64(maxCopyCount)); err != nil {
		t.Fatalf("count %d should be allowed: %v", maxCopyCount, err)
	}

	if _, err := c.copyCount(int64(maxCopyCount + 1)); err == nil {
		t.Fatalf("count %d should be rejected", maxCopyCount+1)
	}
}
