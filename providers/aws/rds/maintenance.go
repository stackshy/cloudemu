package rds

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	minutesPerHour              = 60
	hoursPerDay                 = 24
	daysPerWeek                 = 7
	minutesPerDay               = hoursPerDay * minutesPerHour
	minutesPerWeek              = daysPerWeek * minutesPerDay
	minMaintenanceWindowMinutes = 30
	maintWindowParts            = 2
	maintEndpointParts          = 3
	backupTimeParts             = 2
	maintTimeFieldWidth         = 2
	maxHour                     = 23
	maxMinute                   = 59
	slotStepMinutes             = 30
	slotsPerDay                 = minutesPerDay / slotStepMinutes
	prevWeekOffset              = -1

	maintActionCACertRotation = "ca-certificate-rotation"
	maintActionDBUpgrade      = "db-upgrade"
	maintActionHardware       = "hardware-maintenance"
	maintActionOSUpgrade      = "os-upgrade"
	maintActionSystemUpdate   = "system-update"

	optInImmediate       = "immediate"
	optInNextMaintenance = "next-maintenance"
	optInUndo            = "undo-opt-in"

	maintKindInstance = "instance"
	maintKindCluster  = "cluster"

	filterMaintInstanceID = "db-instance-id"
	filterMaintClusterID  = "db-cluster-id"
)

// Documented Amazon RDS maintenance-window rules and API references:
//   - Maintenance windows (UTC ddd:hh24:mi-ddd:hh24:mi, minimum 30 minutes,
//     may wrap across Saturday->Sunday):
//     https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/USER_UpgradeDBInstance.Maintenance.html
//   - ModifyDBInstance / ModifyDBCluster / DescribePendingMaintenanceActions /
//     ApplyPendingMaintenanceAction:
//     https://docs.aws.amazon.com/AmazonRDS/latest/APIReference/API_ModifyDBInstance.html
//     https://docs.aws.amazon.com/AmazonRDS/latest/APIReference/API_ModifyDBCluster.html
//     https://docs.aws.amazon.com/AmazonRDS/latest/APIReference/API_DescribePendingMaintenanceActions.html
//     https://docs.aws.amazon.com/AmazonRDS/latest/APIReference/API_ApplyPendingMaintenanceAction.html

var _ rdsdriver.PendingMaintenanceActions = (*Mock)(nil)

type maintenanceWindow struct {
	startMin int
	durMin   int
}

type backupWindow struct {
	startMin int
	durMin   int
}

// pendingModEntry tracks the scheduled PreferredMaintenanceWindow start for
// user-initiated PendingModifiedValues (separate from PendingMaintenanceActions).
type pendingModEntry struct {
	ResourceARN string    `json:"resourceArn"`
	ResourceID  string    `json:"resourceId"`
	Kind        string    `json:"kind"`
	ApplyAt     time.Time `json:"applyAt"`
}

// pendingMaintenanceEntry tracks one AWS-scheduled pending maintenance action
// (e.g. system-update, db-upgrade, os-upgrade, ca-certificate-rotation).
type pendingMaintenanceEntry struct {
	ResourceARN string    `json:"resourceArn"`
	ResourceID  string    `json:"resourceId"`
	Kind        string    `json:"kind"`
	Action      string    `json:"action"`
	Description string    `json:"description"`
	OptInStatus string    `json:"optInStatus,omitempty"`
	ApplyAt     time.Time `json:"applyAt"`
	AutoAfter   time.Time `json:"autoAfter"`
	ForcedApply time.Time `json:"forcedApply,omitempty"`
}

func weekdayIndex(day string) (int, bool) {
	switch strings.ToLower(day) {
	case "sun":
		return int(time.Sunday), true
	case "mon":
		return int(time.Monday), true
	case "tue":
		return int(time.Tuesday), true
	case "wed":
		return int(time.Wednesday), true
	case "thu":
		return int(time.Thursday), true
	case "fri":
		return int(time.Friday), true
	case "sat":
		return int(time.Saturday), true
	default:
		return 0, false
	}
}

