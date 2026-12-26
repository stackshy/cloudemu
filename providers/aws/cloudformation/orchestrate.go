package cloudformation

import (
	"context"
	"slices"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// stackResourceType is the pseudo resource type CloudFormation uses for the
// stack-level events in the stream.
const stackResourceType = "AWS::CloudFormation::Stack"

// CreateStack validates the template, records the stack as CREATE_IN_PROGRESS,
// then provisions its resources in dependency order. A provisioning failure
// rolls the stack back (deleting what was created) and leaves it
// ROLLBACK_COMPLETE, reported through the stack status and events, not as an
// API error, mirroring CloudFormation's asynchronous create. A template that
// needs an unacknowledged capability is refused before anything is created.
//
// Under AsyncSettle the stack stays CREATE_IN_PROGRESS for the settle window
// and its events arrive one after another. A retry with the
// ClientRequestToken of the create returns the stack it made.
func (m *Mock) CreateStack(ctx context.Context, in *cfn.CreateStackInput) (*cfn.Stack, error) {
	m.settle(ctx)

	if in.StackName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "stack name is required")
	}

	if prior, err := m.retriedCreate(in); prior != nil || err != nil {
		return prior, err
	}

	onFailure, err := createFailureMode(in)
	if err != nil {
		return nil, err
	}

	body, err := m.templateBody(ctx, in.TemplateBody, in.TemplateURL)
	if err != nil {
		return nil, err
	}

	t, err := cfn.ParseTemplate(body)
	if err != nil {
		return nil, err
	}

	params, paramValues, err := m.mergeParameters(ctx, t, in.Parameters)
	if err != nil {
		return nil, err
	}

	stackID := m.newStackID(in.StackName)
	resolver := m.newResolver(in.StackName, stackID, paramValues, in.NotificationARNs)

	effective, err := resolver.Prepare(t)
	if err != nil {
		return nil, err
	}

	if cerr := cfn.CheckCapabilities(t, in.Capabilities); cerr != nil {
		return nil, cerr
	}

	if lerr := m.checkStackLimit(); lerr != nil {
		return nil, lerr
	}

	policy, err := m.policyBody(ctx, in.StackPolicyBody, in.StackPolicyURL, msgBothPolicies)
	if err != nil {
		return nil, err
	}

	now := m.clock.Now()
	created := &stackData{
		resolved:    map[string]cfn.ResolvedResource{},
		deleteIDs:   map[string]string{},
		props:       map[string]map[string]any{},
		stackPolicy: policy,
		stack: cfn.Stack{
			ID: stackID, Name: in.StackName, Status: cfn.StatusCreateInProgress,
			Description: t.Description, Parameters: params, Tags: in.Tags,
			Capabilities: in.Capabilities, TemplateBody: body,
			CreationTime: now, LastUpdated: now, NotificationARNs: in.NotificationARNs,
			DisableRollback:             onFailure == cfn.OnStackFailureDoNothing,
			EnableTerminationProtection: in.EnableTerminationProtection,
			RetainExceptOnCreate:        in.RetainExceptOnCreate,
			TimeoutInMinutes:            in.TimeoutInMinutes,
		},
	}

	created.recordToken(in.ClientRequestToken, actionCreateStack)
	m.startCursor(created)

	sd := m.ref(created)

	// Held until the create is done or pending, before the stack is visible.
	unlock := sd.lockOp(ctx)
	defer unlock()

	if !m.claimStackSlot(in.StackName, created) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "Stack [%s] already exists", in.StackName)
	}

	m.emitStackEvent(sd, cfn.StatusCreateInProgress, "User Initiated")

	m.provision(ctx, sd, effective, resolver, &pendingOp{OnFailure: onFailure})

	out := sd.read().snapshotStack()

	return &out, nil
}

// retriedCreate returns the stack a CreateStack with the same
// ClientRequestToken already made, or the TokenAlreadyExistsException for a
// token another operation of that stack used.
func (m *Mock) retriedCreate(in *cfn.CreateStackInput) (*cfn.Stack, error) {
	if in.ClientRequestToken == "" {
		return nil, nil
	}

	sd, _, ok := m.findStack(in.StackName)
	if !ok || sd.stack.Status == cfn.StatusDeleteComplete {
		return nil, nil
	}

	retry, err := sd.checkToken(in.ClientRequestToken, actionCreateStack)
	if err != nil || !retry {
		return nil, err
	}

	out := sd.snapshotStack()

	return &out, nil
}

