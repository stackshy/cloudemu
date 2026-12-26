package cloudformation

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// Error and status texts of the change set operations.
const (
	msgNoChanges = "The submitted information didn't contain changes. " +
		"Submit different information to create a change set."
	msgStackMissing          = "Stack [%s] does not exist"
	msgStackExists           = "Stack [%s] already exists and cannot be created again with the changeSet [%s]."
	msgChangeSetExists       = "ChangeSet [%s] already exists"
	msgChangeSetNotFound     = "ChangeSet [%s] does not exist"
	msgNeedStackName         = "StackName must be specified if ChangeSetName is not specified as an ARN."
	msgCannotExecuteStatus   = "ChangeSet [%s] cannot be executed in its current status of [%s]"
	msgCannotExecuteExec     = "ChangeSet [%s] cannot be executed in its current execution status of [%s]"
	msgCannotDelete          = "ChangeSet [%s] cannot be deleted in its current execution status of [%s]"
	msgOnFailureDeleteUpdate = "OnStackFailure DELETE is only valid when ChangeSetType is CREATE."
	msgBothFailureOptions    = "You cannot specify both OnStackFailure and DisableRollback."
	msgImportUnsupported     = "ChangeSetType IMPORT is not supported."
	msgInvalidNextToken      = "Invalid NextToken"
	msgFieldPattern          = "1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: " +
		"Member must satisfy regular expression pattern: %s"
	msgFieldLength = "1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: " +
		"Member must have length less than or equal to %d"
	msgFieldEnum = "1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: " +
		"Member must satisfy enum value set: [%s]"
)

const (
	// changeSetNamePattern is the ChangeSetName constraint.
	changeSetNamePattern = "[a-zA-Z][-a-zA-Z0-9]*"
	changeSetNameMaxLen  = 128
	// changeSetsPageSize is the number of summaries a ListChangeSets page holds.
	changeSetsPageSize = 100
	// changesPageBytes is the size at which DescribeChangeSet pages its
	// changes.
	changesPageBytes = 1 << 20
)

// changeSetRecord is a stored change set. ChangeSet is what reads report.
// The other fields are the request values the execution applies. Nil tags,
// capabilities and topics keep the stack's own.
type changeSetRecord struct {
	ChangeSet        cfn.ChangeSet     `json:"changeSet"`
	Template         string            `json:"template"`
	Tags             map[string]string `json:"tags"`
	Capabilities     []string          `json:"capabilities"`
	NotificationARNs []string          `json:"notificationArns"`
	// ClientToken is the CreateChangeSet token, and ExecuteToken the
	// ExecuteChangeSet token of the execution that ran.
	ClientToken  string `json:"clientToken,omitempty"`
	ExecuteToken string `json:"executeToken,omitempty"`
}

// CreateChangeSet plans a change set. ChangeSetType CREATE plans a new stack
// and, when the name is free, records it as REVIEW_IN_PROGRESS. UPDATE, the
// default, plans an update of a live stack. The plan is worked out at once, so
// the change set is CREATE_COMPLETE and AVAILABLE, or FAILED when it would
// change nothing. A template or parameter error is returned and nothing is
// stored.
func (m *Mock) CreateChangeSet(ctx context.Context, in *cfn.CreateChangeSetInput) (*cfn.ChangeSet, error) {
	m.settle(ctx)

	if err := validateChangeSetInput(in); err != nil {
		return nil, err
	}

	if prior := m.retriedChangeSet(in); prior != nil {
		return prior, nil
	}

	var (
		sd  *stackRef
		rec *changeSetRecord
		err error
	)

	if in.ChangeSetType == cfn.ChangeSetTypeCreate {
		sd, rec, err = m.planCreateChangeSet(ctx, in)
	} else {
		sd, rec, err = m.planUpdateChangeSet(ctx, in)
	}

	if err != nil {
		return nil, err
	}

	out := rec.ChangeSet

	if aerr := sd.addChangeSet(rec); aerr != nil {
		return nil, aerr
	}

	return &out, nil
}

// retriedChangeSet returns the change set an earlier request with the same
// name and ClientToken made, or nil.
func (m *Mock) retriedChangeSet(in *cfn.CreateChangeSetInput) *cfn.ChangeSet {
	if in.ClientToken == "" {
		return nil
	}

	sd, _, ok := m.findStack(in.StackName)
	if !ok {
		return nil
	}

	rec := sd.changeSet(func(cs *cfn.ChangeSet) bool { return cs.Name == in.ChangeSetName })
	if rec == nil {
		return nil
	}

	if rec.ClientToken != in.ClientToken {
		return nil
	}

	out := rec.ChangeSet

	return &out
}

