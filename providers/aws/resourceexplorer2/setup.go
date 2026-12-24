package resourceexplorer2

import (
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const maxSetupPage = 100

var (
	regionPattern = regexp.MustCompile(`^[a-z-]+-[a-z]+-\d$`)
	taskIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// setupTask is a finished CreateResourceExplorerSetup or
// DeleteResourceExplorerSetup run, reported as in progress until ReadyAt.
type setupTask struct {
	Regions []driver.RegionStatus `json:"regions"`
	ReadyAt time.Time             `json:"readyAt,omitzero"`
}

func validateRegions(field string, regions []string) error {
	for _, r := range regions {
		if !regionPattern.MatchString(r) {
			return validation("%s: %q is not a Region name", field, r)
		}
	}

	return nil
}

func validateCreateSetup(in *driver.CreateSetupInput) error {
	if len(in.Regions) == 0 {
		return validation("RegionList must have at least 1 item")
	}

	if len(in.AggregatorRegions) > 1 {
		return validation("AggregatorRegions can have at most 1 item")
	}

	if err := validateRegions("RegionList", in.Regions); err != nil {
		return err
	}

	if err := validateRegions("AggregatorRegions", in.AggregatorRegions); err != nil {
		return err
	}

	return validateViewName(in.ViewName)
}

// CreateResourceExplorerSetup creates an index and a view in each listed
// Region, and promotes the aggregator Region's index. The outcome per Region is
// read with GetResourceExplorerSetup.
func (m *Mock) CreateResourceExplorerSetup(_ context.Context, in driver.CreateSetupInput) (string, error) {
	if err := validateCreateSetup(&in); err != nil {
		return "", err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	aggregator := ""

	if len(in.AggregatorRegions) == 1 {
		aggregator = in.AggregatorRegions[0]

		if cur := m.reg.aggregator(); cur != "" && cur != aggregator {
			return "", conflict("the account already has an aggregator index in Region %s", cur)
		}

		if !slices.Contains(in.Regions, aggregator) && !slices.Contains(m.reg.indexedRegions(), aggregator) {
			return "", validation("AggregatorRegions: Region %s has no index and is not in RegionList", aggregator)
		}
	}

	regions := uniqueSorted(in.Regions)
	steps := make([]driver.SetupStep, len(regions))

	for i, region := range regions {
		steps[i] = m.setupIndex(region)
	}

	if aggregator != "" {
		m.promote(aggregator)
	}

	task := &setupTask{Regions: make([]driver.RegionStatus, 0, len(regions))}

	for i, region := range regions {
		idx := m.viewIndex(m.reg.regions[region].Index)
		st := driver.RegionStatus{Region: region, IndexStep: steps[i], Index: &idx}
		m.setupView(&st, in.ViewName)
		task.Regions = append(task.Regions, st)
	}

	return m.addTask(task), nil
}

// setupIndex gives region an explicit index; one that exists already is left
// alone and reported as skipped. The caller holds the write lock.
func (m *Mock) setupIndex(region string) driver.SetupStep {
	if cur := m.reg.region(region).Index; cur != nil && !cur.Implicit {
		return driver.SetupStep{Status: driver.StatusSkipped}
	}

	m.createIndex(region)

	return driver.SetupStep{Status: driver.StatusSucceeded}
}

func (m *Mock) promote(region string) {
	rec := m.reg.regions[region].Index
	rec.Implicit = false

	if rec.Type != driver.IndexTypeAggregator {
		m.setType(rec, driver.IndexTypeAggregator)
	}
}

// setupView creates the setup's view in st.Region, or records why it could not.
// The caller holds the write lock.
func (m *Mock) setupView(st *driver.RegionStatus, name string) {
	if v := m.reg.viewNamed(st.Region, name); v != nil {
		st.ViewStep = driver.SetupStep{
			Status: driver.StatusFailed, ErrorCode: driver.ExConflict,
			ErrorMessage: "a view named " + name + " already exists: " + v.ARN,
		}

		return
	}

	rec := m.addView(st.Region, &driver.View{
		Name: name, Owner: m.opts.AccountID, Scope: "arn:aws:iam::" + m.opts.AccountID + ":root",
	})
	v := cloneView(&rec.View)
	st.View = &v
	st.ViewStep = driver.SetupStep{Status: driver.StatusSucceeded}
}

// DeleteResourceExplorerSetup removes the index and views of the listed
// Regions, or of every Region.
func (m *Mock) DeleteResourceExplorerSetup(_ context.Context, in driver.DeleteSetupInput) (string, error) {
	if in.AllRegions && len(in.Regions) > 0 {
		return "", validation("RegionList must not be set when DeleteInAllRegions is true")
	}

	if !in.AllRegions && len(in.Regions) == 0 {
		return "", validation("set RegionList or DeleteInAllRegions")
	}

	if err := validateRegions("RegionList", in.Regions); err != nil {
		return "", err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	regions := uniqueSorted(in.Regions)
	if in.AllRegions {
		regions = m.reg.indexedRegions()
	}

	task := &setupTask{Regions: make([]driver.RegionStatus, 0, len(regions))}
	for _, region := range regions {
		task.Regions = append(task.Regions, m.teardown(region))
	}

	return m.addTask(task), nil
}

// teardown empties region. What was not there is reported as skipped. The
// caller holds the write lock.
func (m *Mock) teardown(region string) driver.RegionStatus {
	out := driver.RegionStatus{
		Region:    region,
		IndexStep: driver.SetupStep{Status: driver.StatusSkipped},
		ViewStep:  driver.SetupStep{Status: driver.StatusSkipped},
	}

	st, ok := m.reg.regions[region]
	if !ok {
		return out
	}

	if st.Index != nil {
		idx := m.viewIndex(st.Index)
		out.Index = &idx
		out.IndexStep.Status = driver.StatusSucceeded
	}

	if len(st.Views) > 0 {
		out.ViewStep.Status = driver.StatusSucceeded
	}

	m.reg.regions[region] = &regionState{Views: map[string]*viewRecord{}}

	return out
}

func (m *Mock) addTask(task *setupTask) string {
	if d := m.opts.SettleDuration(settle.DefaultResourceIndexSettle); d > 0 {
		task.ReadyAt = m.now().Add(d)
	}

	id := idgen.UUID()
	m.reg.tasks[id] = task

	return id
}

// GetResourceExplorerSetup returns a setup task's outcome per Region.
func (m *Mock) GetResourceExplorerSetup(
	_ context.Context, taskID string, page driver.Page,
) (regions []driver.RegionStatus, nextToken string, err error) {
	if !taskIDPattern.MatchString(taskID) {
		return nil, "", validation("TaskId must be a UUID")
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	task, ok := m.reg.tasks[taskID]
	if !ok {
		return nil, "", notFound("setup task not found: %s", taskID)
	}

	items, next, err := paginate(task.Regions, page, maxSetupPage)
	if err != nil {
		return nil, "", err
	}

	pending := m.now().Before(task.ReadyAt)
	out := make([]driver.RegionStatus, len(items))

	for i := range items {
		out[i] = observeSetup(&items[i], pending)
	}

	return out, next, nil
}

// observeSetup copies a stored status, showing steps still pending as in progress.
func observeSetup(st *driver.RegionStatus, pending bool) driver.RegionStatus {
	out := *st

	if pending {
		out.Index, out.View = nil, nil
		out.IndexStep = driver.SetupStep{Status: driver.StatusInProgress}
		out.ViewStep = driver.SetupStep{Status: driver.StatusInProgress}

		return out
	}

	if st.Index != nil {
		idx := *st.Index
		out.Index = &idx
	}

	if st.View != nil {
		v := cloneView(st.View)
		out.View = &v
	}

	return out
}

func uniqueSorted(in []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(in)))
}
