package timestreamwrite

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/objstore"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

// Batch load limits from the Timestream quotas page ("Batch load"): a task may
// not have more than 100 files, a table not more than 5 active tasks and an
// account not more than 10.
const (
	maxBatchLoadFiles        = 100
	maxActiveTasksPerTable   = 5
	maxActiveTasksPerAccount = 10
	maxClientTokenLen        = 64
	maxListBatchLoadTasks    = 100
	taskIDBytes              = 32

	// inProgressDivisor places the start of IN_PROGRESS half way through the
	// settle window.
	inProgressDivisor = 2

	// settleBatchLoad is how long a task reports CREATED then IN_PROGRESS before
	// its final state when async settling is on.
	settleBatchLoad = 4 * time.Second

	encryptionS3  = "SSE_S3"
	encryptionKMS = "SSE_KMS"

	reportFileName = "batch-load-errors.csv"
	s3Unavailable  = "S3 is not available to Timestream batch load in this emulator instance"
)

// storedTask is a batch load task as kept: the description carries the final
// status and progress, and SettleNanos (0 when async settling is off) is the
// window over which the task reports CREATED then IN_PROGRESS first.
type storedTask struct {
	Desc        driver.BatchLoadTaskDescription
	Fingerprint string
	SettleNanos int64
}

// loadRow is one successfully parsed source row, ready to ingest.
type loadRow struct {
	label string
	rec   normRecord
}

// loadOutcome is the result of reading and parsing a task's source.
type loadOutcome struct {
	status   string
	errMsg   string
	rows     []loadRow
	failures []string
	progress driver.BatchLoadProgressReport
}

// CreateBatchLoadTask validates the task, reads the CSV source and data model
// from S3, ingests the rows into the target table and records the task. A
// source that cannot be loaded (no S3 wired, no objects, a column missing from
// the header) leaves the task FAILED with an ErrorMessage. With async settling
// on, the task reports CREATED then IN_PROGRESS before its final state.
func (m *Mock) CreateBatchLoadTask(ctx context.Context, in *driver.CreateBatchLoadTaskInput) (string, error) {
	if err := validateBatchLoad(in); err != nil {
		return "", err
	}

	key := tableKey(in.TargetDatabaseName, in.TargetTableName)

	if err := m.requireTarget(in.TargetDatabaseName, in.TargetTableName); err != nil {
		return "", err
	}

	fp := fingerprintOf(in)

	if id, done, err := m.replayToken(in.ClientToken, fp); done {
		return id, err
	}

	m.mu.Lock()
	objects := m.objects
	m.mu.Unlock()

	out, err := collectLoad(ctx, in, objects)
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if id, done, rerr := m.replayTokenLocked(in.ClientToken, fp); done {
		return id, rerr
	}

	if qerr := m.checkQuotaLocked(in); qerr != nil {
		return "", qerr
	}

	tbl, ok := m.tables.Get(key)
	if !ok {
		return "", notFound("table %q does not exist in database %q", in.TargetTableName, in.TargetDatabaseName)
	}

	id := newTaskID()
	now := m.now()

	m.ingestRowsLocked(key, &tbl, out)
	writeReport(ctx, in, id, objects, out)

	desc := driver.BatchLoadTaskDescription{
		TaskID:                 id,
		TaskStatus:             out.status,
		ErrorMessage:           out.errMsg,
		TargetDatabaseName:     in.TargetDatabaseName,
		TargetTableName:        in.TargetTableName,
		DataSource:             in.DataSource,
		DataModelConfiguration: in.DataModelConfiguration,
		ReportConfiguration:    in.ReportConfiguration,
		RecordVersion:          recordVersionOf(in),
		ProgressReport:         out.progress,
		CreationTime:           now,
		LastUpdatedTime:        now,
	}
	if desc.DataSource.DataFormat == "" {
		desc.DataSource.DataFormat = driver.BatchLoadDataFormatCSV
	}

	m.tasks[id] = &storedTask{
		Desc:        cloneDesc(&desc),
		Fingerprint: fp,
		SettleNanos: int64(m.opts.SettleDuration(settleBatchLoad)),
	}

	if in.ClientToken != "" {
		m.clientTokens[in.ClientToken] = id
	}

	return id, nil
}