func parseClockHM(hourStr, minStr string) (hour, minute int, err error) {
	if len(hourStr) != maintTimeFieldWidth || len(minStr) != maintTimeFieldWidth {
		return 0, 0, cerrors.Newf(cerrors.InvalidArgument, "invalid time %q:%q in maintenance window", hourStr, minStr)
	}

	hour, err = strconv.Atoi(hourStr)
	if err != nil || hour < 0 || hour > maxHour {
		return 0, 0, cerrors.Newf(cerrors.InvalidArgument, "invalid hour %q in maintenance window", hourStr)
	}

	minute, err = strconv.Atoi(minStr)
	if err != nil || minute < 0 || minute > maxMinute {
		return 0, 0, cerrors.Newf(cerrors.InvalidArgument, "invalid minute %q in maintenance window", minStr)
	}

	return hour, minute, nil
}

func parseMaintenanceEndpoint(part string) (int, error) {
	fields := strings.Split(part, ":")
	if len(fields) != maintEndpointParts {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid maintenance window endpoint %q", part)
	}

	day, ok := weekdayIndex(fields[0])
	if !ok {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid weekday %q in maintenance window", fields[0])
	}

	hour, minute, err := parseClockHM(fields[1], fields[2])
	if err != nil {
		return 0, err
	}

	return day*minutesPerDay + hour*minutesPerHour + minute, nil
}

func parseWindowRange(
	spec, paramName, formatHint string, periodMin int, parseEndpoint func(string) (int, error),
) (startMin, durMin int, err error) {
	parts := strings.Split(spec, "-")
	if len(parts) != maintWindowParts {
		return 0, 0, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid %s %q: expected %s", paramName, spec, formatHint)
	}

	startMin, err = parseEndpoint(parts[0])
	if err != nil {
		return 0, 0, err
	}

	endMin, err := parseEndpoint(parts[1])
	if err != nil {
		return 0, 0, err
	}

	durMin = (endMin - startMin + periodMin) % periodMin
	if durMin < minMaintenanceWindowMinutes {
		return 0, 0, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid %s %q: duration must be at least %d minutes",
			paramName, spec, minMaintenanceWindowMinutes)
	}

	return startMin, durMin, nil
}

func parseMaintenanceWindow(spec string) (maintenanceWindow, error) {
	startMin, durMin, err := parseWindowRange(
		spec, "PreferredMaintenanceWindow", "ddd:hh24:mi-ddd:hh24:mi",
		minutesPerWeek, parseMaintenanceEndpoint,
	)
	if err != nil {
		return maintenanceWindow{}, err
	}

	return maintenanceWindow{startMin: startMin, durMin: durMin}, nil
}

func normalizeMaintenanceWindow(spec string) string {
	return strings.ToLower(spec)
}

func validateMaintenanceWindow(spec string) error {
	if spec == "" {
		return nil
	}

	_, err := parseMaintenanceWindow(spec)

	return err
}

func parseBackupClock(part string) (int, error) {
	fields := strings.Split(part, ":")
	if len(fields) != backupTimeParts {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid backup window endpoint %q", part)
	}

	hour, minute, err := parseClockHM(fields[0], fields[1])
	if err != nil {
		return 0, err
	}

	return hour*minutesPerHour + minute, nil
}

func parseBackupWindow(spec string) (backupWindow, error) {
	startMin, durMin, err := parseWindowRange(
		spec, "PreferredBackupWindow", "hh24:mi-hh24:mi",
		minutesPerDay, parseBackupClock,
	)
	if err != nil {
		return backupWindow{}, err
	}

	return backupWindow{startMin: startMin, durMin: durMin}, nil
}

func validateBackupWindow(spec string) error {
	if spec == "" {
		return nil
	}

	_, err := parseBackupWindow(spec)

	return err
}

func intervalsOverlap(a1, a2, b1, b2 int) bool {
	return a1 < b2 && b1 < a2
}

func windowsOverlap(backupSpec, maintSpec string) bool {
	if backupSpec == "" || maintSpec == "" {
		return false
	}

	bw, err := parseBackupWindow(backupSpec)
	if err != nil {
		return false
	}

	mw, err := parseMaintenanceWindow(maintSpec)
	if err != nil {
		return false
	}

	mStart, mEnd := mw.startMin, mw.startMin+mw.durMin
	shifts := []int{prevWeekOffset * minutesPerWeek, 0, minutesPerWeek}

	for day := range daysPerWeek {
		bStart := day*minutesPerDay + bw.startMin
		bEnd := bStart + bw.durMin

		for _, shift := range shifts {
			if intervalsOverlap(bStart+shift, bEnd+shift, mStart, mEnd) {
				return true
			}
		}
	}

	return false
}