// validateChangeSetInput checks the request fields and defaults the type.
func validateChangeSetInput(in *cfn.CreateChangeSetInput) error {
	if in.StackName == "" {
		return cerrors.New(cerrors.InvalidArgument, "StackName is required")
	}

	if err := checkChangeSetName(in.ChangeSetName); err != nil {
		return err
	}

	if in.ChangeSetType == "" {
		in.ChangeSetType = cfn.ChangeSetTypeUpdate
	}

	types := []string{cfn.ChangeSetTypeCreate, cfn.ChangeSetTypeUpdate, cfn.ChangeSetTypeImport}
	if !slices.Contains(types, in.ChangeSetType) {
		return cerrors.Newf(cerrors.InvalidArgument, msgFieldEnum, in.ChangeSetType, "changeSetType", strings.Join(types, ", "))
	}

	if in.ChangeSetType == cfn.ChangeSetTypeImport {
		return cerrors.New(cerrors.InvalidArgument, msgImportUnsupported)
	}

	modes := []string{cfn.OnStackFailureDoNothing, cfn.OnStackFailureRollback, cfn.OnStackFailureDelete}
	if in.OnStackFailure != "" && !slices.Contains(modes, in.OnStackFailure) {
		return cerrors.Newf(cerrors.InvalidArgument, msgFieldEnum, in.OnStackFailure, "onStackFailure", strings.Join(modes, ", "))
	}

	if in.OnStackFailure == cfn.OnStackFailureDelete && in.ChangeSetType != cfn.ChangeSetTypeCreate {
		return cerrors.New(cerrors.InvalidArgument, msgOnFailureDeleteUpdate)
	}

	return nil
}

func checkChangeSetName(name string) error {
	if len(name) > changeSetNameMaxLen {
		return cerrors.Newf(cerrors.InvalidArgument, msgFieldLength, name, "changeSetName", changeSetNameMaxLen)
	}

	if !validChangeSetName(name) {
		return cerrors.Newf(cerrors.InvalidArgument, msgFieldPattern, name, "changeSetName", changeSetNamePattern)
	}

	return nil
}

// validChangeSetName reports whether name matches changeSetNamePattern.
func validChangeSetName(name string) bool {
	for i, r := range name {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !letter && (i == 0 || (r != '-' && (r < '0' || r > '9'))) {
			return false
		}
	}

	return name != ""
}

// planCreateChangeSet plans a CREATE change set. It joins a stack already in
// REVIEW_IN_PROGRESS, or makes one once the template checks out.
func (m *Mock) planCreateChangeSet(ctx context.Context, in *cfn.CreateChangeSetInput) (*stackRef, *changeSetRecord, error) {
	review, err := m.reviewStack(in)
	if err != nil {
		return nil, nil, err
	}

	if review != nil {
		sd := m.ref(review)

		rec, perr := m.planNewStack(ctx, in, sd.name, sd.id)

		return sd, rec, perr
	}

	name, stackID := in.StackName, m.newStackID(in.StackName)

	rec, err := m.planNewStack(ctx, in, name, stackID)
	if err != nil {
		return nil, nil, err
	}

	if lerr := m.checkStackLimit(); lerr != nil {
		return nil, nil, lerr
	}

	created := &stackData{
		resolved:  map[string]cfn.ResolvedResource{},
		deleteIDs: map[string]string{},
		props:     map[string]map[string]any{},
		stack: cfn.Stack{
			ID: stackID, Name: name, Status: cfn.StatusReviewInProgress, CreationTime: m.clock.Now(),
		},
	}

	if !m.claimStackSlot(name, created) {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, msgStackExists, name, in.ChangeSetName)
	}

	sd := m.ref(created)
	m.emitStackEvent(sd, cfn.StatusReviewInProgress, reasonUserInitiated)

	return sd, rec, nil
}