func (m *Mock) requireTarget(db, table string) error {
	if _, ok := m.databases.Get(db); !ok {
		return notFound("database %q does not exist", db)
	}

	if _, ok := m.tables.Get(tableKey(db, table)); !ok {
		return notFound("table %q does not exist in database %q", table, db)
	}

	return nil
}

// DescribeBatchLoadTask returns the task as it currently appears: with async
// settling on, CREATED then IN_PROGRESS (with zeroed progress) before the final
// state.
func (m *Mock) DescribeBatchLoadTask(_ context.Context, taskID string) (*driver.BatchLoadTaskDescription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, notFound("batch load task %q does not exist", taskID)
	}

	d := m.observeLocked(t)

	return &d, nil
}

// ListBatchLoadTasks returns tasks oldest first, optionally filtered by status.
func (m *Mock) ListBatchLoadTasks(
	_ context.Context, status string, page driver.Page,
) (tasks []driver.BatchLoadTask, nextToken string, err error) {
	if err := validateListArgs(status, &page); err != nil {
		return nil, "", err
	}

	m.mu.Lock()
	all := make([]driver.BatchLoadTaskDescription, 0, len(m.tasks))

	for _, t := range m.tasks {
		d := m.observeLocked(t)
		if status == "" || d.TaskStatus == status {
			all = append(all, d)
		}
	}
	m.mu.Unlock()

	slices.SortFunc(all, func(a, b driver.BatchLoadTaskDescription) int {
		if c := a.CreationTime.Compare(b.CreationTime); c != 0 {
			return c
		}

		return strings.Compare(a.TaskID, b.TaskID)
	})

	start, end, next, perr := paginate(len(all), page)
	if perr != nil {
		return nil, "", perr
	}

	out := make([]driver.BatchLoadTask, 0, end-start)

	for i := start; i < end; i++ {
		d := &all[i]
		out = append(out, driver.BatchLoadTask{
			TaskID: d.TaskID, TaskStatus: d.TaskStatus,
			DatabaseName: d.TargetDatabaseName, TableName: d.TargetTableName,
			CreationTime: d.CreationTime, LastUpdatedTime: d.LastUpdatedTime,
			ResumableUntil: d.ResumableUntil,
		})
	}

	return out, next, nil
}

// ResumeBatchLoadTask resumes a PROGRESS_STOPPED task. The emulator never
// stops a task part-way (a load either completes or fails at create), so no
// task is resumable: an unknown id is a ResourceNotFoundException and any
// existing task a ValidationException.
func (m *Mock) ResumeBatchLoadTask(_ context.Context, taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return notFound("batch load task %q does not exist", taskID)
	}

	d := m.observeLocked(t)

	return validation("batch load task %q is %s; only a PROGRESS_STOPPED task can be resumed", taskID, d.TaskStatus)
}

func validateListArgs(status string, page *driver.Page) error {
	if status != "" && !validTaskStatus(status) {
		return validation("TaskStatus %q is not valid", status)
	}

	if page.MaxResults < 0 || page.MaxResults > maxListBatchLoadTasks {
		return validation("MaxResults must be between 1 and %d", maxListBatchLoadTasks)
	}

	if page.MaxResults == 0 {
		page.MaxResults = maxListBatchLoadTasks
	}

	return nil
}

func validTaskStatus(s string) bool {
	switch s {
	case driver.BatchLoadCreated, driver.BatchLoadInProgress, driver.BatchLoadFailed,
		driver.BatchLoadSucceeded, driver.BatchLoadProgressStopped, driver.BatchLoadPendingResume:
		return true
	}

	return false
}