func validateWindowsNoOverlap(backupSpec, maintSpec string) error {
	if windowsOverlap(backupSpec, maintSpec) {
		return rdsdriver.NewParameterCombinationError(
			"The automated backup window cannot overlap the maintenance window.",
		)
	}

	return nil
}

func validateWindowPair(backupWindow, maintWindow string, checkOverlap bool) error {
	if err := validateMaintenanceWindow(maintWindow); err != nil {
		return err
	}

	if err := validateBackupWindow(backupWindow); err != nil {
		return err
	}

	if checkOverlap && backupWindow != "" && maintWindow != "" {
		return validateWindowsNoOverlap(backupWindow, maintWindow)
	}

	return nil
}

func validateModifyWindows(curBackup, curMaint, reqBackup, reqMaint string) error {
	if err := validateWindowPair(reqBackup, reqMaint, false); err != nil {
		return err
	}

	if reqBackup == "" && reqMaint == "" {
		return nil
	}

	effBackup := curBackup
	if reqBackup != "" {
		effBackup = reqBackup
	}

	effMaint := curMaint
	if reqMaint != "" {
		effMaint = strings.ToLower(reqMaint)
	}

	return validateWindowsNoOverlap(effBackup, effMaint)
}

func formatBackupSlot(startMin int) string {
	endMin := (startMin + slotStepMinutes) % minutesPerDay

	return formatClockHM(startMin) + "-" + formatClockHM(endMin)
}

func formatClockHM(totalMin int) string {
	h := (totalMin / minutesPerHour) % hoursPerDay
	mi := totalMin % minutesPerHour

	return twoDigit(h) + ":" + twoDigit(mi)
}

func twoDigit(v int) string {
	const decimalBase = 10
	if v < decimalBase {
		return "0" + strconv.Itoa(v)
	}

	return strconv.Itoa(v)
}

func pickNonOverlappingBackupWindow(maintSpec string) string {
	if !windowsOverlap(defaultBackupWindow, maintSpec) {
		return defaultBackupWindow
	}

	for slot := range slotsPerDay {
		cand := formatBackupSlot(slot * slotStepMinutes)
		if !windowsOverlap(cand, maintSpec) {
			return cand
		}
	}

	return defaultBackupWindow
}

func pickNonOverlappingMaintWindow(backupSpec string) string {
	if !windowsOverlap(backupSpec, defaultMaintenanceWindow) {
		return defaultMaintenanceWindow
	}

	for slot := range slotsPerDay {
		daySlot := formatBackupSlot(slot * slotStepMinutes)
		start, end, _ := strings.Cut(daySlot, "-")
		cand := "sun:" + start + "-sun:" + end

		if !windowsOverlap(backupSpec, cand) {
			return cand
		}
	}

	return defaultMaintenanceWindow
}

func resolveCreateWindows(backupSpec, maintSpec string) (backupOut, maintOut string) {
	maintOut = strings.ToLower(maintSpec)
	backupOut = backupSpec

	if backupOut == "" && maintOut == "" {
		return defaultBackupWindow, defaultMaintenanceWindow
	}

	if backupOut != "" && maintOut != "" {
		return backupOut, maintOut
	}

	if backupOut == "" {
		return pickNonOverlappingBackupWindow(maintOut), maintOut
	}

	return backupOut, pickNonOverlappingMaintWindow(backupOut)
}

// nextMaintenanceStart returns the UTC start timestamp of the next occurrence
// of spec strictly after after, or after itself when after falls inside an
// occurrence with at least 30 minutes remaining before the window ends.
func nextMaintenanceStart(spec string, after time.Time) time.Time {
	win, err := parseMaintenanceWindow(spec)
	if err != nil {
		win, _ = parseMaintenanceWindow(defaultMaintenanceWindow)
	}

	u := after.UTC()
	weekStart := time.Date(u.Year(), u.Month(), u.Day()-int(u.Weekday()), 0, 0, 0, 0, time.UTC)

	for _, weekOffset := range []int{prevWeekOffset, 0} {
		occStart := weekStart.Add(time.Duration(weekOffset*minutesPerWeek+win.startMin) * time.Minute)
		occEnd := occStart.Add(time.Duration(win.durMin) * time.Minute)

		if !u.Before(occStart) && occEnd.Sub(u) >= minMaintenanceWindowMinutes*time.Minute {
			return u
		}
	}

	cand := weekStart.Add(time.Duration(win.startMin) * time.Minute)
	if !cand.After(u) {
		cand = cand.Add(time.Duration(minutesPerWeek) * time.Minute)
	}

	return cand
}

