package cloudfront

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

const (
	// maxJS1CodeBytes and maxJS2CodeBytes are the code size limits per runtime.
	maxJS1CodeBytes = 10 * 1024
	maxJS2CodeBytes = 40 * 1024
	// functionARNPrefix is the resource part of a function ARN, before the name.
	functionARNPrefix = "function/"
)

var functionNameRE = regexp.MustCompile(`^[a-zA-Z0-9-_]{1,64}$`)

// functionRecord is a function with its development stage and, once published,
// its live stage.
type functionRecord struct {
	Dev  driver.Function
	Live *driver.Function
	Seq  int64
	Tags map[string]string
}

func (m *Mock) functionARN(name string) string {
	return idgen.AWSARN("cloudfront", "", m.accountID(), functionARNPrefix+name)
}

func validateFunctionInput(in *driver.FunctionInput) error {
	if !functionNameRE.MatchString(in.Name) {
		return fmt.Errorf("%w: Name must be 1 to 64 letters, digits, hyphens or underscores", driver.ErrInvalidArgument)
	}

	limit := maxJS1CodeBytes

	switch in.Runtime {
	case driver.RuntimeJS1:
	case driver.RuntimeJS2:
		limit = maxJS2CodeBytes
	default:
		return fmt.Errorf("%w: Runtime must be %s or %s", driver.ErrInvalidArgument, driver.RuntimeJS1, driver.RuntimeJS2)
	}

	if len(in.Code) == 0 {
		return fmt.Errorf("%w: FunctionCode is required", driver.ErrInvalidArgument)
	}

	if len(in.Code) > limit {
		return driver.ErrFunctionSizeLimitExceeded
	}

	return nil
}

// stageView returns the stage of rec named stage ("" is DEVELOPMENT), with its status filled in.
func (m *Mock) stageView(rec *functionRecord, stage string) (*driver.Function, error) {
	var f driver.Function

	switch stage {
	case "", driver.StageDevelopment:
		f = rec.Dev
	case driver.StageLive:
		if rec.Live == nil {
			return nil, driver.ErrNoSuchFunctionExists
		}

		f = *rec.Live
	default:
		return nil, fmt.Errorf("%w: Stage must be %s or %s", driver.ErrInvalidArgument, driver.StageDevelopment, driver.StageLive)
	}

	f.Status = m.functionStatus(rec)
	f.Code = cloneBytes(f.Code)
	f.KeyValueStoreARNs = slices.Clone(f.KeyValueStoreARNs)

	return &f, nil
}

func (m *Mock) functionStatus(rec *functionRecord) string {
	switch {
	case rec.Live == nil:
		return driver.FunctionUnpublished
	case m.functionAssociated(rec.Dev.ARN):
		return driver.FunctionAssociated
	default:
		return driver.FunctionUnassociated
	}
}

// functionAssociated reports whether a distribution cache behavior uses arn.
func (m *Mock) functionAssociated(arn string) bool {
	all := m.dists.All()
	for k := range all {
		if slices.Contains(parseRefs(all[k].ConfigXML).functionARNs(), arn) {
			return true
		}
	}

	return false
}

// checkFunctionRefs fails when a function association names a function that
// does not exist or has no published (live) version. The caller holds m.mu.
func (m *Mock) checkFunctionRefs(arns []string) error {
	for _, arn := range arns {
		name := arn[strings.LastIndex(arn, functionARNPrefix)+len(functionARNPrefix):]

		rec, ok := m.functions.Get(name)
		if !ok || rec.Dev.ARN != arn {
			return fmt.Errorf("%w: %s", driver.ErrNoSuchFunctionExists, arn)
		}

		if rec.Live == nil {
			return fmt.Errorf("%w: function %s is not published", driver.ErrInvalidAssociation, name)
		}
	}

	return nil
}

func (m *Mock) newStage(in *driver.FunctionInput, stage string, created, modified time.Time) driver.Function {
	return driver.Function{
		Name: in.Name, ARN: m.functionARN(in.Name), Stage: stage, Comment: in.Comment, Runtime: in.Runtime,
		KeyValueStoreARNs: slices.Clone(in.KeyValueStoreARNs), Code: cloneBytes(in.Code), ETag: newETag(),
		CreatedTime: created, LastModifiedTime: modified,
	}
}