// observeLocked returns the task as seen at the current instant. m.mu is held.
func (m *Mock) observeLocked(t *storedTask) driver.BatchLoadTaskDescription {
	d := cloneDesc(&t.Desc)

	win := time.Duration(t.SettleNanos)
	if win <= 0 {
		return d
	}

	age := m.now().Sub(d.CreationTime)

	switch {
	case age >= win:
		d.LastUpdatedTime = d.CreationTime.Add(win)

		return d
	case age >= win/inProgressDivisor:
		d.TaskStatus = driver.BatchLoadInProgress
		d.LastUpdatedTime = d.CreationTime.Add(win / inProgressDivisor)
	default:
		d.TaskStatus = driver.BatchLoadCreated
	}

	d.ProgressReport = driver.BatchLoadProgressReport{}
	d.ErrorMessage = ""

	return d
}

func cloneDesc(d *driver.BatchLoadTaskDescription) driver.BatchLoadTaskDescription {
	var out driver.BatchLoadTaskDescription

	b, err := json.Marshal(d)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}

	if err != nil {
		return *d
	}

	return out
}

func newTaskID() string {
	return strings.ToUpper(strings.ReplaceAll(newUUID(), "-", ""))[:taskIDBytes]
}

func recordVersionOf(in *driver.CreateBatchLoadTaskInput) int64 {
	if in.RecordVersion > 0 {
		return in.RecordVersion
	}

	return 1
}

func fingerprintOf(in *driver.CreateBatchLoadTaskInput) string {
	c := *in
	c.ClientToken = ""

	//nolint:gosec // ClientToken is an idempotency token (blanked above), not a secret
	b, _ := json.Marshal(&c)

	return string(b)
}

// replayToken applies ClientToken idempotency: the same token with the same
// parameters returns the original task; the same token with different
// parameters is a ConflictException.
func (m *Mock) replayToken(token, fp string) (id string, done bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.replayTokenLocked(token, fp)
}

func (m *Mock) replayTokenLocked(token, fp string) (id string, done bool, err error) {
	if token == "" {
		return "", false, nil
	}

	existing, ok := m.clientTokens[token]
	if !ok {
		return "", false, nil
	}

	if m.tasks[existing].Fingerprint != fp {
		return "", true, conflict("ClientToken %q was already used with different batch load parameters", token)
	}

	return existing, true, nil
}

// checkQuotaLocked throttles a new task when the table or account already has
// the maximum number of active tasks. Tasks are only active (CREATED or
// IN_PROGRESS) while async settling is on.
func (m *Mock) checkQuotaLocked(in *driver.CreateBatchLoadTaskInput) error {
	var table, account int

	for _, t := range m.tasks {
		d := m.observeLocked(t)
		if d.TaskStatus != driver.BatchLoadCreated && d.TaskStatus != driver.BatchLoadInProgress {
			continue
		}

		account++

		if d.TargetDatabaseName == in.TargetDatabaseName && d.TargetTableName == in.TargetTableName {
			table++
		}
	}

	if table >= maxActiveTasksPerTable || account >= maxActiveTasksPerAccount {
		return &driver.APIError{
			Exception: driver.ExThrottling,
			Err: errors.Newf(errors.Throttled,
				"too many active batch load tasks (a table may have %d and an account %d)",
				maxActiveTasksPerTable, maxActiveTasksPerAccount),
		}
	}

	return nil
}

func validName(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if !nameRune(r) {
			return false
		}
	}

	return true
}

func nameRune(r rune) bool {
	return unicode.IsLetter(r) && r < unicode.MaxASCII || unicode.IsDigit(r) && r < unicode.MaxASCII || strings.ContainsRune("_.-", r)
}

func validateBatchLoad(in *driver.CreateBatchLoadTaskInput) error {
	if len(in.ClientToken) > maxClientTokenLen {
		return validation("ClientToken must be at most %d characters", maxClientTokenLen)
	}

	if !validName(in.TargetDatabaseName) || !validName(in.TargetTableName) {
		return validation("TargetDatabaseName and TargetTableName are required and must match [a-zA-Z0-9_.-]+")
	}

	if in.RecordVersion < 0 {
		return validation("RecordVersion must not be negative")
	}

	if err := validateSource(&in.DataSource); err != nil {
		return err
	}

	if err := validateReport(&in.ReportConfiguration); err != nil {
		return err
	}

	return validateModelConfig(in.DataModelConfiguration)
}