// provision creates the resources of a new stack, then ends the create in
// op's last phase.
func (m *Mock) provision(ctx context.Context, sd *stackRef, t *cfn.Template, res *cfn.Resolver, op *pendingOp) {
	var failures []applyFailure

	if _, f := m.bindImports(sd, t, res, nil); f != nil {
		failures = []applyFailure{*f}
	} else {
		failures, _ = m.converge(ctx, sd, t, res, convergeOpts{stopOnFailure: true})
	}

	op.Kind = opCreate
	if len(failures) > 0 {
		op.Failure = failureSummary(failures)
	}

	m.finish(ctx, sd, op)
}

// completeCreate ends a create. On a failure OnFailure decides what happens
// next: ROLLBACK deletes what was created and leaves ROLLBACK_COMPLETE,
// DO_NOTHING keeps it and leaves CREATE_FAILED, and DELETE deletes the stack.
func (m *Mock) completeCreate(ctx context.Context, sd *stackRef, op *pendingOp) {
	sd.finishChangeSet(op.ChangeSetID, op.Failure == "")

	if op.Failure == "" {
		m.emitStackEvent(sd, cfn.StatusCreateComplete, "")
		return
	}

	reason := op.Failure

	switch op.OnFailure {
	case cfn.OnStackFailureDoNothing:
		m.emitStackEvent(sd, cfn.StatusCreateFailed, reason)
	case cfn.OnStackFailureDelete:
		m.emitStackEvent(sd, cfn.StatusDeleteInProgress, reason+" Delete requested by user.")
		m.finishDelete(ctx, sd, teardownOpts{rollbackOfCreate: true})
	default:
		reason += " Rollback requested by user."
		m.emitStackEvent(sd, cfn.StatusRollbackInProgress, reason)

		if tf := m.teardown(ctx, sd, teardownOpts{rollbackOfCreate: true}); len(tf) > 0 {
			m.emitStackEvent(sd, cfn.StatusRollbackFailed, failureSummary(tf))
			return
		}

		m.emitTerminalEvent(sd, cfn.StatusRollbackComplete, reason)
	}
}

// createFailureMode resolves CreateStack's OnFailure and DisableRollback to
// the one failure mode they name.
func createFailureMode(in *cfn.CreateStackInput) (string, error) {
	modes := []string{cfn.OnStackFailureDoNothing, cfn.OnStackFailureRollback, cfn.OnStackFailureDelete}

	switch {
	case in.OnFailure != "" && in.DisableRollback:
		return "", cerrors.New(cerrors.InvalidArgument, msgFailureAndRollback)
	case in.OnFailure != "" && !slices.Contains(modes, in.OnFailure):
		return "", cerrors.Newf(cerrors.InvalidArgument, msgFieldEnum, in.OnFailure, "onFailure", strings.Join(modes, ", "))
	case in.OnFailure != "":
		return in.OnFailure, nil
	case in.DisableRollback:
		return cfn.OnStackFailureDoNothing, nil
	default:
		return cfn.OnStackFailureRollback, nil
	}
}

// claimStackSlot atomically inserts sd for name, or replaces a prior
// DELETE_COMPLETE stack, returning false when an active stack already holds the
// name. The atomicity (SetIfAbsent, otherwise a store-locked Update) closes the
// concurrent-CreateStack race in which two callers both create the same name
// and the second Set orphans the first's already-provisioned resources.
func (m *Mock) claimStackSlot(name string, sd *stackData) bool {
	if m.stacks.SetIfAbsent(name, sd) {
		return true
	}

	claimed := false

	m.stacks.Update(name, func(existing *stackData) *stackData {
		if existing.stack.Status == cfn.StatusDeleteComplete {
			claimed = true
			return sd
		}

		return existing
	})

	return claimed
}

// mergeParameters resolves each template parameter to a value (supplied, else
// its default). It rejects undeclared keys, missing values and values that
// break a constraint. An SSM parameter type is resolved from Parameter Store.
// The returned map holds the values Ref sees.
func (m *Mock) mergeParameters(
	ctx context.Context, t *cfn.Template, provided []cfn.Parameter,
) ([]cfn.Parameter, map[string]string, error) {
	given := make(map[string]string, len(provided))

	var undeclared []string

	for _, p := range provided {
		given[p.Key] = p.Value

		if _, ok := t.Parameters[p.Key]; !ok {
			undeclared = append(undeclared, p.Key)
		}
	}

	if len(undeclared) > 0 {
		sort.Strings(undeclared)

		return nil, nil, cerrors.Newf(cerrors.InvalidArgument,
			"Parameters: [%s] do not exist in the template", strings.Join(undeclared, ", "))
	}

	out, err := parameterValues(t, given)
	if err != nil {
		return nil, nil, err
	}

	values := make(map[string]string, len(out))

	for i := range out {
		if cerr := m.checkParameter(ctx, t, &out[i]); cerr != nil {
			return nil, nil, cerr
		}

		values[out[i].Key] = effectiveValue(&out[i])
	}

	return out, values, nil
}