// reviewStack returns the REVIEW_IN_PROGRESS stack a CREATE change set
// joins, or nil when the name is free.
func (m *Mock) reviewStack(in *cfn.CreateChangeSetInput) (*stackData, error) {
	sd, byID, found := m.findStack(in.StackName)
	if found && sd.stack.Status == cfn.StatusDeleteComplete {
		found = false
	}

	switch {
	case found && sd.stack.Status != cfn.StatusReviewInProgress:
		return nil, cerrors.Newf(cerrors.InvalidArgument, msgStackExists, in.StackName, in.ChangeSetName)
	case !found && byID:
		return nil, cerrors.Newf(cerrors.InvalidArgument, msgStackMissing, in.StackName)
	case !found:
		return nil, nil
	}

	return sd, nil
}

// planNewStack checks a CREATE change set's template and parameters and
// lists every resource as an Add.
func (m *Mock) planNewStack(ctx context.Context, in *cfn.CreateChangeSetInput, name, stackID string) (*changeSetRecord, error) {
	body, err := m.templateBody(ctx, in.TemplateBody, in.TemplateURL)
	if err != nil {
		return nil, err
	}

	t, err := cfn.ParseTemplate(body)
	if err != nil {
		return nil, err
	}

	params, values, err := m.mergeParameters(ctx, t, in.Parameters)
	if err != nil {
		return nil, err
	}

	res := m.newResolver(name, stackID, values, in.NotificationARNs)

	effective, err := res.Prepare(t)
	if err != nil {
		return nil, err
	}

	if cerr := cfn.CheckCapabilities(t, in.Capabilities); cerr != nil {
		return nil, cerr
	}

	changes := cfn.PlanChanges(&cfn.ChangePlanInput{
		New: effective, NewProps: resolvableProps(effective, res), Registry: m.registry,
	})

	rec := m.newRecord(in, name, stackID, body, params)
	rec.ChangeSet.Changes = changes
	rec.ChangeSet.Tags = in.Tags
	rec.ChangeSet.NotificationARNs = in.NotificationARNs

	return rec, nil
}

// planUpdateChangeSet plans an UPDATE change set with the same planner
// UpdateStack uses.
func (m *Mock) planUpdateChangeSet(ctx context.Context, in *cfn.CreateChangeSetInput) (*stackRef, *changeSetRecord, error) {
	live, err := m.activeStack(in.StackName)
	if err != nil {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, msgStackMissing, in.StackName)
	}

	if uerr := checkUpdatable(live); uerr != nil {
		return nil, nil, uerr
	}

	sd := m.ref(live)

	uin := &cfn.UpdateStackInput{
		StackName: in.StackName, TemplateBody: in.TemplateBody, TemplateURL: in.TemplateURL,
		Parameters: in.Parameters, Tags: in.Tags, Capabilities: in.Capabilities,
		UsePreviousTemplate: in.UsePreviousTemplate, NotificationARNs: in.NotificationARNs,
	}

	plan, err := m.planUpdate(ctx, sd, uin)
	if err != nil {
		return nil, nil, err
	}

	rec := m.newRecord(in, sd.name, sd.id, plan.body, plan.params)
	rec.ChangeSet.NotificationARNs = plan.notificationARNs

	rec.ChangeSet.Tags = in.Tags
	if in.Tags == nil {
		rec.ChangeSet.Tags = maps.Clone(sd.read().stack.Tags)
	}

	if m.noChanges(sd.read(), plan, uin) {
		rec.ChangeSet.Status = cfn.ChangeSetStatusFailed
		rec.ChangeSet.StatusReason = msgNoChanges
		rec.ChangeSet.ExecutionStatus = cfn.ExecutionUnavailable

		return sd, rec, nil
	}

	rec.ChangeSet.Changes = m.planChanges(sd.read(), plan)

	return sd, rec, nil
}

// newRecord builds an AVAILABLE change set record from a request.
func (m *Mock) newRecord(in *cfn.CreateChangeSetInput, stackName, stackID, body string, params []cfn.Parameter) *changeSetRecord {
	return &changeSetRecord{
		ChangeSet: cfn.ChangeSet{
			ID:   idgen.AWSARN("cloudformation", m.region, m.accountID, "changeSet/"+in.ChangeSetName+"/"+idgen.UUID()),
			Name: in.ChangeSetName, StackID: stackID, StackName: stackName, Type: in.ChangeSetType,
			Description: in.Description, Status: cfn.ChangeSetStatusCreateComplete,
			ExecutionStatus: cfn.ExecutionAvailable, CreationTime: m.clock.Now(), Parameters: params,
			Capabilities: in.Capabilities, OnStackFailure: in.OnStackFailure,
		},
		Template: body, Tags: in.Tags, Capabilities: in.Capabilities, NotificationARNs: in.NotificationARNs,
		ClientToken: in.ClientToken,
	}
}