func validateSource(ds *driver.DataSourceConfiguration) error {
	if f := ds.DataFormat; f != "" && f != driver.BatchLoadDataFormatCSV {
		return validation("DataFormat %q is not supported; the only value is CSV", f)
	}

	if ds.BucketName == "" {
		return validation("DataSourceConfiguration.DataSourceS3Configuration.BucketName is required")
	}

	if _, ok := dialectFor(ds.Csv); !ok {
		return validation("CsvConfiguration has an unsupported separator, quote character or escape character")
	}

	return nil
}

func validateReport(rc *driver.ReportConfiguration) error {
	if rc.BucketName == "" {
		return validation("ReportConfiguration.ReportS3Configuration.BucketName is required")
	}

	if rc.EncryptionOption != "" && rc.EncryptionOption != encryptionS3 && rc.EncryptionOption != encryptionKMS {
		return validation("EncryptionOption %q is not valid", rc.EncryptionOption)
	}

	if rc.EncryptionOption == encryptionKMS && rc.KmsKeyID == "" {
		return validation("KmsKeyId is required when EncryptionOption is SSE_KMS")
	}

	return nil
}

func validateModelConfig(c *driver.DataModelConfiguration) error {
	if c == nil || c.DataModel == nil && c.ModelBucket == "" && c.ModelObjectKey == "" {
		return validation("DataModelConfiguration is required")
	}

	if c.DataModel != nil {
		if c.ModelBucket != "" || c.ModelObjectKey != "" {
			return validation("specify either DataModel or DataModelS3Configuration, not both")
		}

		return validateModel(c.DataModel)
	}

	if c.ModelBucket == "" || c.ModelObjectKey == "" {
		return validation("DataModelS3Configuration requires both BucketName and ObjectKey")
	}

	return nil
}

func validateModel(dm *driver.DataModel) error {
	if dm.TimeColumn == "" {
		return validation("DataModel.TimeColumn is required")
	}

	if dm.TimeUnit != "" {
		if _, ok := unitNanos(dm.TimeUnit); !ok {
			return validation("DataModel.TimeUnit %q is not valid", dm.TimeUnit)
		}
	}

	hasMulti := dm.MultiMeasureMappings != nil
	hasMixed := len(dm.MixedMeasureMappings) > 0

	switch {
	case hasMulti == hasMixed:
		return validation("specify exactly one of MultiMeasureMappings or MixedMeasureMappings")
	case hasMixed && dm.MeasureNameColumn == "":
		return validation("MeasureNameColumn is required with MixedMeasureMappings")
	case hasMulti && dm.MultiMeasureMappings.TargetMultiMeasureName == "":
		return validation("MultiMeasureMappings.TargetMultiMeasureName is required")
	}

	return validateMappings(dm)
}

func validateMappings(dm *driver.DataModel) error {
	for _, d := range dm.DimensionMappings {
		if d.SourceColumn == "" {
			return validation("a DimensionMapping requires a SourceColumn")
		}
	}

	if mm := dm.MultiMeasureMappings; mm != nil {
		if err := validateAttrMappings(mm.MultiMeasureAttributeMappings); err != nil {
			return err
		}
	}

	for i := range dm.MixedMeasureMappings {
		if err := validateMixed(&dm.MixedMeasureMappings[i]); err != nil {
			return err
		}
	}

	return nil
}