// parameterValues picks each parameter's value, supplied or default, and
// reports the ones with neither.
func parameterValues(t *cfn.Template, given map[string]string) ([]cfn.Parameter, error) {
	names := make([]string, 0, len(t.Parameters))
	for name := range t.Parameters {
		names = append(names, name)
	}

	sort.Strings(names)

	out := make([]cfn.Parameter, 0, len(names))

	var missing []string

	for _, name := range names {
		def := t.Parameters[name]

		value, ok := given[name]
		if !ok && def.Default != nil {
			value, ok = cfn.Stringify(def.Default), true
		}

		if !ok {
			missing = append(missing, name)
			continue
		}

		out = append(out, cfn.Parameter{Key: name, Value: value, NoEcho: def.NoEcho})
	}

	if len(missing) > 0 {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Parameters: [%s] must have values", strings.Join(missing, ", "))
	}

	return out, nil
}

// checkParameter checks one value against its constraints and resolves an
// SSM parameter type.
func (m *Mock) checkParameter(ctx context.Context, t *cfn.Template, p *cfn.Parameter) error {
	def := t.Parameters[p.Key]

	if err := cfn.CheckParameterValue(p.Key, &def, p.Value); err != nil {
		return err
	}

	if _, isSSM := cfn.SSMValueType(def.Type); !isSSM {
		return nil
	}

	resolved, err := m.resolveSSMParameter(ctx, p.Value)
	if err != nil {
		return err
	}

	p.ResolvedValue = resolved

	return nil
}

// effectiveValue is the value Ref returns for a stored parameter.
func effectiveValue(p *cfn.Parameter) string {
	if p.ResolvedValue != "" {
		return p.ResolvedValue
	}

	return p.Value
}

func resolveProps(resolver *cfn.Resolver, raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return map[string]any{}, nil
	}

	resolved, err := resolver.Resolve(raw)
	if err != nil {
		return nil, err
	}

	out, ok := resolved.(map[string]any)
	if !ok {
		// Properties was an Fn::If that chose AWS::NoValue.
		out = map[string]any{}
	}

	return out, nil
}

func resolveOutputs(resolver *cfn.Resolver, t *cfn.Template) ([]cfn.Output, error) {
	if len(t.Outputs) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(t.Outputs))
	for name := range t.Outputs {
		names = append(names, name)
	}

	sort.Strings(names)

	out := make([]cfn.Output, 0, len(names))

	for _, name := range names {
		od := t.Outputs[name]

		val, err := resolver.ResolveString(od.Value)
		if err != nil {
			return nil, err
		}

		o := cfn.Output{Key: name, Value: val, Description: od.Description}
		if od.Export != nil {
			o.ExportName, _ = resolver.ResolveString(od.Export.Name)
		}

		out = append(out, o)
	}

	return out, nil
}

func (m *Mock) newResolver(name, id string, paramValues map[string]string, notificationARNs []string) *cfn.Resolver {
	return &cfn.Resolver{
		Params:           paramValues,
		Resources:        map[string]cfn.ResolvedResource{},
		Region:           m.region,
		AccountID:        m.accountID,
		StackName:        name,
		StackID:          id,
		NotificationARNs: notificationARNs,
		Exports:          m.exportValues(id),
	}
}

func (m *Mock) emitStackEvent(sd *stackRef, status, reason string) {
	sd.edit(func(cur *stackData) {
		cur.stack.Status = status
		cur.stack.StatusReason = reason
		cur.stack.Events = append(cur.stack.Events, m.event(cur, cur.stack.Name, cur.stack.ID, stackResourceType, status, reason))
	})
}

// emitTerminalEvent records a terminal status whose event row has no reason,
// while the stack keeps stackReason, the cause a reader of DescribeStacks sees.
func (m *Mock) emitTerminalEvent(sd *stackRef, status, stackReason string) {
	sd.edit(func(cur *stackData) {
		cur.stack.Status = status
		cur.stack.StatusReason = stackReason
		cur.stack.Events = append(cur.stack.Events, m.event(cur, cur.stack.Name, cur.stack.ID, stackResourceType, status, ""))
	})
}

