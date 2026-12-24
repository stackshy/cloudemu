package fis

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/services/fis/driver"
)

// CreateExperimentTemplate provisions a new experiment template synchronously
// with stable computed fields (id, arn, creationTime, lastUpdateTime). The
// actions, targets and stop conditions are stored verbatim. A repeated
// clientToken within the dedup window returns the live template already created
// for it (as it reads now, after any update) instead of minting a second one;
// once that template is deleted the token creates afresh.
func (m *Mock) CreateExperimentTemplate(
	ctx context.Context, in *driver.CreateExperimentTemplateInput,
) (*driver.ExperimentTemplate, error) {
	now := m.now()

	return idempotency.Do(ctx, m.templateTokens, in.ClientToken, now, m.GetExperimentTemplate,
		func() (*driver.ExperimentTemplate, error) { return m.createExperimentTemplate(in, now) },
		func(t *driver.ExperimentTemplate) string { return t.ID })
}

// createExperimentTemplate validates the request and stores one new template.
func (m *Mock) createExperimentTemplate(
	in *driver.CreateExperimentTemplateInput, now time.Time,
) (*driver.ExperimentTemplate, error) {
	if in.Description == "" {
		return nil, validation("description is required")
	}

	if in.RoleArn == "" {
		return nil, validation("roleArn is required")
	}

	if len(in.StopConditions) == 0 {
		return nil, validation("at least one stop condition is required")
	}

	if len(in.Actions) == 0 {
		return nil, validation("at least one action is required")
	}

	if err := validateStopConditions(in.StopConditions); err != nil {
		return nil, err
	}

	if err := validateStartAfter(in.Actions); err != nil {
		return nil, err
	}

	if err := validateActionTargets(in.Actions, in.Targets); err != nil {
		return nil, err
	}

	id := templateID()

	t := driver.ExperimentTemplate{
		ID:                id,
		Arn:               m.templateARN(id),
		Description:       in.Description,
		RoleArn:           in.RoleArn,
		Actions:           copyActions(in.Actions),
		Targets:           copyTargets(in.Targets),
		StopConditions:    copyStopConditions(in.StopConditions),
		LogConfiguration:  copyLogConfiguration(in.LogConfiguration),
		ExperimentOptions: resolveExperimentOptions(in.ExperimentOptions),
		Tags:              copyTags(in.Tags),
		CreationTime:      now,
		LastUpdateTime:    now,
	}

	m.templates.Set(id, t)

	out := copyTemplate(&t)

	return &out, nil
}

// validateStopConditions rejects a stop condition with an unknown source.
func validateStopConditions(conditions []driver.StopCondition) error {
	for _, sc := range conditions {
		if sc.Source != stopSourceAlarm && sc.Source != stopSourceNone {
			return validation("invalid stop condition source %q: must be %s or %s",
				sc.Source, stopSourceAlarm, stopSourceNone)
		}
	}

	return nil
}

// validateActionTargets rejects an action that names a target the template does
// not define.
func validateActionTargets(actions map[string]driver.Action, targets map[string]driver.Target) error {
	for name, a := range actions {
		for _, target := range a.Targets {
			if _, ok := targets[target]; !ok {
				return validation("action %q refers to undefined target %q", name, target)
			}
		}
	}

	return nil
}

// validateStartAfter rejects an action that starts after one the template does
// not define.
func validateStartAfter(actions map[string]driver.Action) error {
	for name, a := range actions {
		for _, pred := range a.StartAfter {
			if _, ok := actions[pred]; !ok {
				return validation("action %q starts after undefined action %q", name, pred)
			}
		}
	}

	return nil
}

// resolveExperimentOptions applies the real-service defaults for an experiment
// template's options when the caller supplies none or leaves a field blank.
func resolveExperimentOptions(in *driver.ExperimentOptions) driver.ExperimentOptions {
	out := driver.ExperimentOptions{
		AccountTargeting:          accountTargetingSingle,
		EmptyTargetResolutionMode: emptyResolutionFail,
	}

	if in == nil {
		return out
	}

	if in.AccountTargeting != "" {
		out.AccountTargeting = in.AccountTargeting
	}

	if in.EmptyTargetResolutionMode != "" {
		out.EmptyTargetResolutionMode = in.EmptyTargetResolutionMode
	}

	return out
}

