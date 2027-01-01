package secretsmanager

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// ListSecrets input enums, from the Secrets Manager API model
// (FilterNameStringType, SortByType, SortOrderType).
const (
	filterDescription   = "description"
	filterName          = "name"
	filterTagKey        = "tag-key"
	filterTagValue      = "tag-value"
	filterPrimaryRegion = "primary-region"
	filterOwningService = "owning-service"
	filterAll           = "all"

	sortByCreatedDate      = "created-date"
	sortByLastAccessedDate = "last-accessed-date"
	sortByLastChangedDate  = "last-changed-date"
	sortByName             = "name"

	sortOrderAsc  = "asc"
	sortOrderDesc = "desc"

	// listSecretsMaxResults is ListSecrets' documented MaxResults upper bound
	// (valid range 1-100).
	listSecretsMaxResults = 100
)

//nolint:gochecknoglobals // fixed enum value sets from the API model.
var (
	filterKeys = []string{
		filterDescription, filterName, filterTagKey, filterTagValue,
		filterPrimaryRegion, filterOwningService, filterAll,
	}
	sortByValues    = []string{sortByCreatedDate, sortByLastAccessedDate, sortByLastChangedDate, sortByName}
	sortOrderValues = []string{sortOrderAsc, sortOrderDesc}
)

// ValidateListFilters rejects a filter Key outside FilterNameStringType, so a
// typo such as "Name" or "primary_region" fails instead of silently matching
// every secret. The error wraps driver.ErrInvalidListInput.
func ValidateListFilters(filters []driver.ListSecretFilter) error {
	for i := range filters {
		if !slices.Contains(filterKeys, filters[i].Key) {
			return enumViolation(filters[i].Key, fmt.Sprintf("filters.%d.member.key", i+1), filterKeys)
		}
	}

	return nil
}

// enumViolation formats the model-constraint message for a value outside an
// enum, in the "1 validation error detected" shape AWS JSON services use.
func enumViolation(value, field string, allowed []string) error {
	return fmt.Errorf("%w: 1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: "+
		"Member must satisfy enum value set: [%s]", driver.ErrInvalidListInput, value, field, strings.Join(allowed, ", "))
}

func validateListOptions(opts *driver.ListSecretsOptions) error {
	if err := ValidateListFilters(opts.Filters); err != nil {
		return err
	}

	if opts.SortBy != "" && !slices.Contains(sortByValues, opts.SortBy) {
		return enumViolation(opts.SortBy, "sortBy", sortByValues)
	}

	if opts.SortOrder != "" && !slices.Contains(sortOrderValues, opts.SortOrder) {
		return enumViolation(opts.SortOrder, "sortOrder", sortOrderValues)
	}

	if opts.MaxResults != nil && (*opts.MaxResults < 1 || *opts.MaxResults > listSecretsMaxResults) {
		return fmt.Errorf("%w: 1 validation error detected: Value '%d' at 'maxResults' failed to satisfy constraint: "+
			"Member must have value between 1 and %d", driver.ErrInvalidListInput, *opts.MaxResults, listSecretsMaxResults)
	}

	return nil
}

// ListSecretsPage is the AWS ListSecrets surface: it filters, orders and pages
// the secrets so the Go library and the wire server share one behavior.
func (m *Mock) ListSecretsPage(ctx context.Context, opts *driver.ListSecretsOptions) (*driver.ListSecretsResult, error) {
	if err := validateListOptions(opts); err != nil {
		return nil, err
	}

	infos, err := m.ListSecretsWithOptions(ctx, opts.IncludePlannedDeletion)
	if err != nil {
		return nil, err
	}

	filtered := infos[:0:0]

	for i := range infos {
		if matchesSecretFilters(&infos[i], opts.Filters) {
			filtered = append(filtered, infos[i])
		}
	}

	page, next, err := pageSecrets(filtered, opts)
	if err != nil {
		return nil, err
	}

	return &driver.ListSecretsResult{Secrets: page, NextToken: next}, nil
}

// secretOrder returns the strict total order a ListSecrets result is listed in.
// With neither SortBy nor SortOrder supplied it is name ascending (AWS
// documents CreatedDate as the default key but not its direction). Otherwise
// SortBy picks the key (CreatedDate when omitted, as AWS documents) and
// SortOrder the direction (ascending unless "desc"). Ties on the key fall back
// to name ascending, and names are unique, so the order is total and a cursor
// NextToken can resume after any entry.
func secretOrder(sortBy, sortOrder string) func(a, b *driver.SecretInfo) int {
	if sortBy == "" && sortOrder == "" {
		sortBy = sortByName
	}

	key := sortKey(sortBy)
	sign := 1

	if sortOrder == sortOrderDesc {
		sign = -1
	}

	return func(a, b *driver.SecretInfo) int {
		if c := key(a, b); c != 0 {
			return sign * c
		}

		return cmp.Compare(a.Name, b.Name)
	}
}

func sortKey(sortBy string) func(a, b *driver.SecretInfo) int {
	switch sortBy {
	case sortByName:
		return func(a, b *driver.SecretInfo) int { return cmp.Compare(a.Name, b.Name) }
	case sortByLastChangedDate:
		return func(a, b *driver.SecretInfo) int {
			return cmp.Compare(epochSeconds(a.UpdatedAt), epochSeconds(b.UpdatedAt))
		}
	case sortByLastAccessedDate:
		return func(a, b *driver.SecretInfo) int {
			return cmp.Compare(epochSeconds(a.LastAccessedDate), epochSeconds(b.LastAccessedDate))
		}
	default: // sortByCreatedDate
		return func(a, b *driver.SecretInfo) int {
			return cmp.Compare(epochSeconds(a.CreatedAt), epochSeconds(b.CreatedAt))
		}
	}
}

