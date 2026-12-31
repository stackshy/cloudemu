package kubernetes

import (
	"fmt"
	"maps"
	"slices"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// Job defaulting and selector generation (pkg/apis/batch/v1 defaults and
// pkg/registry/batch/job strategy). Unless spec.manualSelector is true, the
// apiserver selects a Job's Pods by its UID and labels the pod template to
// match; clients such as Terraform read spec.selector back and rely on it.

const (
	kindJobDefaultBackoffLimit = int64(6)
	jobCompletionNonIndexed    = "NonIndexed"
)

// prepareJob defaults a new Job, generates its selector and validates it. It
// answers 422 for an invalid one.
func prepareJob(obj *unstructured.Unstructured) error {
	defaultJobSpec(obj)

	if !manualJobSelector(obj) {
		generateJobSelector(obj)
	}

	errs := validateJobSelector(obj)
	errs = append(errs, validateJobRestartPolicy(obj, "spec")...)

	return invalidFields(batchv1.GroupName, kindJob, obj.GetName(), errs)
}

// prepareCronJob validates the Job template of a new CronJob. It answers 422
// for an invalid one.
func prepareCronJob(obj *unstructured.Unstructured) error {
	return invalidFields(batchv1.GroupName, obj.GetKind(), obj.GetName(), validateJobRestartPolicy(obj, "spec", "jobTemplate", "spec"))
}

// validateJobRestartPolicy applies the apiserver's rule for the Pods of the
// JobSpec at jobSpec: they run to completion, so Always and no value are refused.
func validateJobRestartPolicy(obj *unstructured.Unstructured, jobSpec ...string) field.ErrorList {
	fields := append(slices.Clone(jobSpec), "template", "spec", "restartPolicy")
	path := field.NewPath(fields[0], fields[1:]...)

	value, _, _ := unstructured.NestedString(obj.Object, fields...)

	switch policy := corev1.RestartPolicy(value); policy {
	case corev1.RestartPolicyNever:
		return nil
	case corev1.RestartPolicyOnFailure:
		failurePolicy, _, _ := unstructured.NestedFieldNoCopy(obj.Object, append(slices.Clone(jobSpec), "podFailurePolicy")...)
		if failurePolicy == nil {
			return nil
		}

		return field.ErrorList{field.Invalid(path, policy,
			fmt.Sprintf("only %q is supported when podFailurePolicy is specified", corev1.RestartPolicyNever))}
	case corev1.RestartPolicyAlways, "":
		return field.ErrorList{field.Required(path,
			fmt.Sprintf("valid values: %q, %q", corev1.RestartPolicyOnFailure, corev1.RestartPolicyNever))}
	default:
		return field.ErrorList{field.NotSupported(path, policy,
			[]corev1.RestartPolicy{corev1.RestartPolicyOnFailure, corev1.RestartPolicyNever})}
	}
}

// invalidFields answers 422 with one cause per error, or nil without errors.
// group is empty for the core kinds.
func invalidFields(group, kind, name string, errs field.ErrorList) error {
	if len(errs) == 0 {
		return nil
	}

	causes := make([]Cause, 0, len(errs))
	for _, e := range errs {
		causes = append(causes, Cause{
			Type: metav1.CauseType(e.Type), Field: e.Field, Message: e.ErrorBody(),
		})
	}

	qualified := schema.GroupKind{Group: group, Kind: kind}

	return invalid(kind, name, fmt.Sprintf("%s %q is invalid: %v", qualified.String(), name, errs.ToAggregate()), causes)
}

// defaultJobSpec fills the JobSpec fields the apiserver defaults.
func defaultJobSpec(obj *unstructured.Unstructured) {
	spec, ok := obj.Object["spec"].(map[string]any)
	if !ok {
		return
	}

	setDefault := func(field string, value any) {
		if spec[field] == nil {
			spec[field] = value
		}
	}

	if spec["completions"] == nil && spec["parallelism"] == nil {
		spec["completions"] = int64(1)
	}

	setDefault("parallelism", int64(1))
	setDefault("completionMode", jobCompletionNonIndexed)
	setDefault("suspend", false)
	setDefault("manualSelector", false)

	if spec["podFailurePolicy"] != nil {
		setDefault("podReplacementPolicy", string(batchv1.Failed))
	} else {
		setDefault("podReplacementPolicy", string(batchv1.TerminatingOrFailed))
	}

	if spec["backoffLimitPerIndex"] == nil {
		setDefault("backoffLimit", kindJobDefaultBackoffLimit)
	}

	if len(obj.GetLabels()) == 0 {
		if lbls := jobTemplateLabels(obj); len(lbls) > 0 {
			obj.SetLabels(lbls)
		}
	}
}

func manualJobSelector(obj *unstructured.Unstructured) bool {
	manual, _, _ := unstructured.NestedBool(obj.Object, "spec", "manualSelector")

	return manual
}

func jobTemplateLabels(obj *unstructured.Unstructured) map[string]string {
	lbls, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")

	return lbls
}

// generatedJobLabels are the labels the Job's pod template must carry.
func generatedJobLabels(obj *unstructured.Unstructured) map[string]string {
	uid := string(obj.GetUID())

	return map[string]string{
		jobNameLabel: obj.GetName(), jobNameLegacyLabel: obj.GetName(),
		jobControllerUIDLabel: uid, jobControllerUIDLegacyLabel: uid,
	}
}

// generateJobSelector adds the controller-uid selector and the pod template
// labels it selects, keeping any value the user already set.
func generateJobSelector(obj *unstructured.Unstructured) {
	lbls := jobTemplateLabels(obj)
	if lbls == nil {
		lbls = map[string]string{}
	}

	for key, value := range generatedJobLabels(obj) {
		if _, ok := lbls[key]; !ok {
			lbls[key] = value
		}
	}

	_ = unstructured.SetNestedStringMap(obj.Object, lbls, "spec", "template", "metadata", "labels")

	match, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "selector", "matchLabels")
	if match == nil {
		match = map[string]string{}
	}

	if _, ok := match[jobControllerUIDLabel]; !ok {
		match[jobControllerUIDLabel] = string(obj.GetUID())
	}

	_ = unstructured.SetNestedStringMap(obj.Object, match, "spec", "selector", "matchLabels")
}