func mergeInstancePendingModifiedValues(
	existing *rdsdriver.PendingModifiedValues,
	inst *rdsdriver.Instance,
	input *rdsdriver.ModifyInstanceInput,
) *rdsdriver.PendingModifiedValues {
	p := rdsdriver.PendingModifiedValues{}
	if existing != nil {
		p = *existing

		if existing.MultiAZ != nil {
			v := *existing.MultiAZ
			p.MultiAZ = &v
		}

		if existing.BackupRetentionPeriod != nil {
			v := *existing.BackupRetentionPeriod
			p.BackupRetentionPeriod = &v
		}
	}

	mergePendingStrings(&p, inst, input)
	mergePendingNumsAndBool(&p, inst, input)

	if p.IsEmpty() {
		return nil
	}

	return &p
}

func mergePendingStrings(
	p *rdsdriver.PendingModifiedValues, inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput,
) {
	if input.InstanceClass != "" {
		p.InstanceClass = pendingStr(inst.InstanceClass, input.InstanceClass)
	}

	if input.EngineVersion != "" {
		p.EngineVersion = pendingStr(inst.EngineVersion, input.EngineVersion)
	}

	if input.StorageType != "" {
		p.StorageType = pendingStr(inst.StorageType, input.StorageType)
	}
}

func isZeroBoundaryBackupChange(cur, req int) bool {
	return (cur == 0) != (req == 0)
}

func hasBackupRetention(input *rdsdriver.ModifyInstanceInput) bool {
	return input.BackupRetentionPeriodSet || input.BackupRetentionPeriod > 0
}

func mergePendingNumsAndBool(
	p *rdsdriver.PendingModifiedValues, inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput,
) {
	if input.AllocatedStorage > 0 {
		p.AllocatedStorage = pendingInt(inst.AllocatedStorage, input.AllocatedStorage)
	}

	if hasBackupRetention(input) {
		if isZeroBoundaryBackupChange(inst.BackupRetentionPeriod, input.BackupRetentionPeriod) {
			v := input.BackupRetentionPeriod
			p.BackupRetentionPeriod = &v
		} else {
			p.BackupRetentionPeriod = nil
		}
	}

	if input.MultiAZ != nil {
		p.MultiAZ = pendingBool(inst.MultiAZ, input.MultiAZ)
	}

	if input.Iops > 0 {
		p.Iops = pendingInt(inst.Iops, input.Iops)
	}
}

func mergeClusterPendingModifiedValues(
	existing *rdsdriver.ClusterPendingModifiedValues,
	cluster *rdsdriver.Cluster,
	input *rdsdriver.ModifyInstanceInput,
) *rdsdriver.ClusterPendingModifiedValues {
	p := rdsdriver.ClusterPendingModifiedValues{}
	if existing != nil {
		p = *existing

		if existing.IAMDatabaseAuthenticationEnabled != nil {
			v := *existing.IAMDatabaseAuthenticationEnabled
			p.IAMDatabaseAuthenticationEnabled = &v
		}
	}

	if input.EngineVersion != "" {
		p.EngineVersion = pendingStr(cluster.EngineVersion, input.EngineVersion)
	}

	if p.IsEmpty() {
		return nil
	}

	return &p
}

func clonePendingModifiedValues(p *rdsdriver.PendingModifiedValues) *rdsdriver.PendingModifiedValues {
	if p == nil {
		return nil
	}

	cp := *p

	if p.MultiAZ != nil {
		v := *p.MultiAZ
		cp.MultiAZ = &v
	}

	if p.BackupRetentionPeriod != nil {
		v := *p.BackupRetentionPeriod
		cp.BackupRetentionPeriod = &v
	}

	return &cp
}

func cloneClusterPendingModifiedValues(p *rdsdriver.ClusterPendingModifiedValues) *rdsdriver.ClusterPendingModifiedValues {
	if p == nil {
		return nil
	}

	cp := *p

	if p.IAMDatabaseAuthenticationEnabled != nil {
		v := *p.IAMDatabaseAuthenticationEnabled
		cp.IAMDatabaseAuthenticationEnabled = &v
	}

	return &cp
}