func validateMixed(mx *driver.MixedMeasureMapping) error {
	if mx.MeasureName == "" {
		return validation("a MixedMeasureMapping requires a MeasureName")
	}

	if mx.MeasureValueType == driver.MeasureMulti {
		return validateAttrMappings(mx.MultiMeasureAttributeMappings)
	}

	if mx.SourceColumn == "" || !validMeasureType(mx.MeasureValueType, false) {
		return validation("MixedMeasureMapping %q needs a SourceColumn and a scalar MeasureValueType", mx.MeasureName)
	}

	return nil
}

func validateAttrMappings(ms []driver.MultiMeasureAttributeMapping) error {
	if len(ms) == 0 {
		return validation("MultiMeasureAttributeMappings must not be empty")
	}

	for _, a := range ms {
		if a.SourceColumn == "" {
			return validation("a MultiMeasureAttributeMapping requires a SourceColumn")
		}

		if a.MeasureValueType != "" && !validMeasureType(a.MeasureValueType, false) {
			return validation("MultiMeasureAttributeMapping %q has invalid MeasureValueType %q", a.SourceColumn, a.MeasureValueType)
		}
	}

	return nil
}

// collectLoad reads the source (and the data model when it lives in S3) and
// turns every row into a normalized record, counting parse failures. It never
// touches table state. A problem that stops the whole task is reported as a
// FAILED outcome; a source bucket or model that is unreachable while S3 is
// wired is a ValidationException.
func collectLoad(
	ctx context.Context, in *driver.CreateBatchLoadTaskInput, objects objstore.Store,
) (*loadOutcome, error) {
	if objects == nil {
		return &loadOutcome{status: driver.BatchLoadFailed, errMsg: s3Unavailable}, nil
	}

	if _, err := objects.ListObjects(ctx, in.ReportConfiguration.BucketName, storagedriver.ListOptions{MaxKeys: 1}); err != nil {
		return nil, validation("the report bucket %q cannot be accessed: %v", in.ReportConfiguration.BucketName, err)
	}

	model, err := resolveModel(ctx, objects, in.DataModelConfiguration)
	if err != nil {
		return nil, err
	}

	keys, err := listSourceKeys(ctx, objects, &in.DataSource)
	if err != nil {
		return nil, err
	}

	out := &loadOutcome{status: driver.BatchLoadSucceeded}

	switch {
	case len(keys) == 0:
		out.status, out.errMsg = driver.BatchLoadFailed, "no objects were found under the data source prefix"

		return out, nil
	case len(keys) > maxBatchLoadFiles:
		out.status = driver.BatchLoadFailed
		out.errMsg = fmt.Sprintf("a batch load task cannot have more than %d files", maxBatchLoadFiles)

		return out, nil
	}

	dialect, _ := dialectFor(in.DataSource.Csv)

	for _, k := range keys {
		if !readFile(ctx, objects, in, model, dialect, k, out) {
			break
		}
	}

	return out, nil
}

func resolveModel(ctx context.Context, objects objstore.Store, c *driver.DataModelConfiguration) (*driver.DataModel, error) {
	if c.DataModel != nil {
		return c.DataModel, nil
	}

	obj, err := objects.GetObject(ctx, c.ModelBucket, c.ModelObjectKey)
	if err != nil {
		return nil, validation("the data model object s3://%s/%s cannot be read: %v", c.ModelBucket, c.ModelObjectKey, err)
	}

	var wrapped struct {
		driver.DataModel
		Inner *driver.DataModel `json:"DataModel"`
	}

	if err := json.Unmarshal(obj.Data, &wrapped); err != nil {
		return nil, validation("the data model object is not valid JSON: %v", err)
	}

	dm := wrapped.DataModel
	if wrapped.Inner != nil {
		dm = *wrapped.Inner
	}

	if err := validateModel(&dm); err != nil {
		return nil, err
	}

	return &dm, nil
}

