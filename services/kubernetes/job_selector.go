package kubernetes

import (
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
)

// Job defaulting and selector generation (pkg/apis/batch/v1 defaults and
// pkg/registry/batch/job strategy). Unless spec.manualSelector is true, the
// apiserver selects a Job's Pods by its UID and labels the pod template to
// match; clients such as Terraform read spec.selector back and rely on it.

const (
	kindJobDefaultBackoffLimit = int64(6)
	jobCompletionNonIndexed    = "NonIndexed"
	causeFieldSelector         = "spec.selector"
	causeFieldTemplateLabels   = "spec.template.metadata.labels"
)

// prepareJob defaults a new Job, generates its selector and validates it. It
// writes a 422 and returns false for an invalid one.
func prepareJob(w http.ResponseWriter, obj *unstructured.Unstructured) bool {
	defaultJobSpec(obj)

	if !manualJobSelector(obj) {
		generateJobSelector(obj)
	}

	causes := validateJobSelector(obj)
	if len(causes) == 0 {
		return true
	}

	writeInvalid(w, kindJob, obj.GetName(),
		"Job.batch \""+obj.GetName()+"\" is invalid: "+causes[0].Field+": "+causes[0].Message, causes)

	return false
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
func validateJobSelector(obj *unstructured.Unstructured) []metav1.StatusCause {
	selector, ok := jobSelector(obj)
	if !ok {
		return []metav1.StatusCause{invalidCause(causeFieldSelector, "Required value")}
	}

	var causes []metav1.StatusCause

	lbls := jobTemplateLabels(obj)

	if !manualJobSelector(obj) {
		expected := generatedJobLabels(obj)

		for key, value := range expected {
			if lbls[key] != value {
				causes = append(causes, invalidCause(causeFieldTemplateLabels+"["+key+"]",
					"Invalid value: must be '"+value+"'"))
			}
		}

		if !selector.Matches(labels.Set(expected)) {
			causes = append(causes, invalidCause(causeFieldSelector, "Invalid value: `selector` not auto-generated"))
		}
	}

	if !selector.Matches(labels.Set(lbls)) {
		causes = append(causes, invalidCause(causeFieldTemplateLabels,
			"Invalid value: `selector` does not match template `labels`"))
	}

	return causes
}

func jobSelector(obj *unstructured.Unstructured) (labels.Selector, bool) {
	raw, found, _ := unstructured.NestedMap(obj.Object, "spec", "selector")
	if !found {
		return nil, false
	}

	var parsed metav1.LabelSelector
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &parsed); err != nil {
		return nil, false
	}

	selector, err := metav1.LabelSelectorAsSelector(&parsed)

	return selector, err == nil
}

func invalidCause(field, message string) metav1.StatusCause {
	return metav1.StatusCause{Type: metav1.CauseTypeFieldValueInvalid, Field: field, Message: message}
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
