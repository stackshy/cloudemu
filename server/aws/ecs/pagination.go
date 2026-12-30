package ecs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

// paginateARNs applies ECS maxResults/nextToken to an ARN list in ascending
// order.
func paginateARNs(
	w http.ResponseWriter, arns []string, maxResults int, nextToken string,
) (items []string, next string, ok bool) {
	return paginateBy(w, arns, func(arn string) []string { return []string{arn} }, pagination.Ascending, maxResults, nextToken)
}

// paginateBy applies ECS maxResults/nextToken to an ARN list in the order cmp
// gives the positions of its items. It writes an InvalidParameterException and returns
// ok=false on a malformed token.
func paginateBy(
	w http.ResponseWriter, arns []string, pos func(string) []string, cmp func(a, b []string) int, maxResults int, nextToken string,
) (items []string, next string, ok bool) {
	page, err := pagination.KeyedPage(arns, pos, cmp, nextToken, maxResults)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "invalid nextToken: "+err.Error()))

		return nil, "", false
	}

	return page.Items, page.NextPageToken, true
}

// listResponse builds an ECS list response body under arnKey, adding nextToken
// only when there are more results (real ECS omits it on the last page). arns
// is normalized to a non-nil (possibly empty) slice: real ECS always returns an
// array for a List op, never null, and internal/pagination.KeyedPage returns a
// nil Items slice for an empty result, which encoding/json would otherwise
// render as "null" instead of "[]" and break any caller (e.g. boto3) that
// iterates the field unconditionally.
func listResponse(arnKey string, arns []string, nextToken string) map[string]any {
	if arns == nil {
		arns = []string{}
	}

	out := map[string]any{arnKey: arns}
	if nextToken != "" {
		out["nextToken"] = nextToken
	}

	return out
}