func (m *Mock) emitResourceEvent(sd *stackRef, logicalID, physicalID, rtype, status, reason string) {
	sd.edit(func(cur *stackData) {
		cur.stack.Events = append(cur.stack.Events, m.event(cur, logicalID, physicalID, rtype, status, reason))
	})
}

// event builds a StackEvent stamped with a fresh id, the time eventTime
// gives and the running operation's ClientRequestToken. It runs inside an
// edit. Equal timestamps, as under a FakeClock, stay ordered by append
// position, which DescribeStackEvents preserves.
func (m *Mock) event(sd *stackData, logicalID, physicalID, rtype, status, reason string) cfn.StackEvent {
	return cfn.StackEvent{
		EventID: idgen.UUID(), StackID: sd.stack.ID, StackName: sd.stack.Name,
		LogicalID: logicalID, PhysicalID: physicalID, ResourceType: rtype,
		Status: status, StatusReason: reason, Timestamp: m.eventTime(sd),
		ClientRequestToken: sd.opToken,
	}
}

func (m *Mock) applyStackMeta(sd *stackRef, in *cfn.UpdateStackInput, p *updatePlan) {
	sd.edit(func(cur *stackData) {
		cur.stack.TemplateBody = p.body
		cur.stack.Parameters = p.params
		cur.stack.Description = p.description
		cur.stack.NotificationARNs = p.notificationARNs
		cur.stack.LastUpdated = m.clock.Now()

		if in.Tags != nil {
			cur.stack.Tags = in.Tags
		}

		if in.Capabilities != nil {
			cur.stack.Capabilities = in.Capabilities
		}

		if p.newPolicy != "" {
			cur.stackPolicy = p.newPolicy
		}
	})
}

// priorState snapshots the metadata an update is about to overwrite, so a
// failed update can revert to it.
func (sd *stackData) priorState() priorState {
	return priorState{
		templateBody:     sd.stack.TemplateBody,
		params:           append([]cfn.Parameter(nil), sd.stack.Parameters...),
		description:      sd.stack.Description,
		outputs:          append([]cfn.Output(nil), sd.stack.Outputs...),
		notificationARNs: append([]string(nil), sd.stack.NotificationARNs...),
	}
}

// revertStackMeta restores the metadata and outputs captured before an update
// that later failed.
func (m *Mock) revertStackMeta(sd *stackRef, prior *priorState) {
	sd.edit(func(cur *stackData) {
		cur.stack.TemplateBody = prior.templateBody
		cur.stack.Parameters = prior.params
		cur.stack.Description = prior.description
		cur.stack.Outputs = prior.outputs
		cur.stack.NotificationARNs = prior.notificationARNs
		cur.stack.LastUpdated = m.clock.Now()
	})
}

// paramValuesFrom projects stored stack parameters into the name→value map
// the resolver consumes.
func paramValuesFrom(params []cfn.Parameter) map[string]string {
	out := make(map[string]string, len(params))
	for i := range params {
		out[params[i].Key] = effectiveValue(&params[i])
	}

	return out
}

func (*Mock) upsertResource(sd *stackRef, res *cfn.StackResource) {
	sd.edit(func(cur *stackData) {
		for i := range cur.stack.Resources {
			if cur.stack.Resources[i].LogicalID == res.LogicalID {
				cur.stack.Resources[i] = *res
				return
			}
		}

		cur.stack.Resources = append(cur.stack.Resources, *res)
	})
}

func (*Mock) removeResource(sd *stackRef, logicalID string) {
	sd.edit(func(cur *stackData) {
		out := cur.stack.Resources[:0]

		for _, r := range cur.stack.Resources {
			if r.LogicalID != logicalID {
				out = append(out, r)
			}
		}

		cur.stack.Resources = out
	})
}

// forgetAll drops the resolved/order bookkeeping after a full teardown.
func (*Mock) forgetAll(sd *stackRef) {
	sd.edit(func(cur *stackData) {
		cur.provisionOrder = nil
		cur.resolved = map[string]cfn.ResolvedResource{}
		cur.deleteIDs = map[string]string{}
		cur.props = map[string]map[string]any{}
		cur.policies = nil
		cur.imports = nil
	})
}

func (*Mock) resourceTypes(sd *stackData) map[string]string {
	out := make(map[string]string, len(sd.stack.Resources))
	for _, r := range sd.stack.Resources {
		out[r.LogicalID] = r.Type
	}

	return out
}