func listSourceKeys(ctx context.Context, objects objstore.Store, ds *driver.DataSourceConfiguration) ([]string, error) {
	var keys []string

	token := ""

	for {
		res, err := objects.ListObjects(ctx, ds.BucketName, storagedriver.ListOptions{Prefix: ds.ObjectKeyPrefix, PageToken: token})
		if err != nil {
			return nil, validation("the data source bucket %q cannot be read: %v", ds.BucketName, err)
		}

		for i := range res.Objects {
			keys = append(keys, res.Objects[i].Key)
		}

		if !res.IsTruncated || res.NextPageToken == "" {
			break
		}

		token = res.NextPageToken
	}

	slices.Sort(keys)

	return keys, nil
}

// readFile parses one source object into out. It returns false when the task
// as a whole has failed and no further file should be read.
func readFile(
	ctx context.Context, objects objstore.Store, in *driver.CreateBatchLoadTaskInput,
	model *driver.DataModel, dialect csvDialect, key string, out *loadOutcome,
) bool {
	obj, err := objects.GetObject(ctx, in.DataSource.BucketName, key)
	if err != nil {
		out.progress.FileFailures++
		out.failures = append(out.failures, failureLine(key, "the file could not be read"))

		return true
	}

	out.progress.BytesMetered += int64(len(obj.Data))

	rows := dialect.parseCSV(obj.Data)
	if len(rows) == 0 {
		out.progress.FileFailures++
		out.failures = append(out.failures, failureLine(key, "the file is empty"))

		return true
	}

	header := make(map[string]int, len(rows[0]))
	for i, c := range rows[0] {
		header[c] = i
	}

	if col := missingColumn(model, header); col != "" {
		out.status = driver.BatchLoadFailed
		out.errMsg = fmt.Sprintf("column %q required by the data model was not found in the header of %s", col, key)

		return false
	}

	version := recordVersionOf(in)

	for i, row := range rows[1:] {
		out.progress.RecordsProcessed++

		label := fmt.Sprintf("%s:%d", key, i+2) //nolint:mnd // line 1 is the header, lines are 1-based

		rec, err := buildRecord(model, header, row, dialect.null, version)
		if err == nil {
			var n normRecord

			n, err = normalizeRecord(nil, &rec)
			if err == nil {
				out.rows = append(out.rows, loadRow{label: label, rec: n})

				continue
			}
		}

		out.progress.ParseFailures++
		out.failures = append(out.failures, failureLine(label, errors.Message(err)))
	}

	return true
}

func missingColumn(dm *driver.DataModel, header map[string]int) string {
	need := []string{dm.TimeColumn}

	for _, d := range dm.DimensionMappings {
		need = append(need, d.SourceColumn)
	}

	if dm.MeasureNameColumn != "" {
		need = append(need, dm.MeasureNameColumn)
	}

	if mm := dm.MultiMeasureMappings; mm != nil {
		for _, a := range mm.MultiMeasureAttributeMappings {
			need = append(need, a.SourceColumn)
		}
	}

	for _, mx := range dm.MixedMeasureMappings {
		if mx.SourceColumn != "" {
			need = append(need, mx.SourceColumn)
		}

		for _, a := range mx.MultiMeasureAttributeMappings {
			need = append(need, a.SourceColumn)
		}
	}

	for _, c := range need {
		if _, ok := header[c]; !ok {
			return c
		}
	}

	return ""
}

// buildRecord maps one CSV row to a WriteRecords-shaped record through the
// data model. A null cell (the configured NullValue) is skipped.
func buildRecord(dm *driver.DataModel, header map[string]int, row []string, nullValue string, version int64) (driver.Record, error) {
	cell := func(col string) (string, bool) {
		i := header[col]
		if i >= len(row) {
			return "", false
		}

		v := row[i]
		if v == "" || nullValue != "" && v == nullValue {
			return "", false
		}

		return v, true
	}

	rec := driver.Record{TimeUnit: dm.TimeUnit, Version: &version}

	t, ok := cell(dm.TimeColumn)
	if !ok {
		return rec, errors.New(errors.InvalidArgument, "the time column is empty")
	}

	rec.Time = t

	for _, d := range dm.DimensionMappings {
		if v, ok := cell(d.SourceColumn); ok {
			name := d.DestinationColumn
			if name == "" {
				name = d.SourceColumn
			}

			rec.Dimensions = append(rec.Dimensions, driver.Dimension{Name: name, Value: v})
		}
	}

	if mm := dm.MultiMeasureMappings; mm != nil {
		rec.MeasureName = mm.TargetMultiMeasureName
		err := fillMulti(&rec, mm.MultiMeasureAttributeMappings, cell)

		return rec, err
	}

	err := fillMixed(&rec, dm, cell)

	return rec, err
}