func (m *Mock) schedulePendingModLocked(
	arn, id, kind, window string, windowChanged bool,
) {
	applyAt := nextMaintenanceStart(window, m.opts.Clock.Now().UTC())

	if existing, ok := m.pendingModSchedule[arn]; ok {
		existing.ResourceID = id
		if windowChanged {
			existing.ApplyAt = applyAt
		}

		return
	}

	m.pendingModSchedule[arn] = &pendingModEntry{
		ResourceARN: arn,
		ResourceID:  id,
		Kind:        kind,
		ApplyAt:     applyAt,
	}
}

func (m *Mock) clearPendingModScheduleLocked(arn string) {
	delete(m.pendingModSchedule, arn)
}

func (m *Mock) clearPendingMaintenanceLocked(arn string) {
	delete(m.pendingMaint, arn)
}

func (m *Mock) clearPendingResourceLocked(arn string) {
	m.clearPendingModScheduleLocked(arn)
	m.clearPendingMaintenanceLocked(arn)
}

func applyPendingInstanceInMemory(inst *rdsdriver.Instance) {
	pmv := inst.PendingModifiedValues
	if pmv == nil {
		return
	}

	input := pendingToModifyInput(pmv)
	applyDeferrableMods(inst, &input)
	inst.PendingModifiedValues = nil
}

func (m *Mock) applyPendingInstanceLocked(ctx context.Context, inst *rdsdriver.Instance) bool {
	if inst.PendingModifiedValues == nil {
		m.clearPendingModScheduleLocked(inst.ARN)
		return false
	}

	before := *inst
	applyPendingInstanceInMemory(inst)

	m.instances.Set(inst.ID, *inst)
	m.clearPendingModScheduleLocked(inst.ARN)

	eventIn := rdsdriver.ModifyInstanceInput{ApplyImmediately: true}
	m.recordModifyEvents(ctx, &before, inst, &eventIn)

	return true
}

func pendingToModifyInput(pmv *rdsdriver.PendingModifiedValues) rdsdriver.ModifyInstanceInput {
	in := rdsdriver.ModifyInstanceInput{
		InstanceClass:    pmv.InstanceClass,
		AllocatedStorage: pmv.AllocatedStorage,
		EngineVersion:    pmv.EngineVersion,
		MultiAZ:          pmv.MultiAZ,
		Iops:             pmv.Iops,
		StorageType:      pmv.StorageType,
	}

	if pmv.BackupRetentionPeriod != nil {
		in.BackupRetentionPeriod = *pmv.BackupRetentionPeriod
		in.BackupRetentionPeriodSet = true
	}

	return in
}

func (m *Mock) applyPendingClusterLocked(cluster *rdsdriver.Cluster) {
	pmv := cluster.PendingModifiedValues
	if pmv == nil {
		m.clearPendingModScheduleLocked(cluster.ARN)
		return
	}

	oldVersion := cluster.EngineVersion

	if pmv.EngineVersion != "" {
		if g := upgradedDefaultGroup(cluster.Engine, oldVersion, pmv.EngineVersion,
			cluster.DBClusterParameterGroupName); g != "" {
			cluster.DBClusterParameterGroupName = g
		}

		cluster.EngineVersion = pmv.EngineVersion
		m.propagateClusterVersion(cluster, oldVersion, pmv.EngineVersion)
	}

	cluster.PendingModifiedValues = nil
	m.clusters.Set(cluster.ID, *cluster)
	m.clearPendingModScheduleLocked(cluster.ARN)
}

// applyDueMaintenance applies all pending modifications and scheduled
// maintenance actions whose scheduled apply time is at or before now.
func (m *Mock) applyDueMaintenance(now time.Time) bool {
	ctx := context.Background()

	m.mu.Lock()
	if len(m.pendingModSchedule) == 0 && len(m.pendingMaint) == 0 {
		m.mu.Unlock()
		return false
	}

	applied := m.applyDueModScheduleLocked(ctx, now)
	if m.applyDueMaintActionsLocked(ctx, now) {
		applied = true
	}

	m.mu.Unlock()

	if applied {
		m.flushEvents(ctx)
	}

	return applied
}