// epochSeconds converts an RFC3339 timestamp to Unix epoch seconds (0 when
// unparseable), the resolution AWS reports and sorts on.
func epochSeconds(iso string) int64 {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return 0
	}

	return t.Unix()
}

// listCursor is the ListSecrets NextToken payload: the sort-relevant fields of
// the last entry returned, so the next page resumes strictly after it. Unlike
// an offset, a cursor doesn't skip or repeat entries when secrets are created
// or deleted between page calls.
type listCursor struct {
	Name         string `json:"n"`
	CreatedAt    string `json:"c,omitempty"`
	UpdatedAt    string `json:"u,omitempty"`
	LastAccessed string `json:"a,omitempty"`
}

func encodeListCursor(info *driver.SecretInfo) string {
	b, _ := json.Marshal(listCursor{
		Name: info.Name, CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt, LastAccessed: info.LastAccessedDate,
	})

	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeListCursor(token string) (*driver.SecretInfo, error) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, driver.ErrInvalidNextToken
	}

	var c listCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Name == "" {
		return nil, driver.ErrInvalidNextToken
	}

	return &driver.SecretInfo{
		Name: c.Name, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, LastAccessedDate: c.LastAccessed,
	}, nil
}

// pageSecrets orders infos, then returns the page that starts after the
// NextToken cursor (the first page when empty) and the token for the following
// page ("" on the last page).
func pageSecrets(infos []driver.SecretInfo, opts *driver.ListSecretsOptions) ([]driver.SecretInfo, string, error) {
	order := secretOrder(opts.SortBy, opts.SortOrder)

	slices.SortFunc(infos, func(a, b driver.SecretInfo) int { return order(&a, &b) })

	start := 0

	if opts.NextToken != "" {
		after, err := decodeListCursor(opts.NextToken)
		if err != nil {
			return nil, "", err
		}

		start = len(infos)

		for i := range infos {
			if order(after, &infos[i]) < 0 {
				start = i
				break
			}
		}
	}

	end := len(infos)
	if opts.MaxResults != nil && start+int(*opts.MaxResults) < end {
		end = start + int(*opts.MaxResults)
	}

	page := infos[start:end]
	if end == len(infos) || len(page) == 0 {
		return page, "", nil
	}

	return page, encodeListCursor(&page[len(page)-1]), nil
}

// matchesSecretFilters reports whether a secret satisfies every ListSecrets
// filter (filters are AND'd, values within a filter OR'd). Matching mirrors the
// real service: name/tag-key/tag-value/primary-region/owning-service are
// case-sensitive prefix matches, description is a case-insensitive prefix
// match, and all tokenizes the value into words and searches every attribute
// case-insensitively.
func matchesSecretFilters(info *driver.SecretInfo, filters []driver.ListSecretFilter) bool {
	for i := range filters {
		if !matchesSecretFilter(info, &filters[i]) {
			return false
		}
	}

	return true
}

func matchesSecretFilter(info *driver.SecretInfo, f *driver.ListSecretFilter) bool {
	if len(f.Values) == 0 {
		return true
	}

	for _, v := range f.Values {
		// A value prefixed with "!" is a negation filter: it matches the secrets
		// the rest of the value does not match.
		if rest, negated := strings.CutPrefix(v, "!"); negated {
			if !secretFieldMatches(info, f.Key, rest) {
				return true
			}

			continue
		}

		if secretFieldMatches(info, f.Key, v) {
			return true
		}
	}

	return false
}

func secretFieldMatches(info *driver.SecretInfo, key, value string) bool {
	switch key {
	case filterName:
		return strings.HasPrefix(info.Name, value)
	case filterDescription:
		return hasPrefixFold(info.Description, value)
	case filterTagKey:
		return anyTagHasPrefix(info.Tags, value, true)
	case filterTagValue:
		return anyTagHasPrefix(info.Tags, value, false)
	case filterPrimaryRegion:
		return strings.HasPrefix(info.PrimaryRegion, value)
	case filterOwningService:
		// OwningService is set only on secrets another AWS service creates and
		// manages; cloudemu never creates such secrets, so every secret's owning
		// service is empty and only an empty prefix matches.
		return value == ""
	case filterAll:
		return matchesAllWords(info, value)
	default:
		// Unreachable for a validated request: unknown keys are rejected first.
		return false
	}
}

func hasPrefixFold(s, prefix string) bool {
	return strings.HasPrefix(strings.ToLower(s), strings.ToLower(prefix))
}

// anyTagHasPrefix reports whether any tag key (matchKey=true) or value begins
// with value (case-sensitive prefix, as the real service does).
func anyTagHasPrefix(tags map[string]string, value string, matchKey bool) bool {
	for k, v := range tags {
		field := v
		if matchKey {
			field = k
		}

		if strings.HasPrefix(field, value) {
			return true
		}
	}

	return false
}

// matchesAllWords implements the 'all' filter key: the value is split into
// words and the secret matches only when every word appears (case-insensitive
// substring) in the name, description, or any tag key/value.
func matchesAllWords(info *driver.SecretInfo, value string) bool {
	for _, w := range strings.Fields(value) {
		if !anyAttrContainsFold(info, w) {
			return false
		}
	}

	return true
}

func anyAttrContainsFold(info *driver.SecretInfo, word string) bool {
	lw := strings.ToLower(word)
	if strings.Contains(strings.ToLower(info.Name), lw) ||
		strings.Contains(strings.ToLower(info.Description), lw) {
		return true
	}

	for k, v := range info.Tags {
		if strings.Contains(strings.ToLower(k), lw) || strings.Contains(strings.ToLower(v), lw) {
			return true
		}
	}

	return false
}