// CreateFunction stores a new function in the DEVELOPMENT stage.
func (m *Mock) CreateFunction(_ context.Context, in *driver.FunctionInput) (*driver.Function, error) {
	if err := validateFunctionInput(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.functions.Has(in.Name) {
		return nil, driver.ErrFunctionAlreadyExists
	}

	now := m.now()
	rec := functionRecord{Dev: m.newStage(in, driver.StageDevelopment, now, now), Seq: m.nextSeq()}
	m.functions.Set(in.Name, rec)

	return m.stageView(&rec, driver.StageDevelopment)
}

// DescribeFunction returns one stage of a function.
func (m *Mock) DescribeFunction(_ context.Context, name, stage string) (*driver.Function, error) {
	rec, ok := m.functions.Get(name)
	if !ok {
		return nil, driver.ErrNoSuchFunctionExists
	}

	return m.stageView(&rec, stage)
}

// UpdateFunction replaces the DEVELOPMENT stage. If-Match must be its ETag.
func (m *Mock) UpdateFunction(_ context.Context, name, ifMatch string, in *driver.FunctionInput) (*driver.Function, error) {
	if strings.TrimSpace(ifMatch) == "" {
		return nil, driver.ErrInvalidIfMatchVersion
	}

	in.Name = name
	if err := validateFunctionInput(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.functions.Get(name)
	if !ok {
		return nil, driver.ErrNoSuchFunctionExists
	}

	if ifMatch != rec.Dev.ETag {
		return nil, driver.ErrPreconditionFailed
	}

	rec.Dev = m.newStage(in, driver.StageDevelopment, rec.Dev.CreatedTime, m.now())
	m.functions.Set(name, rec)

	return m.stageView(&rec, driver.StageDevelopment)
}

// DeleteFunction removes a function and both its stages. It fails while a
// distribution uses the function.
func (m *Mock) DeleteFunction(_ context.Context, name, ifMatch string) error {
	if strings.TrimSpace(ifMatch) == "" {
		return driver.ErrInvalidIfMatchVersion
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.functions.Get(name)
	if !ok {
		return driver.ErrNoSuchFunctionExists
	}

	if ifMatch != rec.Dev.ETag && (rec.Live == nil || ifMatch != rec.Live.ETag) {
		return driver.ErrPreconditionFailed
	}

	if m.functionAssociated(rec.Dev.ARN) {
		return driver.ErrFunctionInUse
	}

	m.functions.Delete(name)

	return nil
}

// PublishFunction copies the DEVELOPMENT stage to LIVE. If-Match must be the
// DEVELOPMENT ETag.
func (m *Mock) PublishFunction(_ context.Context, name, ifMatch string) (*driver.Function, error) {
	if strings.TrimSpace(ifMatch) == "" {
		return nil, driver.ErrInvalidIfMatchVersion
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.functions.Get(name)
	if !ok {
		return nil, driver.ErrNoSuchFunctionExists
	}

	if ifMatch != rec.Dev.ETag {
		return nil, driver.ErrPreconditionFailed
	}

	live := rec.Dev
	live.Stage = driver.StageLive
	live.ETag = newETag()
	live.LastModifiedTime = m.now()
	live.Code = cloneBytes(rec.Dev.Code)
	rec.Live = &live
	m.functions.Set(name, rec)

	return m.stageView(&rec, driver.StageLive)
}

// ListFunctions returns a page of functions in creation order. The page starts
// after the function named marker. An empty stage lists the DEVELOPMENT stage
// of every function.
func (m *Mock) ListFunctions(_ context.Context, stage, marker string, maxItems int) ([]driver.Function, string, error) {
	if maxItems < 1 {
		return nil, "", fmt.Errorf("%w: MaxItems must be at least 1", driver.ErrInvalidArgument)
	}

	all := m.functions.All()
	recs := make([]functionRecord, 0, len(all))

	for name := range all {
		recs = append(recs, all[name])
	}

	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })

	var items []driver.Function

	for i := range recs {
		f, err := m.stageView(&recs[i], stage)
		if errors.Is(err, driver.ErrNoSuchFunctionExists) {
			continue
		}

		if err != nil {
			return nil, "", err
		}

		items = append(items, *f)
	}

	page, next := pageAfterID(items, marker, maxItems, func(f *driver.Function) string { return f.Name })

	return page, next, nil
}

// TestFunction validates a test request. The emulator embeds no JavaScript
// engine, so it cannot run the function and always reports TestFunctionFailed.
func (m *Mock) TestFunction(_ context.Context, name, ifMatch, stage string, event []byte) error {
	if strings.TrimSpace(ifMatch) == "" {
		return driver.ErrInvalidIfMatchVersion
	}

	rec, ok := m.functions.Get(name)
	if !ok {
		return driver.ErrNoSuchFunctionExists
	}

	f, err := m.stageView(&rec, stage)
	if err != nil {
		return err
	}

	if ifMatch != f.ETag {
		return driver.ErrPreconditionFailed
	}

	if len(event) == 0 {
		return fmt.Errorf("%w: EventObject is required", driver.ErrInvalidArgument)
	}

	return driver.ErrTestFunctionFailed
}