func fillMulti(rec *driver.Record, attrs []driver.MultiMeasureAttributeMapping, cell func(string) (string, bool)) error {
	rec.MeasureValueType = driver.MeasureMulti

	for _, a := range attrs {
		v, ok := cell(a.SourceColumn)
		if !ok {
			continue
		}

		name := a.TargetMultiMeasureAttributeName
		if name == "" {
			name = a.SourceColumn
		}

		typ := a.MeasureValueType
		if typ == "" {
			typ = driver.MeasureDouble
		}

		rec.MeasureValues = append(rec.MeasureValues, driver.MeasureValue{Name: name, Type: typ, Value: v})
	}

	if len(rec.MeasureValues) == 0 {
		return errors.New(errors.InvalidArgument, "the row has no measure values")
	}

	return nil
}

func fillMixed(rec *driver.Record, dm *driver.DataModel, cell func(string) (string, bool)) error {
	name, ok := cell(dm.MeasureNameColumn)
	if !ok {
		return errors.New(errors.InvalidArgument, "the measure name column is empty")
	}

	for i := range dm.MixedMeasureMappings {
		mx := &dm.MixedMeasureMappings[i]
		if mx.MeasureName != name {
			continue
		}

		rec.MeasureName = mx.TargetMeasureName
		if rec.MeasureName == "" {
			rec.MeasureName = mx.MeasureName
		}

		if mx.MeasureValueType == driver.MeasureMulti {
			return fillMulti(rec, mx.MultiMeasureAttributeMappings, cell)
		}

		v, ok := cell(mx.SourceColumn)
		if !ok {
			return errors.New(errors.InvalidArgument, "the measure value column is empty")
		}

		rec.MeasureValueType, rec.MeasureValue = mx.MeasureValueType, v

		return nil
	}

	return errors.Newf(errors.InvalidArgument, "no mixed measure mapping matches measure name %q", name)
}

// ingestRowsLocked writes the parsed rows to the table, counting rows the
// ingestion rules reject. m.mu is held.
func (m *Mock) ingestRowsLocked(key string, tbl *driver.Table, out *loadOutcome) {
	for i := range out.rows {
		row := &out.rows[i]

		_, rejected := m.writeNormalizedLocked(key, tbl, []normRecord{row.rec})
		if len(rejected) > 0 {
			out.progress.RecordIngestionFailures++
			out.failures = append(out.failures, failureLine(row.label, rejected[0].Reason))

			continue
		}

		out.progress.RecordsIngested++
	}
}

// writeReport writes the failure report to the report bucket when any
// row or file failed. A report that cannot be written fails the task.
func writeReport(
	ctx context.Context, in *driver.CreateBatchLoadTaskInput, taskID string, objects objstore.Store, out *loadOutcome,
) {
	if objects == nil || len(out.failures) == 0 {
		return
	}

	rc := in.ReportConfiguration
	key := path.Join(rc.ObjectKeyPrefix, taskID, reportFileName)
	body := "source,reason\n" + strings.Join(out.failures, "\n") + "\n"

	if err := objects.PutObject(ctx, rc.BucketName, key, []byte(body), "text/csv", nil); err != nil {
		out.status = driver.BatchLoadFailed
		out.errMsg = "the batch load report could not be written: " + err.Error()
	}
}

// failureLine renders one report row: the source location and a CSV-quoted
// reason.
func failureLine(source, reason string) string {
	return source + `,"` + strings.ReplaceAll(reason, `"`, `""`) + `"`
}
