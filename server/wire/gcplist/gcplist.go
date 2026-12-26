// Package gcplist reads GCP list paging parameters and slices a stable page
// out of a result set. Page tokens are keyset cursors: each one carries the
// sort key of the last item returned, and the next page starts strictly after
// it. Items inserted or deleted between pages therefore never repeat an item
// or invalidate the token, as with real GCP cursors.
package gcplist

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ComputeMaxResults is the Compute Engine default and maximum for maxResults
// (https://cloud.google.com/compute/docs/reference/rest/v1/instances/list).
const ComputeMaxResults = 500

const tokenPrefix = "after:"

var (
	// ErrInvalidMaxResults reports a maxResults that is not an integer in 0..500.
	ErrInvalidMaxResults = errors.New("invalid value for field 'maxResults': must be between 0 and 500")
	// ErrInvalidPageToken reports a pageToken this server did not issue.
	ErrInvalidPageToken = errors.New("invalid value for field 'pageToken': invalid page token")
	// ErrInvalidOrderBy reports an orderBy that lists cannot be sorted by.
	ErrInvalidOrderBy = errors.New("invalid value for field 'orderBy'")
)

const (
	orderByName    = "name"
	orderByCreated = "creationTimestamp"
	orderAsc       = "asc"
	orderDesc      = "desc"

	// sortableTime is RFC 3339 in UTC with a fixed width, so that times sort
	// as strings.
	sortableTime = "2006-01-02T15:04:05.000000000Z"
)

// Params is one parsed page request.
type Params struct {
	Size  int
	Token string
	// ByCreated orders by creation time instead of name.
	ByCreated bool
	// Desc reverses the order.
	Desc bool
}

// Compute reads the Compute Engine maxResults, pageToken and orderBy query
// parameters. An absent or zero maxResults means the default of 500, and an
// absent orderBy means by name.
func Compute(q url.Values) (Params, error) {
	p := Params{Size: ComputeMaxResults, Token: q.Get("pageToken")}

	if err := p.setOrder(q.Get("orderBy")); err != nil {
		return Params{}, err
	}

	raw := q.Get("maxResults")
	if raw == "" {
		return p, nil
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > ComputeMaxResults {
		return Params{}, ErrInvalidMaxResults
	}

	if n > 0 {
		p.Size = n
	}

	return p, nil
}

// setOrder reads an orderBy value: a field, optionally followed by a direction.
func (p *Params) setOrder(orderBy string) error {
	if orderBy == "" {
		return nil
	}

	field, direction, _ := strings.Cut(strings.TrimSpace(orderBy), " ")
	direction = strings.ToLower(strings.TrimSpace(direction))

	if (field != orderByName && field != orderByCreated) ||
		(direction != "" && direction != orderAsc && direction != orderDesc) {
		return fmt.Errorf("%w: '%s'. Lists can be ordered by 'name' or 'creationTimestamp', optionally followed by 'asc' or 'desc'",
			ErrInvalidOrderBy, orderBy)
	}

	p.ByCreated = field == orderByCreated
	p.Desc = direction == orderDesc

	return nil
}

// created is the creation time of a list item as a string that sorts by time,
// or "" when the item has none. An operation has an insertTime instead.
func created(item any) string {
	raw, err := json.Marshal(item)
	if err != nil {
		return ""
	}

	var times struct {
		CreationTimestamp string `json:"creationTimestamp"`
		InsertTime        string `json:"insertTime"`
	}

	if err := json.Unmarshal(raw, &times); err != nil {
		return ""
	}

	if times.CreationTimestamp == "" {
		times.CreationTimestamp = times.InsertTime
	}

	at, err := time.Parse(time.RFC3339, times.CreationTimestamp)
	if err != nil {
		return ""
	}

	return at.UTC().Format(sortableTime)
}

// Page sorts items by key (keys must be unique), descending when p says so, and
// returns the page p selects plus the token for the next page, which is empty on the last page.
// The page is never nil, so an empty list encodes as []. Only a token that
// does not decode is rejected.
func Page[T any](items []T, key func(T) string, p Params) (page []T, next string, err error) {
	before := func(a, b string) bool { return a < b }
	if p.Desc {
		before = func(a, b string) bool { return a > b }
	}

	sort.SliceStable(items, func(i, j int) bool { return before(key(items[i]), key(items[j])) })

	start := 0

	if p.Token != "" {
		after, ok := decodeToken(p.Token)
		if !ok {
			return nil, "", ErrInvalidPageToken
		}

		start = sort.Search(len(items), func(i int) bool { return before(after, key(items[i])) })
	}

	end := min(start+p.Size, len(items))

	page = make([]T, 0, end-start)
	page = append(page, items[start:end]...)

	if end < len(items) && end > start {
		next = base64.RawURLEncoding.EncodeToString([]byte(tokenPrefix + key(items[end-1])))
	}

	return page, next, nil
}

func decodeToken(token string) (string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", false
	}

	after, ok := strings.CutPrefix(string(raw), tokenPrefix)

	return after, ok
}