// planChanges lists what an update plan does to the stack's resources.
func (m *Mock) planChanges(sd *stackData, plan *updatePlan) []cfn.ResourceChange {
	live := make(map[string]cfn.LiveResource, len(sd.resolved))

	for id, rr := range sd.resolved {
		live[id] = cfn.LiveResource{PhysicalID: rr.RefValue, Props: sd.props[id]}
	}

	for id, lr := range live {
		lr.Type = sd.rowType(id)
		live[id] = lr
	}

	seedResolver(sd, plan.newT, plan.newRes)

	prior := paramValuesFrom(plan.prior.params)
	changed := map[string]bool{}

	for name, v := range paramValuesFrom(plan.params) {
		if old, ok := prior[name]; !ok || old != v {
			changed[name] = true
		}
	}

	return cfn.PlanChanges(&cfn.ChangePlanInput{
		Old: plan.oldT, New: plan.newT, Live: live, NewProps: resolvableProps(plan.newT, plan.newRes),
		ChangedParams: changed, Registry: m.registry,
	})
}

// resolvableProps resolves each resource's properties that can be resolved
// before execution.
func resolvableProps(t *cfn.Template, res *cfn.Resolver) map[string]map[string]any {
	out := make(map[string]map[string]any, len(t.Resources))

	for id, rdef := range t.Resources {
		if props, err := resolveProps(res, rdef.Properties); err == nil {
			out[id] = props
		}
	}

	return out
}

// addChangeSet stores a change set, refusing a duplicate name and a stack
// that no longer accepts one of its type.
func (sd *stackRef) addChangeSet(rec *changeSetRecord) error {
	cs := &rec.ChangeSet

	return sd.tryEdit(func(cur *stackData) error {
		if cur.changeSet(func(other *cfn.ChangeSet) bool { return other.Name == cs.Name }) != nil {
			return cfn.NewException(cfn.ExceptionAlreadyExists, cerrors.Newf(cerrors.AlreadyExists, msgChangeSetExists, cs.Name))
		}

		review := cur.stack.Status == cfn.StatusReviewInProgress

		switch {
		case cs.Type == cfn.ChangeSetTypeCreate && !review:
			return cerrors.Newf(cerrors.InvalidArgument, msgStackExists, cs.StackName, cs.Name)
		case cs.Type != cfn.ChangeSetTypeCreate && !updatableStatus(cur.stack.Status):
			return cerrors.Newf(cerrors.InvalidArgument, msgStackCannotUpdate, cur.stack.ID, cur.stack.Status)
		}

		cur.changeSets = append(cur.changeSets, rec)

		return nil
	})
}

func changeSetNotFound(nameOrID string) error {
	return cfn.NewException(cfn.ExceptionChangeSetNotFound,
		cerrors.Newf(cerrors.NotFound, msgChangeSetNotFound, nameOrID))
}

// lookupChangeSet finds a change set by ARN, or by name within stackName.
func (m *Mock) lookupChangeSet(nameOrID, stackName string) (*stackData, *changeSetRecord, error) {
	if strings.HasPrefix(nameOrID, "arn:") {
		for _, sd := range m.sortedStacks() {
			if rec := sd.changeSet(func(cs *cfn.ChangeSet) bool { return cs.ID == nameOrID }); rec != nil {
				return sd, rec, nil
			}
		}

		return nil, nil, changeSetNotFound(nameOrID)
	}

	if stackName == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, msgNeedStackName)
	}

	sd, _, ok := m.findStack(stackName)
	if !ok {
		return nil, nil, changeSetNotFound(nameOrID)
	}

	rec := sd.changeSet(func(cs *cfn.ChangeSet) bool { return cs.Name == nameOrID })
	if rec == nil {
		return nil, nil, changeSetNotFound(nameOrID)
	}

	return sd, rec, nil
}

func (sd *stackData) changeSetByID(id string) *changeSetRecord {
	return sd.changeSet(func(cs *cfn.ChangeSet) bool { return cs.ID == id })
}

