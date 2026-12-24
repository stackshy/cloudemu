package spanner

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Cloud SQL Admin v1 serves the same /v1/projects/{p}/instances[/{i}[/databases]]
// paths. When both are mounted, Spanner claims a list only when it is hinted,
// paged the Spanner way, or Spanner owns an instance in the project, and an item
// only when it owns the instance or the path shape exists only on Spanner.
// Paths below an instance that only Cloud SQL has are never Spanner's.

const (
	pageSizeParam   = "pageSize"   // Spanner's page size
	maxResultsParam = "maxResults" // Cloud SQL's page size
)

// SetSharedPath turns on the shared instances rules. Off (the default),
// Spanner claims every instance list, as a standalone server must.
func (h *Handler) SetSharedPath() { h.shared = true }

// matchesSharedList decides GET /v1/projects/{p}/instances.
func (h *Handler) matchesSharedList(r *http.Request, project string) bool {
	if !h.shared || sharedpath.Is(r, sharedpath.Spanner) || r.URL.Query().Has(pageSizeParam) {
		return true
	}

	// maxResults is a Cloud SQL list, even when Spanner owns an instance here.
	if r.URL.Query().Has(maxResultsParam) {
		return false
	}

	all, err := h.db.ListInstances(r.Context(), project)

	return err == nil && len(all) > 0
}

// spannerOnlySub reports whether the path below instances/{i} exists only on
// Spanner. parts is the path below /v1/projects/.
func spannerOnlySub(r *http.Request, parts []string) bool {
	const idxInstance, idxSub, idxDBSub = 2, 3, 5

	if strings.Contains(parts[idxInstance], ":") {
		return true // instances/{i}:verb
	}

	if len(parts) <= idxSub {
		return false
	}

	switch {
	case spannerOnlySegment(parts[idxSub]):
		return true
	case parts[idxSub] != segDatabases:
		return false
	}

	if len(parts) > idxDBSub {
		switch strings.SplitN(parts[idxDBSub], ":", 2)[0] { //nolint:mnd // seg[:verb]
		case segDdl, "sessions", segOperations, "databaseRoles", "backupSchedules", "scans":
			return true
		}
	}

	return len(parts) == idxSub+1 && r.Method == http.MethodPost && bodyHasCreateStatement(r)
}

// spannerOnlySegment reports whether seg, the collection right below
// instances/{i}, exists on Spanner but not on Cloud SQL.
func spannerOnlySegment(seg string) bool {
	switch seg {
	case segOperations, segBackups, segBackupsCopy, segBackupOps, segDatabaseOps,
		"instancePartitions", segPartitionOps, segDatabasesRestore:
		return true
	}

	return false
}

// spannerShape reports whether the path below /v1/projects/ has a shape Spanner
// serves under instances/{i}. Cloud SQL's own sub-resources (users, sslCerts,
// connectSettings, restart, ...) do not, so they reach Cloud SQL even when a
// Spanner instance has the same ID.
func spannerShape(parts []string) bool {
	const idxInstance, idxSub = 2, 3

	if len(parts) <= idxSub || strings.Contains(parts[idxInstance], ":") {
		return true
	}

	return parts[idxSub] == segDatabases || spannerOnlySegment(parts[idxSub])
}

// bodyHasCreateStatement reports whether a databases POST body is a Spanner
// CreateDatabaseRequest. The body is restored.
func bodyHasCreateStatement(r *http.Request) bool {
	if r.Body == nil {
		return false
	}

	raw, err := wire.PeekBody(r, maxBodyBytes)

	if err != nil {
		return false
	}

	var probe struct {
		CreateStatement string `json:"createStatement"`
	}

	return json.Unmarshal(raw, &probe) == nil && probe.CreateStatement != ""
}
