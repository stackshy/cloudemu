package backup

import (
	"net/http"
	"net/url"
	"strings"
)

// Roots below which AWS Backup is not the only service that could own a path:
// an S3 bucket may have any of these names. They are claimed only for requests
// signed for AWS Backup.
const (
	rootBackupJobs     = "backup-jobs"
	rootCopyJobs       = "copy-jobs"
	rootRestoreJobs    = "restore-jobs"
	rootResources      = "resources"
	rootGlobalSettings = "global-settings"
	rootRegionSettings = "account-settings"
	rootSupportedTypes = "supported-resource-types"
	rootAudit          = "audit"
	rootLegalHolds     = "legal-holds"
	rootRestoreTesting = "restore-testing"
)

// segTemplate is the /backup/template sub-tree.
const segTemplate = "template"

// params are the values of a route's {} segments, in order.
type params []string

// route is one operation. A {} segment of the pattern matches any value.
type route struct {
	method, pattern string
	serve           func(w http.ResponseWriter, r *http.Request, p params)
}

// routes lists the operations that are dispatched by pattern: everything except
// vaults, plans, selections and tags.
func (h *Handler) routes() []route {
	const (
		points     = rootVaults + "/{}/recovery-points"
		frameworks = "audit/frameworks"
		framework  = frameworks + "/{}"
		reports    = "audit/report-plans"
		report     = reports + "/{}"
		testPlans  = "restore-testing/plans"
		testPlan   = testPlans + "/{}"
		selection  = testPlan + "/selections/{}"
	)

	return []route{
		{http.MethodPut, rootBackupJobs, h.startBackupJob},
		{http.MethodGet, rootBackupJobs, h.listBackupJobs},
		{http.MethodGet, rootBackupJobs + "/{}", h.describeBackupJob},
		{http.MethodPost, rootBackupJobs + "/{}", h.stopBackupJob},
		{http.MethodPut, rootCopyJobs, h.startCopyJob},
		{http.MethodGet, rootCopyJobs, h.listCopyJobs},
		{http.MethodGet, rootCopyJobs + "/{}", h.describeCopyJob},
		{http.MethodPut, rootRestoreJobs, h.startRestoreJob},
		{http.MethodGet, rootRestoreJobs, h.listRestoreJobs},
		{http.MethodGet, rootRestoreJobs + "/{}", h.describeRestoreJob},
		{http.MethodGet, rootRestoreJobs + "/{}/metadata", h.getRestoreJobMetadata},

		{http.MethodGet, points, h.listVaultRecoveryPoints},
		{http.MethodGet, points + "/{}", h.describeRecoveryPoint},
		{http.MethodDelete, points + "/{}", h.deleteRecoveryPoint},
		{http.MethodPost, points + "/{}", h.updateRecoveryPointLifecycle},
		{http.MethodGet, points + "/{}/restore-metadata", h.getRestoreMetadata},
		{http.MethodGet, rootVaults + "/{}/resources", h.listVaultProtectedResources},
		{http.MethodGet, rootResources, h.listProtectedResources},
		{http.MethodGet, rootResources + "/{}", h.describeProtectedResource},
		{http.MethodGet, rootResources + "/{}/recovery-points", h.listResourceRecoveryPoints},
		{http.MethodGet, rootResources + "/{}/restore-jobs", h.listResourceRestoreJobs},
		{http.MethodGet, rootSupportedTypes, h.getSupportedResourceTypes},

		{http.MethodGet, rootGlobalSettings, h.describeGlobalSettings},
		{http.MethodPut, rootGlobalSettings, h.updateGlobalSettings},
		{http.MethodGet, rootRegionSettings, h.describeRegionSettings},
		{http.MethodPut, rootRegionSettings, h.updateRegionSettings},

		{http.MethodPost, frameworks, h.createFramework},
		{http.MethodGet, frameworks, h.listFrameworks},
		{http.MethodGet, framework, h.describeFramework},
		{http.MethodPut, framework, h.updateFramework},
		{http.MethodDelete, framework, h.deleteFramework},
		{http.MethodPost, reports, h.createReportPlan},
		{http.MethodGet, reports, h.listReportPlans},
		{http.MethodGet, report, h.describeReportPlan},
		{http.MethodPut, report, h.updateReportPlan},
		{http.MethodDelete, report, h.deleteReportPlan},

		{http.MethodPost, rootLegalHolds, h.createLegalHold},
		{http.MethodGet, rootLegalHolds, h.listLegalHolds},
		{http.MethodGet, rootLegalHolds + "/{}", h.getLegalHold},
		{http.MethodDelete, rootLegalHolds + "/{}", h.cancelLegalHold},
		{http.MethodGet, rootLegalHolds + "/{}/recovery-points", h.listLegalHoldRecoveryPoints},

		{http.MethodPut, testPlans, h.createRestoreTestingPlan},
		{http.MethodGet, testPlans, h.listRestoreTestingPlans},
		{http.MethodGet, testPlan, h.getRestoreTestingPlan},
		{http.MethodPut, testPlan, h.updateRestoreTestingPlan},
		{http.MethodDelete, testPlan, h.deleteRestoreTestingPlan},
		{http.MethodPut, testPlan + "/selections", h.createRestoreTestingSelection},
		{http.MethodGet, testPlan + "/selections", h.listRestoreTestingSelections},
		{http.MethodGet, selection, h.getRestoreTestingSelection},
		{http.MethodPut, selection, h.updateRestoreTestingSelection},
		{http.MethodDelete, selection, h.deleteRestoreTestingSelection},

		{http.MethodPost, "backup/template/json/toPlan", h.getPlanFromJSON},
		{http.MethodGet, "backup/plans/{}/toTemplate", h.exportPlanTemplate},
	}
}

// match returns the pattern's {} values when segs fits it.
func (rt *route) match(segs []string) (params, bool) {
	want := strings.Split(rt.pattern, "/")
	if len(want) != len(segs) {
		return nil, false
	}

	var p params

	for i, s := range want {
		switch s {
		case "{}":
			p = append(p, segs[i])
		case segs[i]:
		default:
			return nil, false
		}
	}

	return p, true
}

// serveRoute dispatches a request to the operation its method and path name. It
// reports false when no pattern fits the path.
func (h *Handler) serveRoute(w http.ResponseWriter, r *http.Request) bool {
	segs := splitEscapedPath(r)
	known := false

	table := h.routes()
	for i := range table {
		p, ok := table[i].match(segs)
		if !ok {
			continue
		}

		if table[i].method == r.Method {
			table[i].serve(w, r, p)

			return true
		}

		known = true
	}

	if known {
		methodNotAllowed(w)
	}

	return known
}

// splitEscapedPath splits the path before decoding it, so an ARN whose resource
// part holds slashes stays one segment.
func splitEscapedPath(r *http.Request) []string {
	segs := splitPath(r.URL.EscapedPath())

	for i, s := range segs {
		if u, err := url.PathUnescape(s); err == nil {
			segs[i] = u
		}
	}

	return segs
}