func (m *Mock) applyDueModScheduleLocked(ctx context.Context, now time.Time) bool {
	arns := make([]string, 0, len(m.pendingModSchedule))
	for arn := range m.pendingModSchedule {
		arns = append(arns, arn)
	}

	sort.Strings(arns)

	applied := false

	for _, arn := range arns {
		entry := m.pendingModSchedule[arn]
		if entry == nil || now.Before(entry.ApplyAt) {
			continue
		}

		if m.applyOneDueModLocked(ctx, entry) {
			applied = true
		}
	}

	return applied
}

func (m *Mock) applyDueMaintActionsLocked(ctx context.Context, now time.Time) bool {
	arns := make([]string, 0, len(m.pendingMaint))
	for arn := range m.pendingMaint {
		arns = append(arns, arn)
	}

	sort.Strings(arns)

	applied := false

	for _, arn := range arns {
		entry := m.pendingMaint[arn]
		if entry == nil || entry.ApplyAt.IsZero() || now.Before(entry.ApplyAt) {
			continue
		}

		if m.applyOneDueMaintLocked(ctx, entry) {
			applied = true
		}
	}

	return applied
}

func (m *Mock) applyOneDueModLocked(ctx context.Context, entry *pendingModEntry) bool {
	switch entry.Kind {
	case maintKindInstance:
		inst, ok := m.instances.Get(entry.ResourceID)
		if !ok {
			m.clearPendingModScheduleLocked(entry.ResourceARN)
			return false
		}

		if m.settleInstanceState(inst.ID, inst.State) != rdsdriver.StateAvailable {
			return false
		}

		return m.applyPendingInstanceLocked(ctx, &inst)
	case maintKindCluster:
		cl, ok := m.clusters.Get(entry.ResourceID)
		if !ok {
			m.clearPendingModScheduleLocked(entry.ResourceARN)
			return false
		}

		if cl.State != rdsdriver.StateAvailable {
			return false
		}

		m.applyPendingClusterLocked(&cl)

		return true
	default:
		return false
	}
}

func (m *Mock) applyOneDueMaintLocked(_ context.Context, entry *pendingMaintenanceEntry) bool {
	switch entry.Kind {
	case maintKindInstance:
		inst, ok := m.instances.Get(entry.ResourceID)
		if !ok {
			m.clearPendingMaintenanceLocked(entry.ResourceARN)
			return false
		}

		if m.settleInstanceState(inst.ID, inst.State) != rdsdriver.StateAvailable {
			return false
		}

		m.clearPendingMaintenanceLocked(entry.ResourceARN)

		return true
	case maintKindCluster:
		cl, ok := m.clusters.Get(entry.ResourceID)
		if !ok {
			m.clearPendingMaintenanceLocked(entry.ResourceARN)
			return false
		}

		if cl.State != rdsdriver.StateAvailable {
			return false
		}

		m.clearPendingMaintenanceLocked(entry.ResourceARN)

		return true
	default:
		return false
	}
}

func (m *Mock) lookupResourceByARNLocked(arn string) (kind, id string, err error) {
	allInst := m.instances.All()
	for instID := range allInst {
		if allInst[instID].ARN == arn {
			return maintKindInstance, instID, nil
		}
	}

	allClusters := m.clusters.All()
	for clID := range allClusters {
		if allClusters[clID].ARN == arn {
			return maintKindCluster, clID, nil
		}
	}

	return "", "", cerrors.Newf(cerrors.NotFound, "Pending maintenance resource %q not found", arn)
}

func (m *Mock) resourceExistsByARNLocked(arn string) bool {
	_, _, err := m.lookupResourceByARNLocked(arn)
	return err == nil
}

func validatePendingMaintFilters(filters map[string][]string) error {
	for name := range filters {
		switch name {
		case filterMaintInstanceID, filterMaintClusterID:
		default:
			return cerrors.Newf(cerrors.InvalidArgument, "Unrecognized filter name: %s", name)
		}
	}

	return nil
}

func entryMatchesFilters(entry *pendingMaintenanceEntry, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case filterMaintInstanceID:
			if entry.Kind != maintKindInstance || (!containsStrVal(vals, entry.ResourceID) && !containsStrVal(vals, entry.ResourceARN)) {
				return false
			}
		case filterMaintClusterID:
			if entry.Kind != maintKindCluster || (!containsStrVal(vals, entry.ResourceID) && !containsStrVal(vals, entry.ResourceARN)) {
				return false
			}
		}
	}

	return true
}

