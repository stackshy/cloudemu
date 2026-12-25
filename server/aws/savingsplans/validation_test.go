package savingsplans

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestPaginate(t *testing.T) {
	items := []string{"a", "b", "c", "d", "e"}
	key := func(s string) string { return s }
	pr := func(n int, token string) pageRequest {
		return pageRequest{maxResults: n, minResults: 1, set: true, nextToken: token}
	}

	page, next, err := paginate(items, key, pr(2, ""))
	if err != nil || strings.Join(page, "") != "ab" || next == "" {
		t.Fatalf("page1 = %v next=%q err=%v", page, next, err)
	}

	page, next, err = paginate(items, key, pr(2, next))
	if err != nil || strings.Join(page, "") != "cd" || next == "" {
		t.Fatalf("page2 = %v next=%q err=%v", page, next, err)
	}

	page, next, err = paginate(items, key, pr(2, next))
	if err != nil || strings.Join(page, "") != "e" || next != "" {
		t.Fatalf("page3 = %v next=%q err=%v", page, next, err)
	}

	// Omitted maxResults returns everything.
	if page, next, err = paginate(items, key, pageRequest{minResults: 1}); err != nil || len(page) != 5 || next != "" {
		t.Fatalf("omitted = %v next=%q err=%v", page, next, err)
	}

	// 0 is valid where the operation's minimum is 0 (offerings) and means all.
	if page, _, err = paginate(items, key, pageRequest{set: true}); err != nil || len(page) != 5 {
		t.Fatalf("maxResults 0 with min 0 = %v err=%v", page, err)
	}

	for _, n := range []int{-1, 0, maxDescribePageResults + 1} {
		if _, _, err := paginate(items, key, pr(n, "")); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("maxResults %d (min 1): err = %v, want InvalidArgument", n, err)
		}
	}

	// "Mg==" is valid base64 ("2") but not a token this handler issued.
	for _, tok := range []string{"!!not-a-token", "Mg=="} {
		if _, _, err := paginate(items, key, pr(1, tok)); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("bad token %q: err = %v, want InvalidArgument", tok, err)
		}
	}
}