func (sd *stackData) changeSet(match func(*cfn.ChangeSet) bool) *changeSetRecord {
	for _, rec := range sd.changeSets {
		if match(&rec.ChangeSet) {
			return rec
		}
	}

	return nil
}

// view returns a copy of a change set for a reader, with NoEcho parameter
// values masked.
func (rec *changeSetRecord) view() cfn.ChangeSet {
	cs := rec.ChangeSet
	cs.Parameters = maskParameters(cs.Parameters)
	cs.Tags = maps.Clone(cs.Tags)
	cs.Capabilities = slices.Clone(cs.Capabilities)
	cs.NotificationARNs = slices.Clone(cs.NotificationARNs)
	cs.Changes = slices.Clone(cs.Changes)

	return cs
}

// DescribeChangeSet returns a change set and one page of its changes.
// Property values are included only when IncludePropertyValues is set.
func (m *Mock) DescribeChangeSet(ctx context.Context, in *cfn.DescribeChangeSetInput) (*cfn.ChangeSet, error) {
	m.settle(ctx)

	_, rec, err := m.lookupChangeSet(in.ChangeSetName, in.StackName)
	if err != nil {
		return nil, err
	}

	cs := rec.view()

	if !in.IncludePropertyValues {
		for i := range cs.Changes {
			stripValues(&cs.Changes[i])
		}
	}

	cs.Changes, cs.NextToken, err = pageChanges(cs.Changes, in.NextToken)
	if err != nil {
		return nil, err
	}

	return &cs, nil
}

// stripValues drops a change's property values and contexts. The details
// are copied first, since the stored change shares them.
func stripValues(c *cfn.ResourceChange) {
	c.BeforeContext, c.AfterContext = "", ""
	c.Details = slices.Clone(c.Details)

	for i := range c.Details {
		t := &c.Details[i].Target
		t.BeforeValue, t.AfterValue, t.AttributeChangeType = "", "", ""
	}
}

// pageChanges returns the changes from token on that fit in one response.
// A page always holds at least one change.
func pageChanges(changes []cfn.ResourceChange, token string) ([]cfn.ResourceChange, string, error) {
	pt, err := pagination.DecodeToken(token)
	if err != nil || pt.Offset > len(changes) {
		return nil, "", cerrors.New(cerrors.InvalidArgument, msgInvalidNextToken)
	}

	end, size := pt.Offset, 0

	for end < len(changes) {
		b, _ := json.Marshal(changes[end])
		if end > pt.Offset && size+len(b) > changesPageBytes {
			break
		}

		size += len(b)
		end++
	}

	next := ""
	if end < len(changes) {
		next = pagination.EncodeToken(end)
	}

	return changes[pt.Offset:end], next, nil
}

// ListChangeSets returns one page of a stack's change sets in creation
// order.
func (m *Mock) ListChangeSets(ctx context.Context, in *cfn.ListChangeSetsInput) (*cfn.ChangeSetList, error) {
	m.settle(ctx)

	sd, err := m.activeStack(in.StackName)
	if err != nil {
		return nil, err
	}

	all := make([]cfn.ChangeSet, 0, len(sd.changeSets))

	for _, rec := range sd.changeSets {
		cs := rec.ChangeSet
		cs.Parameters, cs.Tags, cs.Capabilities, cs.NotificationARNs, cs.Changes = nil, nil, nil, nil, nil
		all = append(all, cs)
	}

	page, err := pagination.Paginate(all, in.NextToken, changeSetsPageSize)
	if err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, msgInvalidNextToken)
	}

	return &cfn.ChangeSetList{Summaries: page.Items, NextToken: page.NextPageToken}, nil
}