// validateJobSelector applies the apiserver's selector rules: the selector
// matches the pod template and, when generated, only the generated labels.
func validateJobSelector(obj *unstructured.Unstructured) field.ErrorList {
	selectorPath := field.NewPath("spec", "selector")
	labelsPath := field.NewPath("spec", "template", "metadata", "labels")

	parsed, selector, ok := jobSelector(obj)
	if !ok {
		return field.ErrorList{field.Required(selectorPath, "")}
	}

	var errs field.ErrorList

	lbls := jobTemplateLabels(obj)

	if !manualJobSelector(obj) {
		expected := generatedJobLabels(obj)

		for _, key := range slices.Sorted(maps.Keys(expected)) {
			if lbls[key] != expected[key] {
				errs = append(errs, field.Invalid(labelsPath.Key(key), lbls[key], "must be '"+expected[key]+"'"))
			}
		}

		if !selector.Matches(labels.Set(expected)) {
			errs = append(errs, field.Invalid(selectorPath, parsed, "`selector` not auto-generated"))
		}
	}

	if !selector.Matches(labels.Set(lbls)) {
		errs = append(errs, field.Invalid(labelsPath, lbls, "`selector` does not match template `labels`"))
	}

	return errs
}

func jobSelector(obj *unstructured.Unstructured) (*metav1.LabelSelector, labels.Selector, bool) {
	raw, found, _ := unstructured.NestedMap(obj.Object, "spec", "selector")
	if !found {
		return nil, nil, false
	}

	parsed := &metav1.LabelSelector{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, parsed); err != nil {
		return nil, nil, false
	}

	selector, err := metav1.LabelSelectorAsSelector(parsed)

	return parsed, selector, err == nil
}

// keepJobSelector carries the generated selector and template labels of cur
// over to a replacement that omits them: both are immutable.
func keepJobSelector(cur, next *unstructured.Unstructured) {
	if manualJobSelector(cur) {
		return
	}

	defaultJobSpec(next)

	if _, found, _ := unstructured.NestedMap(next.Object, "spec", "selector"); found {
		return
	}

	selector, found, _ := unstructured.NestedMap(cur.Object, "spec", "selector")
	if !found {
		return
	}

	_ = unstructured.SetNestedMap(next.Object, selector, "spec", "selector")

	lbls := jobTemplateLabels(next)
	if lbls == nil {
		lbls = map[string]string{}
	}

	old := jobTemplateLabels(cur)

	for key := range generatedJobLabels(cur) {
		if value, ok := old[key]; ok {
			lbls[key] = value
		}
	}

	_ = unstructured.SetNestedStringMap(next.Object, lbls, "spec", "template", "metadata", "labels")
}
