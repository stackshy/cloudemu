// Package backup provides an in-memory mock of the AWS Backup control plane:
// backup vaults (with access policy, event notifications and Vault Lock),
// backup plans (with rule bodies and version history) and backup selections.
//
// Backup, copy and restore jobs act on the emulated resources through the wired
// ResourceBackends: a backup takes the service's own snapshot and a restore
// creates a new resource from it. Plan schedules never start jobs.
//
// Computed fields (vault and plan ARNs, plan id, per-version VersionId,
// selection id and creation timestamps) are minted once at create and stored,
// so repeated reads never drift. Rule, lifecycle, copy-action and
// selection-condition blocks round-trip verbatim. Vault Lock is a state
// machine: a lock created with ChangeableForDays (COMPLIANCE mode) fixes a
// future LockDate and becomes immutable once that date passes; a lock without
// one (GOVERNANCE mode) can be changed or removed at any time.
package backup

import (
	"crypto/rand"
	"encoding/base64"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.Backup.
var _ driver.Backup = (*Mock)(nil)

// defaultMaxResults caps a page when the caller requests none.
const defaultMaxResults = 100

// maxPageResults is the largest MaxResults the service model allows.
const maxPageResults = 1000

// versionIDBytes is the random byte count behind a base64-encoded VersionId.
const versionIDBytes = 24

// ARN resource-kind markers and the service name.
const (
	serviceName = "backup"
	kindVault   = "backup-vault"
	kindPlan    = "backup-plan"

	kindRecoveryPoint   = "recovery-point"
	kindLegalHold       = "legal-hold"
	kindFramework       = "framework"
	kindReportPlan      = "report-plan"
	kindRestoreTestPlan = "restore-testing-plan"
)

// Mock is an in-memory implementation of the AWS Backup control plane. Vaults
// are keyed by name, plans by plan id, selections by selection id, jobs and
// legal holds by id, recovery points by ARN, and the rest by name.
type Mock struct {
	// mu makes every read-modify-write of the stores atomic. It is never held
	// while calling another service or another Region's mock.
	mu sync.RWMutex

	vaults     *memstore.Store[driver.Vault]
	plans      *memstore.Store[driver.Plan]
	selections *memstore.Store[driver.Selection]

	points      *memstore.Store[pointRecord]
	backupJobs  *memstore.Store[backupJobRecord]
	copyJobs    *memstore.Store[copyJobRecord]
	restoreJobs *memstore.Store[restoreJobRecord]
	holds       *memstore.Store[driver.LegalHold]
	frameworks  *memstore.Store[driver.Framework]
	reportPlans *memstore.Store[driver.ReportPlan]
	testPlans   *memstore.Store[driver.RestoreTestingPlan]
	testSels    *memstore.Store[driver.RestoreTestingSelection]
	region      *memstore.Cell[driver.RegionSettings]
	// global is this Region's copy of the account-wide settings, which Account
	// keeps the same in every Region. Settings is nil until the first update.
	global *memstore.Cell[driver.GlobalSettings]

	account    Account
	backends   map[string]ResourceBackend
	events     awsevents.Emitter
	monitoring mondriver.Monitoring
	sns        SNSPublisher
	opts       *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new AWS Backup mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	m := &Mock{
		writes:      writes,
		vaults:      memstore.New[driver.Vault](counted),
		plans:       memstore.New[driver.Plan](counted),
		selections:  memstore.New[driver.Selection](counted),
		points:      memstore.New[pointRecord](counted),
		backupJobs:  memstore.New[backupJobRecord](counted),
		copyJobs:    memstore.New[copyJobRecord](counted),
		restoreJobs: memstore.New[restoreJobRecord](counted),
		holds:       memstore.New[driver.LegalHold](counted),
		frameworks:  memstore.New[driver.Framework](counted),
		reportPlans: memstore.New[driver.ReportPlan](counted),
		testPlans:   memstore.New[driver.RestoreTestingPlan](counted),
		testSels:    memstore.New[driver.RestoreTestingSelection](counted),
		region:      memstore.NewCell(defaultRegionSettings(), counted),
		global:      memstore.NewCell(driver.GlobalSettings{}, counted),
		backends:    map[string]ResourceBackend{},
		opts:        opts,
	}

	m.JoinAccount(NewAccount())

	return m
}

func (m *Mock) now() time.Time {
	return m.opts.Clock.Now().UTC()
}

// arn mints the ARN of a resource of the given kind.
func (m *Mock) arn(kind, id string) string {
	return idgen.AWSARN(serviceName, m.opts.Region, m.opts.AccountID, kind+":"+id)
}

// vaultARN mints the stable ARN reported for a backup vault.
func (m *Mock) vaultARN(name string) string {
	return m.arn(kindVault, name)
}

// planARN mints the stable ARN reported for a backup plan.
func (m *Mock) planARN(id string) string {
	return m.arn(kindPlan, id)
}

// mintVersionID returns a fresh base64-encoded VersionId. AWS Backup VersionIds
// are random, immutable, UTF-8 strings; the mock draws random bytes and encodes
// them, falling back to a counter-derived value if the random source fails so
// the value is always non-empty and unique.
func mintVersionID() string {
	b := make([]byte, versionIDBytes)
	if _, err := rand.Read(b); err != nil {
		return base64.StdEncoding.EncodeToString([]byte(idgen.GenerateID("v")))
	}

	return base64.StdEncoding.EncodeToString(b)
}

// resourceRefFromARN splits an AWS Backup ARN into its resource kind and key. A
// vault ARN of the form arn:aws:backup:{region}:{acct}:backup-vault:{name} yields
// (backup-vault, name).
func resourceRefFromARN(arn string) (kind, key string) {
	a, ok := parseARN(arn)
	if !ok || a.service != serviceName {
		return "", ""
	}

	kind, key, _ = strings.Cut(a.resource, ":")

	return kind, key
}

// checkPage rejects a MaxResults outside the range the service model allows. A
// zero MaxResults means the caller sent none.
func checkPage(page driver.Page) error {
	if page.MaxResults < 0 || page.MaxResults > maxPageResults {
		return invalidParam("maxResults must be between 1 and %d", maxPageResults)
	}

	return nil
}

// pageOf returns one page of all and the token of the next one.
func pageOf[T any](all []T, page driver.Page) (items []T, nextToken string, err error) {
	err = checkPage(page)
	if err != nil {
		return nil, "", err
	}

	start, end, next, err := paginate(len(all), page)
	if err != nil {
		return nil, "", err
	}

	return all[start:end], next, nil
}

// paginate returns the offset window and next token for a slice of length n,
// honoring an opaque numeric offset token. A token this mock did not issue is
// rejected with InvalidParameterValueException.
func paginate(n int, page driver.Page) (start, end int, next string, err error) {
	start, err = decodeToken(page.NextToken)
	if err != nil {
		return 0, 0, "", err
	}

	if start > n {
		start = n
	}

	limit := int(page.MaxResults)
	if limit <= 0 {
		limit = defaultMaxResults
	}

	end = start + limit
	if end >= n {
		return start, n, "", nil
	}

	return start, end, encodeToken(end), nil
}

func encodeToken(offset int) string {
	return strconv.Itoa(offset)
}

func decodeToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}

	n, err := strconv.Atoi(token)
	if err != nil || n < 0 {
		return 0, invalidParam("Invalid NextToken: %s", token)
	}

	return n, nil
}

