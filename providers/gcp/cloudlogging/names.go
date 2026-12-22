package cloudlogging

import (
	"context"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
)

const (
	projectsKind   = "projects"
	projectsPrefix = projectsKind + "/"
)

// parentKind reports whether s names a resource container kind.
func parentKind(s string) bool {
	switch s {
	case projectsKind, "organizations", "folders", "billingAccounts":
		return true
	default:
		return false
	}
}

// parentName is the resource name of a parent ("p1" -> "projects/p1").
func parentName(parent string) string {
	if strings.Contains(parent, "/") {
		return parent
	}

	return projectsPrefix + parent
}

// parentOf turns a resource name container into a parent: the bare project id,
// or "{kind}/{id}" for the other kinds.
func parentOf(kind, id string) string {
	if kind == projectsKind {
		return id
	}

	return kind + "/" + id
}

// storeProject is the store project of a parent. Store keys use "/" as their
// separator, so the non-project kinds are stored as "{kind}:{id}".
func storeProject(parent string) string {
	return strings.ReplaceAll(parent, "/", ":")
}

func parentContext(ctx context.Context, parent string) context.Context {
	return projectctx.WithProject(ctx, storeProject(parent))
}

// splitLogName parses "{kind}/{id}/logs/{LOG_ID}" with a URL encoded LOG_ID.
func splitLogName(name string) (parent, logID string, ok bool) {
	const segments = 4

	parts := strings.SplitN(name, "/", segments)
	if len(parts) != segments || !parentKind(parts[0]) || parts[1] == "" || parts[2] != "logs" || parts[3] == "" {
		return "", "", false
	}

	id, err := url.PathUnescape(parts[3])
	if err != nil {
		return "", "", false
	}

	return parentOf(parts[0], parts[1]), id, true
}

// logName builds the resource name of a log.
func logName(parent, logID string) string {
	return parentName(parent) + "/logs/" + url.PathEscape(logID)
}

// logIDOf returns the decoded LOG_ID of a log resource name.
func logIDOf(name string) string {
	_, id, _ := splitLogName(name)

	return id
}