// ExecuteChangeSet runs an AVAILABLE change set. The stack's other change
// sets are deleted as it starts. OnStackFailure, or DisableRollback when the
// change set has none, decides what a failure does.
func (m *Mock) ExecuteChangeSet(ctx context.Context, in *cfn.ExecuteChangeSetInput) error {
	m.settle(ctx)

	found, rec, err := m.lookupChangeSet(in.ChangeSetName, in.StackName)
	if err != nil {
		return err
	}

	if _, terr := found.checkToken(in.ClientRequestToken, actionExecuteChangeSet); terr != nil {
		return terr
	}

	sd := m.ref(found)

	unlock := sd.lockOp(ctx)
	defer unlock()

	// Another operation may have run it or deleted it until now.
	if rec = sd.read().changeSetByID(rec.ChangeSet.ID); rec == nil {
		return changeSetNotFound(in.ChangeSetName)
	}

	retried := in.ClientRequestToken != "" && rec.ExecuteToken == in.ClientRequestToken
	err = executable(rec)

	if retried {
		return nil
	}

	if err != nil {
		return err
	}

	onFailure, err := failureMode(rec.ChangeSet.OnStackFailure, in.DisableRollback)
	if err != nil {
		return err
	}

	run := execution{
		rec: rec, onFailure: onFailure, token: in.ClientRequestToken,
		retainExceptOnCreate: in.RetainExceptOnCreate != nil && *in.RetainExceptOnCreate,
	}

	if rec.ChangeSet.Type == cfn.ChangeSetTypeCreate {
		return m.executeCreate(ctx, sd, &run)
	}

	return m.executeUpdate(ctx, sd, &run)
}

// execution is one ExecuteChangeSet call.
type execution struct {
	rec                  *changeSetRecord
	onFailure            string
	token                string
	retainExceptOnCreate bool
}

// executable rejects a change set that cannot run.
func executable(rec *changeSetRecord) error {
	cs := &rec.ChangeSet

	if cs.Status != cfn.ChangeSetStatusCreateComplete {
		return cfn.NewException(cfn.ExceptionInvalidChangeSetStatus,
			cerrors.Newf(cerrors.FailedPrecondition, msgCannotExecuteStatus, cs.ID, cs.Status))
	}

	if cs.ExecutionStatus != cfn.ExecutionAvailable {
		return cfn.NewException(cfn.ExceptionInvalidChangeSetStatus,
			cerrors.Newf(cerrors.FailedPrecondition, msgCannotExecuteExec, cs.ID, cs.ExecutionStatus))
	}

	return nil
}

// failureMode resolves what a failed execution does.
func failureMode(onStackFailure string, disableRollback *bool) (string, error) {
	switch {
	case onStackFailure != "" && disableRollback != nil:
		return "", cerrors.New(cerrors.InvalidArgument, msgBothFailureOptions)
	case onStackFailure != "":
		return onStackFailure, nil
	case disableRollback != nil && *disableRollback:
		return cfn.OnStackFailureDoNothing, nil
	default:
		return cfn.OnStackFailureRollback, nil
	}
}

// executeCreate creates the resources of a REVIEW_IN_PROGRESS stack.
func (m *Mock) executeCreate(ctx context.Context, sd *stackRef, run *execution) error {
	rec := run.rec

	t, err := cfn.ParseTemplate(rec.Template)
	if err != nil {
		return err
	}

	res := m.newResolver(sd.name, sd.id, paramValuesFrom(rec.ChangeSet.Parameters), rec.NotificationARNs)

	effective, err := res.Prepare(t)
	if err != nil {
		return err
	}

	isReview := func(s string) bool { return s == cfn.StatusReviewInProgress }

	err = m.beginExecute(sd, run, isReview, cfn.StatusCreateInProgress, func(s *cfn.Stack) {
		s.Parameters = rec.ChangeSet.Parameters
		s.Description = t.Description
		s.Tags = rec.Tags
		s.Capabilities = rec.Capabilities
		s.TemplateBody = rec.Template
		s.NotificationARNs = rec.NotificationARNs
		s.LastUpdated = m.clock.Now()
	})
	if err != nil {
		return err
	}

	m.provision(ctx, sd, effective, res, &pendingOp{OnFailure: run.onFailure, ChangeSetID: rec.ChangeSet.ID})

	return nil
}

// executeUpdate applies an UPDATE change set through the UpdateStack path.
func (m *Mock) executeUpdate(ctx context.Context, sd *stackRef, run *execution) error {
	rec := run.rec
	in := &cfn.UpdateStackInput{
		StackName: sd.name, TemplateBody: rec.Template, Parameters: rec.ChangeSet.Parameters,
		Tags: rec.Tags, Capabilities: rec.Capabilities, NotificationARNs: rec.NotificationARNs,
	}

	plan, err := m.planUpdate(ctx, sd, in)
	if err != nil {
		return err
	}

	if berr := m.beginExecute(sd, run, updatableStatus, cfn.StatusUpdateInProgress, nil); berr != nil {
		return berr
	}

	m.runUpdate(ctx, sd, in, plan, &pendingOp{OnFailure: run.onFailure, ChangeSetID: rec.ChangeSet.ID})

	return nil
}

