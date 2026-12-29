package savingsplans

import (
	"encoding/base64"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// maxDescribePageResults is the documented maxResults ceiling of the describe
// operations.
const maxDescribePageResults = 1000

// cursorPrefix marks a nextToken as one this handler issued.
const cursorPrefix = "after:"

// pageRequest is a describe call's paging input: the requested page size, the
// operation's documented minimum (1 for DescribeSavingsPlans, 0 for
// DescribeSavingsPlansOfferings), and whether maxResults was sent at all.
type pageRequest struct {
	maxResults int
	minResults int
	set        bool
	nextToken  string
}

// paginate returns one page of items, which must be sorted ascending by key,
// plus the token for the following page ("" on the last page). The token
// encodes the last returned key rather than an index, so items created or
// removed between calls cannot shift the next page (no skips or repeats).
// An omitted maxResults, or 0 where the operation allows it, returns every
// remaining item. A maxResults outside [minResults, 1000] or a token this
// handler did not issue is a ValidationException.
func paginate[T any](items []T, key func(*T) string, pr pageRequest) (page []T, next string, err error) {
	if pr.set && (pr.maxResults < pr.minResults || pr.maxResults > maxDescribePageResults) {
		return nil, "", cerrors.Newf(cerrors.InvalidArgument,
			"maxResults must be between %d and %d, got %d", pr.minResults, maxDescribePageResults, pr.maxResults)
	}

	start := 0

	if pr.nextToken != "" {
		after, ok := decodeCursor(pr.nextToken)
		if !ok {
			return nil, "", cerrors.Newf(cerrors.InvalidArgument, "invalid nextToken: %s", pr.nextToken)
		}

		start = sort.Search(len(items), func(i int) bool { return key(&items[i]) > after })
	}

	end := len(items)
	if pr.maxResults > 0 && start+pr.maxResults < end {
		end = start + pr.maxResults
		next = encodeCursor(key(&items[end-1]))
	}

	return items[start:end], next, nil
}

// encodeCursor renders a key as an opaque nextToken. Standard base64 fits the
// documented PaginationToken pattern ^[A-Za-z0-9/=\+]+$.
func encodeCursor(key string) string {
	return base64.StdEncoding.EncodeToString([]byte(cursorPrefix + key))
}

func decodeCursor(token string) (string, bool) {
	raw, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return "", false
	}

	return strings.CutPrefix(string(raw), cursorPrefix)
}
