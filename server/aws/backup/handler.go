// Package backup implements the AWS Backup control-plane API (restJson1,
// backup-2018-11-15) as a server.Handler. Point the real
// aws-sdk-go-v2/service/backup client (or the `aws backup` CLI, or the
// aws_backup_vault / aws_backup_plan / aws_backup_selection Terraform
// resources) at a Server registered with this handler and the vault, plan,
// selection, Vault Lock, access-policy, notification and tagging operations
// work end-to-end against an in-memory driver.
//
// So do backup, copy and restore jobs, recovery points, protected resources,
// account settings, legal holds, frameworks, report plans and restore testing
// plans.
//
// AWS Backup routes by HTTP verb + path (e.g. PUT /backup-vaults/{name},
// POST /backup/plans, PUT /backup-jobs); there is no X-Amz-Target header and no
// version prefix. The routes claim the /backup-vaults and /backup/plans trees
// (distinctive to AWS Backup). The other roots, such as /resources, could be S3
// buckets, so they are claimed only for requests signed for AWS Backup, and the
// shared /tags and /untag paths for those or for a Backup (:backup:) ARN.
package backup

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Path roots at the service root.
const (
	rootVaults = "backup-vaults"
	rootBackup = "backup"
	rootTags   = "tags"
	rootUntag  = "untag"
)

// segPlans/segSelections/segVersions are sub-path segments below /backup.
const (
	segPlans      = "plans"
	segSelections = "selections"
	segVersions   = "versions"
)

// Vault sub-resource segments.
const (
	subAccessPolicy  = "access-policy"
	subNotifications = "notification-configuration"
	subVaultLock     = "vault-lock"
)

// arnMarker scopes the shared /tags and /untag roots to AWS Backup ARNs.
const arnMarker = ":backup:"

// Handler serves AWS Backup requests against a driver.
type Handler struct {
	backup driver.Backup
}

// New returns an AWS Backup handler backed by d.
func New(d driver.Backup) *Handler {
	return &Handler{backup: d}
}

// signingName is the SigV4 signing name of the service.
const signingName = "backup"

// Routes declares the AWS Backup REST API. /tags and /untag are shared with
// other services and the roots of signedRoot with S3 bucket names, so those
// calls are a predicate the router tries in declared order.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(awsjson.REST(errorTable()), []server.Route{
		{Service: signingName, Match: server.Match{Template: "/" + rootVaults + "/**"}, Owns: claimsRequest},
		{Service: signingName, Match: server.Match{Template: "/" + rootBackup + "/" + segPlans + "/**"}, Owns: claimsRequest},
		{Service: signingName, Owns: claimsRequest},
	})
}

// claimsRequest reports whether r is a request this handler serves. The
// /backup-vaults and /backup/plans trees are distinctive to Backup. Every other
// root is shared with S3 bucket names or other restJson1 services, so it takes a
// request signed for Backup; /tags and /untag are also claimed for Backup ARNs.
func claimsRequest(r *http.Request) bool {
	segs := splitPath(r.URL.Path)
	if len(segs) == 0 {
		return false
	}

	hasSub := len(segs) > 1
	signed := signedForBackup(r)

	switch segs[0] {
	case rootVaults:
		return true
	case rootBackup:
		return hasSub && (segs[1] == segPlans || (signed && segs[1] == segTemplate))
	case rootTags, rootUntag:
		return hasSub && tagsBackup(r)
	default:
		return signed && signedRoot(segs[0])
	}
}

func signedForBackup(r *http.Request) bool {
	return sigv4.Service(r) == signingName
}

// tagsBackup reports whether a /tags or /untag request is for AWS Backup.
func tagsBackup(r *http.Request) bool {
	return signedForBackup(r) || strings.Contains(r.URL.Path, arnMarker)
}

// signedRoot reports whether a root is one of those claimed only for requests
// signed for AWS Backup.
func signedRoot(root string) bool {
	switch root {
	case rootBackupJobs, rootCopyJobs, rootRestoreJobs, rootResources, rootGlobalSettings, rootRegionSettings,
		rootSupportedTypes, rootAudit, rootLegalHolds, rootRestoreTesting:
		return true
	default:
		return false
	}
}

// ServeHTTP dispatches an AWS Backup request on its path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.serveRoute(w, r) {
		return
	}

	segs := splitPath(r.URL.Path)
	if len(segs) == 0 {
		notFoundPath(w, r.URL.Path)

		return
	}

	switch segs[0] {
	case rootVaults:
		h.serveVaults(w, r, segs[1:])
	case rootBackup:
		h.serveBackup(w, r, segs[1:])
	case rootTags:
		h.serveTags(w, r, segs[1:])
	case rootUntag:
		h.serveUntag(w, r, segs[1:])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

// serveBackup routes the /backup/plans tree.
func (h *Handler) serveBackup(w http.ResponseWriter, r *http.Request, rest []string) {
	if len(rest) == 0 || rest[0] != segPlans {
		notFoundPath(w, r.URL.Path)

		return
	}

	h.servePlans(w, r, rest[1:])
}

// splitPath splits a URL path into its segments.
func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}

	return strings.Split(p, "/")
}

// pageFromQuery reads maxResults/nextToken from the query string.
func pageFromQuery(r *http.Request) driver.Page {
	q := r.URL.Query()

	return driver.Page{
		NextToken:  q.Get("nextToken"),
		MaxResults: atoiDefault(q.Get("maxResults")),
	}
}

// atoiDefault parses s as an int32, returning 0 when s is empty or invalid.
func atoiDefault(s string) int32 {
	if s == "" {
		return 0
	}

	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > math.MaxInt32 {
		return 0
	}

	return int32(n) //nolint:gosec // explicitly range-checked against math.MaxInt32 above; gosec's G109 can't see the guard.
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return rootBackup }
