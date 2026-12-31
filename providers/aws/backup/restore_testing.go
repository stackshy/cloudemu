package backup

import (
	"context"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Restore testing limits and defaults from the AWS Backup API reference.
const (
	defaultTestStartWindowHours = 24
	maxTestWindowHours          = 168
	defaultSelectionWindowDays  = 30
	maxSelectionWindowDays      = 365
)

// testNamePattern is the constraint on restore testing plan and selection names.
var testNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{1,50}$`)

func testAlgorithms() []string { return []string{"LATEST_WITHIN_WINDOW", "RANDOM_WITHIN_WINDOW"} }

func testPointTypes() []string { return []string{"CONTINUOUS", "SNAPSHOT"} }

// testResourceTypes are the resource types restore testing supports.
func testResourceTypes() []string {
	return []string{TypeAurora, TypeDocumentDB, TypeDynamoDB, TypeEBS, TypeEC2, TypeEFS, typeFSx, TypeNeptune, TypeRDS, typeS3}
}

func validateTestName(field, name string) error {
	if name == "" {
		return missingParam(field + " is required")
	}

	if !testNamePattern.MatchString(name) {
		return invalidParam("Invalid %s: %s", field, name)
	}

	return nil
}

func validatePointSelection(s *driver.RestoreTestingRecoveryPointSelection) error {
	if s == nil {
		return missingParam("RecoveryPointSelection is required")
	}

	if s.Algorithm == "" || len(s.IncludeVaults) == 0 || len(s.RecoveryPointTypes) == 0 {
		return missingParam("RecoveryPointSelection requires Algorithm, IncludeVaults and RecoveryPointTypes")
	}

	if !slices.Contains(testAlgorithms(), s.Algorithm) {
		return invalidParam("Invalid Algorithm: %s", s.Algorithm)
	}

	for _, t := range s.RecoveryPointTypes {
		if !slices.Contains(testPointTypes(), t) {
			return invalidParam("Invalid RecoveryPointType: %s", t)
		}
	}

	if s.SelectionWindowDays < 1 || s.SelectionWindowDays > maxSelectionWindowDays {
		return invalidParam("SelectionWindowDays must be between 1 and %d", maxSelectionWindowDays)
	}

	return nil
}

func validateTestPlan(p *driver.RestoreTestingPlan) error {
	if err := requireParams("ScheduleExpression", p.ScheduleExpression); err != nil {
		return err
	}

	if p.StartWindowHours < 1 || p.StartWindowHours > maxTestWindowHours {
		return invalidParam("StartWindowHours must be between 1 and %d", maxTestWindowHours)
	}

	return validatePointSelection(p.Selection)
}

func copyTestPlan(p *driver.RestoreTestingPlan) *driver.RestoreTestingPlan {
	out := *p
	out.Tags = copyTags(p.Tags)

	if s := p.Selection; s != nil {
		c := *s
		c.IncludeVaults = copyStrings(s.IncludeVaults)
		c.ExcludeVaults = copyStrings(s.ExcludeVaults)
		c.RecoveryPointTypes = copyStrings(s.RecoveryPointTypes)
		out.Selection = &c
	}

	return &out
}

// CreateRestoreTestingPlan creates a restore testing plan.
func (m *Mock) CreateRestoreTestingPlan(_ context.Context, in *driver.RestoreTestingPlan) (*driver.RestoreTestingPlan, error) {
	in = orEmpty(in)

	if err := validateTestName("RestoreTestingPlanName", in.Name); err != nil {
		return nil, err
	}

	p := copyTestPlan(in)
	if p.StartWindowHours == 0 {
		p.StartWindowHours = defaultTestStartWindowHours
	}

	if p.Selection != nil && p.Selection.SelectionWindowDays == 0 {
		p.Selection.SelectionWindowDays = defaultSelectionWindowDays
	}

	if err := validateTestPlan(p); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.testPlans.Get(in.Name); ok {
		if in.CreatorRequestID != "" && existing.CreatorRequestID == in.CreatorRequestID {
			return copyTestPlan(&existing), nil
		}

		return nil, alreadyExists("Restore testing plan %s already exists", in.Name)
	}

	p.Arn = m.arn(kindRestoreTestPlan, in.Name+"-"+idgen.UUID())
	p.CreationTime = m.now()
	p.LastUpdateTime = p.CreationTime
	m.testPlans.Set(in.Name, *p)

	return copyTestPlan(p), nil
}

// GetRestoreTestingPlan returns a restore testing plan by name.
func (m *Mock) GetRestoreTestingPlan(_ context.Context, name string) (*driver.RestoreTestingPlan, error) {
	p, ok := m.testPlans.Get(name)
	if !ok {
		return nil, notFound("Restore testing plan %s not found", name)
	}

	return copyTestPlan(&p), nil
}

// mergePointSelection applies the members an update sets.
func mergePointSelection(dst, src *driver.RestoreTestingRecoveryPointSelection) {
	if src.Algorithm != "" {
		dst.Algorithm = src.Algorithm
	}

	if src.IncludeVaults != nil {
		dst.IncludeVaults = copyStrings(src.IncludeVaults)
	}

	if src.ExcludeVaults != nil {
		dst.ExcludeVaults = copyStrings(src.ExcludeVaults)
	}

	if src.RecoveryPointTypes != nil {
		dst.RecoveryPointTypes = copyStrings(src.RecoveryPointTypes)
	}

	if src.SelectionWindowDays != 0 {
		dst.SelectionWindowDays = src.SelectionWindowDays
	}
}

// UpdateRestoreTestingPlan changes the members the update sets.
func (m *Mock) UpdateRestoreTestingPlan(_ context.Context, in *driver.UpdateRestoreTestingPlanInput) (*driver.RestoreTestingPlan, error) {
	in = orEmpty(in)

	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.testPlans.Get(in.Name)
	if !ok {
		return nil, notFound("Restore testing plan %s not found", in.Name)
	}

	p := copyTestPlan(&stored)

	if in.ScheduleExpression != nil {
		p.ScheduleExpression = *in.ScheduleExpression
	}

	if in.ScheduleTimezone != nil {
		p.ScheduleTimezone = *in.ScheduleTimezone
	}

	if in.StartWindowHours != nil {
		p.StartWindowHours = *in.StartWindowHours
	}

	if in.Selection != nil {
		mergePointSelection(p.Selection, in.Selection)
	}

	if err := validateTestPlan(p); err != nil {
		return nil, err
	}

	p.LastUpdateTime = m.now()
	m.testPlans.Set(in.Name, *p)

	return copyTestPlan(p), nil
}

// DeleteRestoreTestingPlan deletes a plan that has no selections left.
func (m *Mock) DeleteRestoreTestingPlan(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.testPlans.Has(name) {
		return notFound("Restore testing plan %s not found", name)
	}

	if n := len(m.testSelectionsOf(name)); n > 0 {
		return invalidRequest("Restore testing plan %s cannot be deleted: %d selection(s) still reference it", name, n)
	}

	m.testPlans.Delete(name)

	return nil
}

// ListRestoreTestingPlans returns a page of the plans ordered by name.
func (m *Mock) ListRestoreTestingPlans(
	_ context.Context, page driver.Page,
) (plans []*driver.RestoreTestingPlan, nextToken string, err error) {
	return listCopies(m.testPlans.SortedValues(), copyTestPlan, page)
}

// testSelectionKey keys a selection by plan and name. Neither can hold a slash.
func testSelectionKey(planName, name string) string { return planName + "/" + name }

func (m *Mock) testSelectionsOf(planName string) []driver.RestoreTestingSelection {
	var out []driver.RestoreTestingSelection

	all := m.testSels.SortedValues()
	for i := range all {
		if all[i].PlanName == planName {
			out = append(out, all[i])
		}
	}

	return out
}

func copyTestSelection(s *driver.RestoreTestingSelection) *driver.RestoreTestingSelection {
	out := *s
	out.ProtectedResourceArns = copyStrings(s.ProtectedResourceArns)
	out.MetadataOverrides = copyTags(s.MetadataOverrides)
	out.Conditions = copyTestConditions(s.Conditions)

	return &out
}

func copyTestConditions(in *driver.ProtectedResourceConditions) *driver.ProtectedResourceConditions {
	if in == nil {
		return nil
	}

	return &driver.ProtectedResourceConditions{
		StringEquals:    append([]driver.KeyValue(nil), in.StringEquals...),
		StringNotEquals: append([]driver.KeyValue(nil), in.StringNotEquals...),
	}
}

// viewTestSelection is a copy of a selection with its plan's ARN.
func (m *Mock) viewTestSelection(s *driver.RestoreTestingSelection) *driver.RestoreTestingSelection {
	out := copyTestSelection(s)
	if p, ok := m.testPlans.Get(s.PlanName); ok {
		out.PlanArn = p.Arn
	}

	return out
}

// wildcard selects every protected resource of a type.
const wildcard = "*"

func validateTestSelection(s *driver.RestoreTestingSelection) error {
	if err := requireParams("IamRoleArn", s.IamRoleArn, "ProtectedResourceType", s.ProtectedResourceType); err != nil {
		return err
	}

	if err := validateRoleARN(s.IamRoleArn); err != nil {
		return err
	}

	if !slices.Contains(testResourceTypes(), s.ProtectedResourceType) {
		return invalidParam("Invalid ProtectedResourceType: %s", s.ProtectedResourceType)
	}

	if len(s.ProtectedResourceArns) > 1 && slices.Contains(s.ProtectedResourceArns, wildcard) {
		return invalidParam("ProtectedResourceArns takes either %s or resource ARNs, not both", wildcard)
	}

	if s.ValidationWindowHours < 0 || s.ValidationWindowHours > maxTestWindowHours {
		return invalidParam("ValidationWindowHours must be between 1 and %d", maxTestWindowHours)
	}

	return nil
}

// CreateRestoreTestingSelection adds a selection to a restore testing plan.
func (m *Mock) CreateRestoreTestingSelection(
	_ context.Context, in *driver.RestoreTestingSelection,
) (*driver.RestoreTestingSelection, error) {
	in = orEmpty(in)

	if err := validateTestName("RestoreTestingSelectionName", in.Name); err != nil {
		return nil, err
	}

	if err := validateTestSelection(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.testPlans.Has(in.PlanName) {
		return nil, notFound("Restore testing plan %s not found", in.PlanName)
	}

	key := testSelectionKey(in.PlanName, in.Name)

	if existing, ok := m.testSels.Get(key); ok {
		if in.CreatorRequestID != "" && existing.CreatorRequestID == in.CreatorRequestID {
			return m.viewTestSelection(&existing), nil
		}

		return nil, alreadyExists("Restore testing selection %s already exists", in.Name)
	}

	s := copyTestSelection(in)
	s.CreationTime = m.now()
	s.LastUpdateTime = s.CreationTime
	m.testSels.Set(key, *s)

	return m.viewTestSelection(s), nil
}

func (m *Mock) testSelection(planName, name string) (driver.RestoreTestingSelection, error) {
	s, ok := m.testSels.Get(testSelectionKey(planName, name))
	if !ok {
		return s, notFound("Restore testing selection %s not found in plan %s", name, planName)
	}

	return s, nil
}

// GetRestoreTestingSelection returns a selection of a plan.
func (m *Mock) GetRestoreTestingSelection(_ context.Context, planName, name string) (*driver.RestoreTestingSelection, error) {
	s, err := m.testSelection(planName, name)
	if err != nil {
		return nil, err
	}

	return m.viewTestSelection(&s), nil
}

// UpdateRestoreTestingSelection changes the members the update sets.
func (m *Mock) UpdateRestoreTestingSelection(
	_ context.Context, in *driver.UpdateRestoreTestingSelectionInput,
) (*driver.RestoreTestingSelection, error) {
	in = orEmpty(in)

	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.testSelection(in.PlanName, in.Name)
	if err != nil {
		return nil, err
	}

	if in.IamRoleArn != nil {
		s.IamRoleArn = *in.IamRoleArn
	}

	if in.ProtectedResourceArns != nil {
		s.ProtectedResourceArns = copyStrings(in.ProtectedResourceArns)
	}

	if in.Conditions != nil {
		s.Conditions = copyTestConditions(in.Conditions)
	}

	if in.MetadataOverrides != nil {
		s.MetadataOverrides = copyTags(in.MetadataOverrides)
	}

	if in.ValidationWindowHours != nil {
		s.ValidationWindowHours = *in.ValidationWindowHours
	}

	if err := validateTestSelection(&s); err != nil {
		return nil, err
	}

	s.LastUpdateTime = m.now()
	m.testSels.Set(testSelectionKey(in.PlanName, in.Name), s)

	return m.viewTestSelection(&s), nil
}

// DeleteRestoreTestingSelection removes a selection from a plan.
func (m *Mock) DeleteRestoreTestingSelection(_ context.Context, planName, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.testSels.Delete(testSelectionKey(planName, name)) {
		return notFound("Restore testing selection %s not found in plan %s", name, planName)
	}

	return nil
}

// ListRestoreTestingSelections returns a page of a plan's selections ordered by
// name.
func (m *Mock) ListRestoreTestingSelections(
	_ context.Context, planName string, page driver.Page,
) (selections []*driver.RestoreTestingSelection, nextToken string, err error) {
	if !m.testPlans.Has(planName) {
		return nil, "", notFound("Restore testing plan %s not found", planName)
	}

	return listCopies(m.testSelectionsOf(planName), m.viewTestSelection, page)
}