func containsStrVal(vals []string, want string) bool {
	for _, v := range vals {
		if v == want {
			return true
		}
	}

	return false
}

func toDriverPendingAction(entry *pendingMaintenanceEntry) rdsdriver.PendingMaintenanceAction {
	out := rdsdriver.PendingMaintenanceAction{
		Action:      entry.Action,
		Description: entry.Description,
		OptInStatus: entry.OptInStatus,
	}

	if !entry.AutoAfter.IsZero() {
		auto := entry.AutoAfter.UTC()
		out.AutoAppliedAfterDate = &auto
	}

	if !entry.ForcedApply.IsZero() {
		forced := entry.ForcedApply.UTC()
		out.ForcedApplyDate = &forced
	}

	if entry.OptInStatus != "" {
		cur := entry.ApplyAt.UTC()
		out.CurrentApplyDate = &cur
	}

	return out
}

func defaultMaintApplyAt(autoAfter, forcedApply time.Time) time.Time {
	if !autoAfter.IsZero() {
		return autoAfter.UTC()
	}

	return forcedApply.UTC()
}

// ScheduleMaintenanceAction queues an AWS-scheduled pending maintenance action
// on an existing DB instance or DB cluster (provider library hook for testing
// DescribePendingMaintenanceActions and ApplyPendingMaintenanceAction).
func (m *Mock) ScheduleMaintenanceAction(
	_ context.Context, resourceARN, action, description string, autoAppliedAfter, forcedApply time.Time,
) error {
	if resourceARN == "" {
		return cerrors.New(cerrors.InvalidArgument, "resourceARN is required")
	}

	if !validApplyAction(action) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid ApplyAction %q", action)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	kind, id, err := m.lookupResourceByARNLocked(resourceARN)
	if err != nil {
		return err
	}

	m.pendingMaint[resourceARN] = &pendingMaintenanceEntry{
		ResourceARN: resourceARN,
		ResourceID:  id,
		Kind:        kind,
		Action:      action,
		Description: description,
		ApplyAt:     defaultMaintApplyAt(autoAppliedAfter, forcedApply),
		AutoAfter:   autoAppliedAfter.UTC(),
		ForcedApply: forcedApply.UTC(),
	}

	return nil
}

// DescribePendingMaintenanceActions returns pending maintenance entries
// matching the optional ResourceIdentifier and Filters.
func (m *Mock) DescribePendingMaintenanceActions(
	_ context.Context, input rdsdriver.DescribePendingMaintenanceActionsInput,
) ([]rdsdriver.ResourcePendingMaintenanceActions, error) {
	if err := validatePendingMaintFilters(input.Filters); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if input.ResourceIdentifier != "" && !m.resourceExistsByARNLocked(input.ResourceIdentifier) {
		return nil, cerrors.Newf(cerrors.NotFound,
			"Pending maintenance resource %q not found", input.ResourceIdentifier)
	}

	arns := make([]string, 0, len(m.pendingMaint))
	for arn := range m.pendingMaint {
		arns = append(arns, arn)
	}

	sort.Strings(arns)

	out := make([]rdsdriver.ResourcePendingMaintenanceActions, 0, len(arns))

	for _, arn := range arns {
		entry := m.pendingMaint[arn]
		if input.ResourceIdentifier != "" && entry.ResourceARN != input.ResourceIdentifier {
			continue
		}

		if !entryMatchesFilters(entry, input.Filters) {
			continue
		}

		out = append(out, rdsdriver.ResourcePendingMaintenanceActions{
			ResourceIdentifier:              entry.ResourceARN,
			PendingMaintenanceActionDetails: []rdsdriver.PendingMaintenanceAction{toDriverPendingAction(entry)},
		})
	}

	return out, nil
}

func validApplyAction(action string) bool {
	switch action {
	case maintActionCACertRotation, maintActionDBUpgrade, maintActionHardware,
		maintActionOSUpgrade, maintActionSystemUpdate:
		return true
	default:
		return false
	}
}

func validOptInType(optIn string) bool {
	switch optIn {
	case optInImmediate, optInNextMaintenance, optInUndo:
		return true
	default:
		return false
	}
}