// --- deep-copy helpers: reads must never alias stored state ---

func copyTags(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}

	// Keep an empty list distinct from nil so an explicit [] round-trips.
	out := make([]string, len(in))
	copy(out, in)

	return out
}

func copyInt64(in *int64) *int64 {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func copyBool(in *bool) *bool {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func copyTime(in *time.Time) *time.Time {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func copyLifecycle(in *driver.Lifecycle) *driver.Lifecycle {
	if in == nil {
		return nil
	}

	return &driver.Lifecycle{
		MoveToColdStorageAfterDays:          copyInt64(in.MoveToColdStorageAfterDays),
		DeleteAfterDays:                     copyInt64(in.DeleteAfterDays),
		OptInToArchiveForSupportedResources: copyBool(in.OptInToArchiveForSupportedResources),
	}
}

func copyCopyActions(in []driver.CopyAction) []driver.CopyAction {
	if in == nil {
		return nil
	}

	out := make([]driver.CopyAction, len(in))
	for i := range in {
		out[i] = driver.CopyAction{
			DestinationBackupVaultArn: in[i].DestinationBackupVaultArn,
			Lifecycle:                 copyLifecycle(in[i].Lifecycle),
		}
	}

	return out
}

func copyRules(in []driver.Rule) []driver.Rule {
	if in == nil {
		return nil
	}

	out := make([]driver.Rule, len(in))

	for i := range in {
		r := in[i]
		r.Lifecycle = copyLifecycle(in[i].Lifecycle)
		r.RecoveryPointTags = copyTags(in[i].RecoveryPointTags)
		r.CopyActions = copyCopyActions(in[i].CopyActions)
		r.StartWindowMinutes = copyInt64(in[i].StartWindowMinutes)
		r.CompletionWindowMinutes = copyInt64(in[i].CompletionWindowMinutes)
		r.EnableContinuousBackup = copyBool(in[i].EnableContinuousBackup)
		out[i] = r
	}

	return out
}

func copyAdvancedSettings(in []driver.AdvancedBackupSetting) []driver.AdvancedBackupSetting {
	if in == nil {
		return nil
	}

	out := make([]driver.AdvancedBackupSetting, len(in))
	for i := range in {
		out[i] = driver.AdvancedBackupSetting{
			ResourceType:  in[i].ResourceType,
			BackupOptions: copyTags(in[i].BackupOptions),
		}
	}

	return out
}

func copyPlanBody(in *driver.PlanBody) driver.PlanBody {
	return driver.PlanBody{
		BackupPlanName:         in.BackupPlanName,
		Rules:                  copyRules(in.Rules),
		AdvancedBackupSettings: copyAdvancedSettings(in.AdvancedBackupSettings),
	}
}

func copyVersions(in []driver.PlanVersion) []driver.PlanVersion {
	out := make([]driver.PlanVersion, len(in))
	for i := range in {
		out[i] = driver.PlanVersion{
			VersionID:    in[i].VersionID,
			CreationDate: in[i].CreationDate,
			Body:         copyPlanBody(&in[i].Body),
		}
	}

	return out
}

// copyPlan returns an alias-free copy of a plan.
func copyPlan(p *driver.Plan) driver.Plan {
	out := *p
	out.Tags = copyTags(p.Tags)
	out.Versions = copyVersions(p.Versions)

	return out
}

func copyConditionParams(in []driver.ConditionParameter) []driver.ConditionParameter {
	if in == nil {
		return nil
	}

	return append([]driver.ConditionParameter(nil), in...)
}

func copyConditions(in *driver.Conditions) *driver.Conditions {
	if in == nil {
		return nil
	}

	return &driver.Conditions{
		StringEquals:    copyConditionParams(in.StringEquals),
		StringLike:      copyConditionParams(in.StringLike),
		StringNotEquals: copyConditionParams(in.StringNotEquals),
		StringNotLike:   copyConditionParams(in.StringNotLike),
	}
}

func copySelectionBody(in *driver.SelectionBody) driver.SelectionBody {
	out := *in
	out.Resources = copyStrings(in.Resources)
	out.NotResources = copyStrings(in.NotResources)
	out.Conditions = copyConditions(in.Conditions)

	if in.ListOfTags != nil {
		out.ListOfTags = append([]driver.ConditionTag(nil), in.ListOfTags...)
	}

	return out
}

// copySelection returns an alias-free copy of a selection.
func copySelection(s *driver.Selection) driver.Selection {
	out := *s
	out.Body = copySelectionBody(&s.Body)

	return out
}

// copyVault returns an alias-free copy of a vault.
func copyVault(v *driver.Vault) driver.Vault {
	out := *v
	out.Tags = copyTags(v.Tags)
	out.BackupVaultEvents = copyStrings(v.BackupVaultEvents)
	out.MinRetentionDays = copyInt64(v.MinRetentionDays)
	out.MaxRetentionDays = copyInt64(v.MaxRetentionDays)
	out.LockDate = copyTime(v.LockDate)

	return out
}

// Limits the AWS Backup API reference documents.
const (
	minStartWindowMinutes = 60
	maxWindowMinutes      = 52_560_000
	defaultStartWindow    = 8 * time.Hour
	defaultCompleteWindow = 7 * hoursPerDay * time.Hour

	minWarmDays      = 1
	minColdDays      = 90
	maxRetentionDays = 36_500
	// removeLifecycle in a lifecycle member means never: an update clears the
	// member, and a new recovery point is made without it.
	removeLifecycle = -1
)

var roleARNPattern = regexp.MustCompile(`^arn:aws[a-z-]*:iam::\d{12}:role/.+$`)

// orEmpty returns in, or an empty value when a Go caller passed nil.
func orEmpty[T any](in *T) *T {
	if in == nil {
		return new(T)
	}

	return in
}

func validateRoleARN(arn string) error {
	if !roleARNPattern.MatchString(arn) {
		return invalidParam("Invalid IAM role ARN: %s", arn)
	}

	return nil
}

// requireParams takes name, value pairs and rejects the first empty value.
func requireParams(pairs ...string) error {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return missingParam(pairs[i] + " is required")
		}
	}

	return nil
}

// firstError returns the first error that is not nil.
func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	return nil
}