// GetExperimentTemplate returns a copy of the template.
func (m *Mock) GetExperimentTemplate(_ context.Context, id string) (*driver.ExperimentTemplate, error) {
	t, ok := m.templates.Get(id)
	if !ok {
		return nil, notFound("experiment template %s not found", id)
	}

	out := copyTemplate(&t)

	return &out, nil
}

// UpdateExperimentTemplate replaces the members present in the request and
// advances lastUpdateTime. id, arn and creationTime are stable. A rejected
// update leaves the template unchanged.
func (m *Mock) UpdateExperimentTemplate(
	_ context.Context, in *driver.UpdateExperimentTemplateInput,
) (*driver.ExperimentTemplate, error) {
	var (
		out driver.ExperimentTemplate
		err error
	)

	now := m.now()

	found := m.templates.Update(in.ID, func(cur driver.ExperimentTemplate) driver.ExperimentTemplate {
		t := cur
		applyTemplateUpdate(&t, in)

		if err = validateTemplateUpdate(&t, in); err != nil {
			return cur
		}

		t.LastUpdateTime = now
		out = copyTemplate(&t)

		return t
	})
	if !found {
		return nil, notFound("experiment template %s not found", in.ID)
	}

	if err != nil {
		return nil, err
	}

	return &out, nil
}

// validateTemplateUpdate checks the updated template t, but only the members in
// touches, so a template restored from an older snapshot stays editable.
func validateTemplateUpdate(t *driver.ExperimentTemplate, in *driver.UpdateExperimentTemplateInput) error {
	if in.StopConditions != nil {
		if err := validateStopConditions(t.StopConditions); err != nil {
			return err
		}
	}

	if in.Actions != nil {
		if err := validateStartAfter(t.Actions); err != nil {
			return err
		}
	}

	if in.Actions != nil || in.Targets != nil {
		return validateActionTargets(t.Actions, t.Targets)
	}

	return nil
}

// applyTemplateUpdate replaces the members of t that are present in the request.
func applyTemplateUpdate(t *driver.ExperimentTemplate, in *driver.UpdateExperimentTemplateInput) {
	if in.Description != nil {
		t.Description = *in.Description
	}

	if in.RoleArn != nil {
		t.RoleArn = *in.RoleArn
	}

	if in.Actions != nil {
		t.Actions = copyActions(*in.Actions)
	}

	if in.Targets != nil {
		t.Targets = copyTargets(*in.Targets)
	}

	if in.StopConditions != nil {
		t.StopConditions = copyStopConditions(*in.StopConditions)
	}

	if in.LogConfiguration != nil {
		t.LogConfiguration = copyLogConfiguration(in.LogConfiguration)
	}

	if in.ExperimentOptions != nil {
		t.ExperimentOptions = mergeExperimentOptions(t.ExperimentOptions, in.ExperimentOptions)
	}
}

// mergeExperimentOptions overlays the non-empty fields of an update onto the
// stored options; the real API's UpdateExperimentTemplate only touches supplied
// members.
func mergeExperimentOptions(cur driver.ExperimentOptions, upd *driver.ExperimentOptions) driver.ExperimentOptions {
	if upd.AccountTargeting != "" {
		cur.AccountTargeting = upd.AccountTargeting
	}

	if upd.EmptyTargetResolutionMode != "" {
		cur.EmptyTargetResolutionMode = upd.EmptyTargetResolutionMode
	}

	return cur
}

// DeleteExperimentTemplate removes a template and returns its last description.
func (m *Mock) DeleteExperimentTemplate(_ context.Context, id string) (*driver.ExperimentTemplate, error) {
	t, ok := m.templates.Get(id)
	if !ok {
		return nil, notFound("experiment template %s not found", id)
	}

	out := copyTemplate(&t)

	m.templates.Delete(id)

	return &out, nil
}

// ListExperimentTemplates returns a deterministic page of templates ordered by id.
func (m *Mock) ListExperimentTemplates(
	_ context.Context, page driver.Page,
) ([]*driver.ExperimentTemplate, string, error) {
	stored := m.templates.SortedValues()
	start, end, next := paginate(len(stored), page)
	out := make([]*driver.ExperimentTemplate, 0, end-start)

	for i := start; i < end; i++ {
		t := copyTemplate(&stored[i])
		out = append(out, &t)
	}

	return out, next, nil
}
