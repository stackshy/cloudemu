package backup

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// serveList reads the page of a list request, runs list and writes its result.
// The keys are the names of the paging query parameters.
func serveList(
	w http.ResponseWriter, r *http.Request, maxKey, tokenKey string, list func(driver.Page) (map[string]any, string, error),
) {
	page, ok := strictPage(w, r, maxKey, tokenKey)
	if !ok {
		return
	}

	body, next, err := list(page)
	if err != nil {
		writeErr(w, err)

		return
	}

	putString(body, "NextToken", next)
	writeJSON(w, body)
}

// Names of the paging parameters. The audit and restore testing lists use the
// capitalized ones.
const (
	keyMaxResults      = "maxResults"
	keyNextToken       = "nextToken"
	keyAuditMaxResults = "MaxResults"
	keyAuditNextToken  = "NextToken"
)

// wireList converts a page of driver values to their wire form.
func wireList[T any](key string, items []T, wire func(T) map[string]any) map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, wire(it))
	}

	return map[string]any{key: out}
}

// timeParams parses timestamps of a query string.
type timeParams struct {
	query url.Values
	err   error
}

func (t *timeParams) get(key string) time.Time {
	raw := t.query.Get(key)
	if raw == "" {
		return time.Time{}
	}

	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.err = cerrors.New(cerrors.InvalidArgument, "Invalid timestamp: "+key)
	}

	return at
}

// jobFilter reads the filters the job lists share. stateKey is the name of the
// job state parameter.
func jobFilter(w http.ResponseWriter, r *http.Request, stateKey string) (*driver.JobFilter, bool) {
	q := r.URL.Query()
	times := timeParams{query: q}

	f := &driver.JobFilter{
		AccountID:              q.Get("accountId"),
		State:                  q.Get(stateKey),
		ResourceArn:            q.Get("resourceArn"),
		ResourceType:           q.Get("resourceType"),
		MessageCategory:        q.Get("messageCategory"),
		ParentJobID:            q.Get("parentJobId"),
		RestoreTestingPlanArn:  q.Get("restoreTestingPlanArn"),
		VaultName:              q.Get("backupVaultName"),
		DestinationVaultArn:    q.Get("destinationVaultArn"),
		SourceRecoveryPointArn: q.Get("sourceRecoveryPointArn"),

		CreatedAfter:               times.get("createdAfter"),
		CreatedBefore:              times.get("createdBefore"),
		CompleteAfter:              times.get("completeAfter"),
		CompleteBefore:             times.get("completeBefore"),
		RecoveryPointCreatedAfter:  times.get("recoveryPointCreationDateAfter"),
		RecoveryPointCreatedBefore: times.get("recoveryPointCreationDateBefore"),
	}

	return f, checkTimes(w, &times)
}

func checkTimes(w http.ResponseWriter, times *timeParams) bool {
	if times.err != nil {
		writeErr(w, times.err)

		return false
	}

	return true
}

// optionalInt64 reads an integer parameter that may be absent.
func optionalInt64(w http.ResponseWriter, r *http.Request, key string) (*int64, bool) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return nil, true
	}

	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "Invalid "+key+": "+raw))

		return nil, false
	}

	return &n, true
}

// putTime sets key to t in epoch seconds unless t is nil or zero.
func putTime(m map[string]any, key string, t *time.Time) {
	if t != nil && !t.IsZero() {
		m[key] = epochSeconds(*t)
	}
}

func putLifecycle(m map[string]any, key string, lc *driver.Lifecycle) {
	if lc != nil {
		m[key] = toLifecycle(lc)
	}
}

// accountOf returns the account field of an ARN.
func accountOf(arn string) string {
	const accountField = 4

	parts := strings.Split(arn, ":")
	if len(parts) <= accountField {
		return ""
	}

	return parts[accountField]
}