// ApplyPendingMaintenanceAction applies or schedules a pending maintenance
// action identified by ResourceIdentifier, ApplyAction, and OptInType.
func (m *Mock) ApplyPendingMaintenanceAction(
	ctx context.Context, input rdsdriver.ApplyPendingMaintenanceActionInput,
) (*rdsdriver.ResourcePendingMaintenanceActions, error) {
	if input.ResourceIdentifier == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ResourceIdentifier is required")
	}

	if !validApplyAction(input.ApplyAction) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid ApplyAction %q", input.ApplyAction)
	}

	if !validOptInType(input.OptInType) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid OptInType %q", input.OptInType)
	}

	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	window, err := m.checkPendingMaintResourceLocked(input.ResourceIdentifier)
	if err != nil {
		return nil, err
	}

	entry, ok := m.pendingMaint[input.ResourceIdentifier]
	if !ok || entry.Action != input.ApplyAction {
		return nil, cerrors.Newf(cerrors.NotFound,
			"No pending maintenance action %q found for %q", input.ApplyAction, input.ResourceIdentifier)
	}

	return m.executeOptInLocked(ctx, entry, window, input.OptInType)
}

func (m *Mock) checkPendingMaintResourceLocked(arn string) (string, error) {
	allInst := m.instances.All()
	for id := range allInst {
		inst := allInst[id]
		if inst.ARN != arn {
			continue
		}

		if m.settleInstanceState(inst.ID, inst.State) != rdsdriver.StateAvailable {
			return "", cerrors.Newf(cerrors.FailedPrecondition,
				"DB instance %q is not in available state", inst.ID)
		}

		return inst.PreferredMaintenanceWindow, nil
	}

	allClusters := m.clusters.All()
	for id := range allClusters {
		cl := allClusters[id]
		if cl.ARN != arn {
			continue
		}

		if cl.State != rdsdriver.StateAvailable {
			return "", cerrors.Newf(cerrors.FailedPrecondition,
				"DB cluster %q is not in available state", cl.ID)
		}

		return cl.PreferredMaintenanceWindow, nil
	}

	return "", cerrors.Newf(cerrors.NotFound, "Pending maintenance resource %q not found", arn)
}

func (m *Mock) executeOptInLocked(
	ctx context.Context, entry *pendingMaintenanceEntry, window, optInType string,
) (*rdsdriver.ResourcePendingMaintenanceActions, error) {
	now := m.opts.Clock.Now().UTC()

	switch optInType {
	case optInImmediate:
		detail := toDriverPendingAction(entry)
		detail.OptInStatus = optInImmediate
		detail.CurrentApplyDate = &now

		if err := m.applyImmediateEntryLocked(ctx, entry); err != nil {
			return nil, err
		}

		return &rdsdriver.ResourcePendingMaintenanceActions{
			ResourceIdentifier:              entry.ResourceARN,
			PendingMaintenanceActionDetails: []rdsdriver.PendingMaintenanceAction{detail},
		}, nil
	case optInNextMaintenance:
		entry.OptInStatus = optInNextMaintenance
		entry.ApplyAt = nextMaintenanceStart(window, now)
	case optInUndo:
		entry.OptInStatus = ""
		entry.ApplyAt = defaultMaintApplyAt(entry.AutoAfter, entry.ForcedApply)
	}

	return &rdsdriver.ResourcePendingMaintenanceActions{
		ResourceIdentifier:              entry.ResourceARN,
		PendingMaintenanceActionDetails: []rdsdriver.PendingMaintenanceAction{toDriverPendingAction(entry)},
	}, nil
}

func (m *Mock) applyImmediateEntryLocked(_ context.Context, entry *pendingMaintenanceEntry) error {
	switch entry.Kind {
	case maintKindInstance:
		if _, ok := m.instances.Get(entry.ResourceID); !ok {
			return cerrors.Newf(cerrors.NotFound, "Pending maintenance resource %q not found", entry.ResourceARN)
		}

		m.clearPendingMaintenanceLocked(entry.ResourceARN)

		return nil
	case maintKindCluster:
		if _, ok := m.clusters.Get(entry.ResourceID); !ok {
			return cerrors.Newf(cerrors.NotFound, "Pending maintenance resource %q not found", entry.ResourceARN)
		}

		m.clearPendingMaintenanceLocked(entry.ResourceARN)

		return nil
	default:
		return cerrors.Newf(cerrors.NotFound, "Pending maintenance resource %q not found", entry.ResourceARN)
	}
}