// beginExecute starts a change set's execution in one locked step: it
// checks the change set and the stack status, deletes the stack's other
// change sets, applies setup to the stack and moves it to status.
func (m *Mock) beginExecute(
	sd *stackRef, run *execution, allowed func(string) bool, status string, setup func(*cfn.Stack),
) error {
	return sd.tryEdit(func(cur *stackData) error {
		rec := cur.changeSetByID(run.rec.ChangeSet.ID)
		if rec == nil {
			return changeSetNotFound(run.rec.ChangeSet.ID)
		}

		if err := executable(rec); err != nil {
			return err
		}

		if !allowed(cur.stack.Status) || cur.pending != nil {
			return cerrors.Newf(cerrors.InvalidArgument, msgStackCannotUpdate, cur.stack.ID, cur.stack.Status)
		}

		cur.recordToken(run.token, actionExecuteChangeSet)
		m.startCursor(cur)

		rec.ChangeSet.ExecutionStatus = cfn.ExecutionInProgress
		rec.ExecuteToken = run.token
		cur.changeSets = []*changeSetRecord{rec}

		if setup != nil {
			setup(&cur.stack)
		}

		cur.stack.ChangeSetID = rec.ChangeSet.ID
		cur.stack.DisableRollback = run.onFailure == cfn.OnStackFailureDoNothing
		cur.stack.RetainExceptOnCreate = run.retainExceptOnCreate
		cur.stack.Status = status
		cur.stack.StatusReason = reasonUserInitiated
		cur.stack.Events = append(cur.stack.Events,
			m.event(cur, cur.stack.Name, cur.stack.ID, stackResourceType, status, reasonUserInitiated))

		return nil
	})
}

// finishChangeSet records how the execution of change set id ended. An
// operation that no change set started passes "".
func (sd *stackRef) finishChangeSet(id string, ok bool) {
	if id == "" {
		return
	}

	sd.edit(func(cur *stackData) {
		for _, rec := range cur.changeSets {
			if rec.ChangeSet.ID != id {
				continue
			}

			rec.ChangeSet.ExecutionStatus = cfn.ExecutionComplete
			if !ok {
				rec.ChangeSet.ExecutionStatus = cfn.ExecutionFailed
			}
		}
	})
}

// obsoleteChangeSets marks the change sets an update made outdated.
func (sd *stackRef) obsoleteChangeSets() {
	sd.edit(func(cur *stackData) {
		for _, rec := range cur.changeSets {
			if rec.ChangeSet.ExecutionStatus == cfn.ExecutionAvailable {
				rec.ChangeSet.ExecutionStatus = cfn.ExecutionObsolete
			}
		}
	})
}

// DeleteChangeSet deletes a change set that is not executing. A stack in
// REVIEW_IN_PROGRESS stays when its last change set is deleted, as in AWS.
// Named within a stack that exists, a change set that is already gone is a
// successful no-op.
func (m *Mock) DeleteChangeSet(ctx context.Context, in *cfn.DeleteChangeSetInput) error {
	m.settle(ctx)

	sd, rec, err := m.lookupChangeSet(in.ChangeSetName, in.StackName)

	var named *cfn.ExceptionError
	if errors.As(err, &named) && named.Exception() == cfn.ExceptionChangeSetNotFound && in.StackName != "" &&
		!strings.HasPrefix(in.ChangeSetName, "arn:") {
		if _, serr := m.activeStack(in.StackName); serr != nil {
			return cerrors.Newf(cerrors.InvalidArgument, msgStackMissing, in.StackName)
		}

		return nil
	}

	if err != nil {
		return err
	}

	id := rec.ChangeSet.ID

	return m.ref(sd).tryEdit(func(cur *stackData) error {
		if r := cur.changeSetByID(id); r != nil && r.ChangeSet.ExecutionStatus == cfn.ExecutionInProgress {
			return cfn.NewException(cfn.ExceptionInvalidChangeSetStatus,
				cerrors.Newf(cerrors.FailedPrecondition, msgCannotDelete, id, r.ChangeSet.ExecutionStatus))
		}

		cur.changeSets = slices.DeleteFunc(cur.changeSets, func(r *changeSetRecord) bool { return r.ChangeSet.ID == id })

		return nil
	})
}