func validateWindows(start, complete *int64) error {
	if start != nil && (*start < minStartWindowMinutes || *start > maxWindowMinutes) {
		return invalidParam("StartWindowMinutes must be between %d and %d", minStartWindowMinutes, maxWindowMinutes)
	}

	if complete != nil && (*complete < 1 || *complete > maxWindowMinutes) {
		return invalidParam("CompleteWindowMinutes must be between 1 and %d", maxWindowMinutes)
	}

	return nil
}

// dayCount returns a lifecycle member, with an absent one as removeLifecycle.
func dayCount(d *int64) int64 {
	if d == nil {
		return removeLifecycle
	}

	return *d
}

// validateLifecycle checks a lifecycle's day counts. A recovery point has to
// stay in cold storage for at least 90 days.
func validateLifecycle(lc *driver.Lifecycle) error {
	if lc == nil {
		return nil
	}

	move, del := lc.MoveToColdStorageAfterDays, lc.DeleteAfterDays

	for _, d := range []int64{dayCount(move), dayCount(del)} {
		if d != removeLifecycle && (d < minWarmDays || d > maxRetentionDays) {
			return invalidParam("Lifecycle days must be between %d and %d", minWarmDays, maxRetentionDays)
		}
	}

	if dayCount(move) == removeLifecycle || dayCount(del) == removeLifecycle {
		return nil
	}

	if *del < *move+minColdDays {
		return invalidParam("DeleteAfterDays must be at least %d days after MoveToColdStorageAfterDays", minColdDays)
	}

	return nil
}

// retentionViolation says why a vault's Vault Lock rejects a lifecycle, or "".
// A recovery point without DeleteAfterDays is kept forever.
func retentionViolation(v *driver.Vault, lc *driver.Lifecycle) string {
	if !v.Locked {
		return ""
	}

	days := int64(removeLifecycle)
	if lc != nil {
		days = dayCount(lc.DeleteAfterDays)
	}

	forever := days == removeLifecycle

	if v.MinRetentionDays != nil && !forever && days < *v.MinRetentionDays {
		return "The retention period is shorter than the minimum retention period of the backup vault " + v.Name
	}

	if v.MaxRetentionDays != nil && (forever || days > *v.MaxRetentionDays) {
		return "The retention period is longer than the maximum retention period of the backup vault " + v.Name
	}

	return ""
}
