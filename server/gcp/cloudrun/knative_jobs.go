package cloudrun

import (
	"maps"
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func jobScope(j *driver.Job) (project, location string) { return j.Project, j.Location }

func jobConfigFromV1(k *knRequest, body *knJob) driver.JobConfig {
	labels := maps.Clone(body.Metadata.Labels)
	location := labels[labelLocation]
	delete(labels, labelLocation)

	if k.region != "" {
		location = k.region
	}

	ann := copyAnnotations(body.Metadata.Annotations)

	delete(ann, annCreator)
	launchStage := takeAnnotation(ann, annLaunchStage)

	spec := &body.Spec.Template.Spec
	task := &spec.Template.Spec
	cfg := driver.JobConfig{
		Name: body.Metadata.Name, Location: location, Project: k.project, Labels: labels, Annotations: ann,
		TaskCount: spec.TaskCount, Parallelism: spec.Parallelism,
		ServiceAccount: task.ServiceAccountName, Containers: containersFromV1(task.Containers),
		KnativeAPI: true, LaunchStage: launchStage,
		Unreadable: unreadableAnnotations(body.Metadata.Annotations, body.Spec.Template.Metadata.Annotations),
		Settings:   driver.JobSettings{BinaryAuthorization: binAuthzFromV1(ann)},
	}

	execAnn := copyAnnotations(body.Spec.Template.Metadata.Annotations)

	cfg.ExecutionEnvironment = execEnvFromV1(takeAnnotation(execAnn, annExecEnv))
	cfg.VPCAccess = vpcFromV1(execAnn)
	cfg.Task = taskSettingsFromV1(execAnn, task.Volumes, task.NodeSelector, cfg.Containers)
	cfg.ExecutionTemplate = driver.ExecutionSettings{
		Labels: maps.Clone(body.Spec.Template.Metadata.Labels), Annotations: execAnn,
	}

	if task.MaxRetries != nil {
		cfg.MaxRetries, cfg.MaxRetriesSet = *task.MaxRetries, true
	}

	if task.TimeoutSeconds != 0 {
		cfg.Timeout = strconv.FormatInt(int64(task.TimeoutSeconds), 10) + "s"
	}

	return cfg
}

func jobToV1(k *knRequest, j *driver.Job) knJob {
	at := formatTime(j.UpdateTime)
	ann := copyAnnotations(j.Annotations)
	binAuthzToV1(ann, j.Settings.BinaryAuthorization)
	setLaunchStage(ann, j.LaunchStage)

	aliases := secretAliases(j.ExecutionTemplate.Annotations[annSecrets], j.Task.Volumes, j.Containers)
	out := knJob{
		APIVersion: runVersion,
		Kind:       "Job",
		Metadata: knMeta{
			Name: j.Name, Namespace: k.project, UID: j.UID, Generation: j.Generation,
			SelfLink:        runPrefix + k.project + "/jobs/" + j.Name,
			ResourceVersion: resourceVersion(j.Etag), CreationTimestamp: formatTime(j.CreateTime),
			Labels: withLabels(j.Labels, labelLocation, j.Location), Annotations: ann,
		},
		Spec: knJobSpec{Template: knExecutionTemplate{
			Metadata: knMeta{
				Labels:      j.ExecutionTemplate.Labels,
				Annotations: taskAnnotationsToV1(j.ExecutionTemplate.Annotations, j.ExecutionEnvironment, j.VPCAccess, &j.Task, j.Containers),
			},
			Spec: knExecutionSpec{
				Parallelism: j.Parallelism, TaskCount: j.TaskCount,
				Template: knTaskTemplate{Spec: knTaskSpec{
					MaxRetries: &j.MaxRetries, TimeoutSeconds: quotedInt(timeoutSeconds(j.Timeout)),
					ServiceAccountName: j.ServiceAccount, Containers: containersToV1(j.Containers, j.Task.Volumes, aliases),
					Volumes: volumesToV1(j.Task.Volumes, aliases), NodeSelector: nodeSelectorToV1(j.Task.NodeSelector),
				}},
			},
		}},
		Status: knJobStatus{
			ObservedGeneration: j.ObservedGeneration, ExecutionCount: j.ExecutionCount,
			Conditions: []knCondition{trueCondition(condReadyType, at)},
		},
	}

	if ref := j.LatestCreatedExecution; ref != nil {
		out.Status.LatestCreatedExecution = &knExecutionRef{
			Name: ref.Name, CreationTimestamp: formatTime(ref.CreateTime), CompletionTimestamp: formatTime(ref.CompletionTime),
		}
	}

	return out
}

func executionToV1(k *knRequest, e *driver.Execution) knExecution {
	at := formatTime(e.CompletionTime)
	cond := driver.Condition{State: condPending}

	if len(e.Conditions) > 0 {
		cond = e.Conditions[0]
	}

	return knExecution{
		APIVersion: runVersion,
		Kind:       "Execution",
		Metadata: knMeta{
			Name: e.Name, Namespace: k.project, UID: e.UID, Generation: e.Generation,
			SelfLink:          runPrefix + k.project + "/executions/" + e.Name,
			CreationTimestamp: formatTime(e.CreateTime), ResourceVersion: e.UID,
			Labels:      withLabels(e.Settings.Labels, labelJob, e.JobName, labelLocation, e.Location),
			Annotations: executionAnnotationsToV1(e),
		},
		Spec: knExecutionSpec{
			Parallelism: e.Parallelism, TaskCount: e.TaskCount,
			Template: knTaskTemplate{Spec: executionTaskToV1(e)},
		},
		Status: knExecutionStatus{
			ObservedGeneration: e.Generation,
			StartTime:          formatTime(e.StartTime), CompletionTime: at,
			RunningCount: e.RunningCount, SucceededCount: e.SucceededCount,
			FailedCount: e.FailedCount, CancelledCount: e.CancelledCount, LogURI: e.LogURI,
			Conditions: []knCondition{
				{
					Type: condCompleted, Status: conditionStatus(cond.State),
					Reason: cond.Reason, Message: cond.Message, LastTransitionTime: at,
				},
				trueCondition("ResourcesAvailable", at),
				trueCondition("Started", at),
				trueCondition("ContainerReady", at),
			},
		},
	}
}

// executionTaskToV1 is the task spec of an execution, which its tasks share.
func executionTaskToV1(e *driver.Execution) knTaskSpec {
	aliases := secretAliases(e.Settings.Annotations[annSecrets], e.Task.Volumes, e.Containers)

	return knTaskSpec{
		MaxRetries: &e.MaxRetries, TimeoutSeconds: quotedInt(timeoutSeconds(e.Timeout)), ServiceAccountName: e.ServiceAccount,
		Containers: containersToV1(e.Containers, e.Task.Volumes, aliases),
		Volumes:    volumesToV1(e.Task.Volumes, aliases), NodeSelector: nodeSelectorToV1(e.Task.NodeSelector),
	}
}

func executionAnnotationsToV1(e *driver.Execution) map[string]string {
	return taskAnnotationsToV1(e.Settings.Annotations, e.ExecutionEnvironment, e.VPCAccess, &e.Task, e.Containers)
}

// taskAnnotationsToV1 rebuilds the v1 annotations of an execution template from
// the typed task fields.
func taskAnnotationsToV1(
	base map[string]string, execEnv string, vpc *driver.VpcAccess, task *driver.TaskSettings, cs []driver.Container,
) map[string]string {
	out := copyAnnotations(base)
	setAnnotation(out, annExecEnv, execEnvToV1(execEnv))
	vpcToV1(out, vpc)
	taskSettingsToV1(out, task, cs)

	return out
}

// knJob returns the named job when this regional endpoint serves it.
func (h *Handler) knJob(r *http.Request, k *knRequest) (*driver.Job, error) {
	return h.cr.GetJob(k.lookup(r, kindJobs, k.name))
}

func (h *Handler) knJobs(w http.ResponseWriter, r *http.Request, k *knRequest) {
	switch {
	case k.name == "":
		h.knJobCollection(w, r, k)
	case k.action == actionRun && r.Method == http.MethodPost:
		h.knRunJob(w, r, k)
	case k.action != "":
		knMethodNotAllowed(w)
	default:
		h.knJobItem(w, r, k)
	}
}

func (h *Handler) knJobCollection(w http.ResponseWriter, r *http.Request, k *knRequest) {
	switch r.Method {
	case http.MethodGet:
		h.knListJobs(w, r, k)
	case http.MethodPost:
		h.knWriteJob(w, r, k, false)
	default:
		knMethodNotAllowed(w)
	}
}

func (h *Handler) knJobItem(w http.ResponseWriter, r *http.Request, k *knRequest) {
	switch r.Method {
	case http.MethodGet:
		j, err := h.knJob(r, k)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, jobToV1(k, j))
	case http.MethodPut:
		h.knWriteJob(w, r, k, true)
	case http.MethodDelete:
		h.knDeleteJob(w, r, k)
	default:
		knMethodNotAllowed(w)
	}
}

func (h *Handler) knListJobs(w http.ResponseWriter, r *http.Request, k *knRequest) {
	list := func() ([]driver.Job, error) { return h.cr.ListJobs(r.Context()) }
	conv := func(j *driver.Job) knJob { return jobToV1(k, j) }

	knListVisible(w, r, k, runVersion, "Job", list, jobScope, conv, func(v *knJob) *knMeta { return &v.Metadata })
}

func (h *Handler) knWriteJob(w http.ResponseWriter, r *http.Request, k *knRequest, replace bool) {
	var body knJob
	if !decodeKnative(w, r, &body) {
		return
	}

	write := h.cr.CreateJob

	if replace {
		k = k.labeled(body.Metadata.Labels)

		existing, err := h.knJob(r, k)
		if err != nil {
			writeErr(w, err)
			return
		}

		body.Metadata.Name = k.name
		body.Metadata.Labels = withLabels(body.Metadata.Labels, labelLocation, existing.Location)
		write = h.cr.UpdateJob
	}

	cfg := jobConfigFromV1(k, &body)
	cfg.ValidateOnly = knDryRun(r)

	if replace {
		cfg.Etag = body.Metadata.ResourceVersion
	}

	job, err := write(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, jobToV1(k, job))
}

func (h *Handler) knDeleteJob(w http.ResponseWriter, r *http.Request, k *knRequest) {
	opts := driver.DeleteOptions{ValidateOnly: knDryRun(r)}
	ctx, name := k.lookup(r, kindJobs, k.name)

	job, err := h.cr.DeleteJobWithOptions(ctx, name, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.forgetJob(r.Context(), job, opts.ValidateOnly)

	writeJSON(w, http.StatusOK, knStatus())
}

func (h *Handler) knRunJob(w http.ResponseWriter, r *http.Request, k *knRequest) {
	var body knRunRequest
	if r.ContentLength != 0 && !decodeKnative(w, r, &body) {
		return
	}

	opts := driver.RunOptions{ValidateOnly: knDryRun(r)}

	if o := body.Overrides; o != nil {
		req := &runRequest{Overrides: &runOverrides{ContainerOverrides: o.ContainerOverrides, TaskCount: o.TaskCount}}
		opts = runOptionsFromWire(req, knDryRun(r))

		if o.TimeoutSeconds != 0 {
			opts.Timeout = strconv.FormatInt(int64(o.TimeoutSeconds), 10) + "s"
		}
	}

	ctx, name := k.lookup(r, kindJobs, k.name)

	exec, err := h.cr.RunJobWithOptions(ctx, name, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, executionToV1(k, exec))
}

// knExecution returns the named execution when this regional endpoint serves it.
func (h *Handler) knExecution(r *http.Request, k *knRequest, name string) (*driver.Execution, error) {
	return h.cr.GetExecution(k.lookup(r, kindExecutions, name))
}

// executionsOf collects the executions this endpoint serves.
func (h *Handler) executionsOf(r *http.Request, k *knRequest) ([]driver.Execution, error) {
	jobs, err := h.cr.ListJobs(r.Context())
	if err != nil {
		return nil, err
	}

	var out []driver.Execution

	for i := range jobs {
		if !k.visible(jobScope(&jobs[i])) {
			continue
		}

		execs, err := h.cr.ListExecutions(r.Context(), k.path(jobs[i].Location).jobName(jobs[i].Name))
		if err != nil {
			return nil, err
		}

		out = append(out, execs...)
	}

	return out, nil
}

func (h *Handler) knExecutions(w http.ResponseWriter, r *http.Request, k *knRequest) {
	switch {
	case k.name == "" && r.Method == http.MethodGet:
		h.knListExecutions(w, r, k)
	case k.name == "":
		knMethodNotAllowed(w)
	case k.action == actionCancel && r.Method == http.MethodPost:
		h.knExecutionWrite(w, r, k, false)
	case k.action == "" && r.Method == http.MethodDelete:
		h.knExecutionWrite(w, r, k, true)
	case k.action == "" && r.Method == http.MethodGet:
		h.knGetExecution(w, r, k)
	default:
		knMethodNotAllowed(w)
	}
}

func (h *Handler) knGetExecution(w http.ResponseWriter, r *http.Request, k *knRequest) {
	e, err := h.knExecution(r, k, k.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, executionToV1(k, e))
}

func (h *Handler) knListExecutions(w http.ResponseWriter, r *http.Request, k *knRequest) {
	execs, err := h.executionsOf(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]knExecution, 0, len(execs))
	for i := range execs {
		out = append(out, executionToV1(k, &execs[i]))
	}

	knList(w, r, runVersion, "Execution", out, func(v *knExecution) *knMeta { return &v.Metadata })
}

// knExecutionWrite cancels or deletes an execution.
func (h *Handler) knExecutionWrite(w http.ResponseWriter, r *http.Request, k *knRequest, remove bool) {
	e, err := h.knExecution(r, k, k.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	if !knDryRun(r) {
		op := h.cr.CancelExecution
		if remove {
			op = h.cr.DeleteExecution
		}

		if e, err = op(k.lookup(r, kindExecutions, k.name)); err != nil {
			writeErr(w, err)
			return
		}
	}

	if remove {
		writeJSON(w, http.StatusOK, knStatus())
		return
	}

	writeJSON(w, http.StatusOK, executionToV1(k, e))
}

// runningState is the v1 name of a task's state. It differs from the stored one
// only in the spelling of the canceled state.
func runningState(t *driver.Task) string {
	if t.State == taskStateCanceled {
		return "Cancelled" //nolint:misspell // the v1 API spells the state this way.
	}

	return t.State
}

func taskToV1(k *knRequest, t *driver.Task, e *driver.Execution) knTask {
	at := formatTime(e.CompletionTime)
	v2 := toTaskResource(t, e, k.path(e.Location))
	cond := taskCondition(t)

	return knTask{
		APIVersion: runVersion,
		Kind:       "Task",
		Metadata: knMeta{
			Name: t.Name, Namespace: k.project, UID: v2.UID, Generation: 1,
			SelfLink:          runPrefix + k.project + "/tasks/" + t.Name,
			CreationTimestamp: formatTime(e.CreateTime),
			Annotations:       executionAnnotationsToV1(e),
			Labels: withLabels(e.Settings.Labels, labelExecution, e.Name, labelJob, e.JobName, labelLocation, e.Location,
				labelRunningState, runningState(t)),
		},
		Spec: executionTaskToV1(e),
		Status: knTaskStatus{
			Index: t.Index, Retried: t.Retried, StartTime: formatTime(e.StartTime), CompletionTime: v2.CompletionTime,
			LastAttemptResult: v2.LastAttemptResult,
			Conditions: []knCondition{{
				Type: condCompleted, Status: conditionStatus(cond.State),
				Reason: cond.Reason, Message: cond.Message, LastTransitionTime: at,
			}},
		},
	}
}

func (h *Handler) knTasks(w http.ResponseWriter, r *http.Request, k *knRequest) {
	if r.Method != http.MethodGet {
		knMethodNotAllowed(w)
		return
	}

	if k.name != "" {
		h.knGetTask(w, r, k)
		return
	}

	execs, err := h.executionsOf(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	var out []knTask

	for i := range execs {
		// Two regions can hold executions of one name, so each is named in full.
		name := k.path(execs[i].Location).jobName(execs[i].JobName) + "/executions/" + execs[i].Name

		tasks, err := h.cr.ListTasks(r.Context(), name)
		if err != nil {
			writeErr(w, err)
			return
		}

		for j := range tasks {
			out = append(out, taskToV1(k, &tasks[j], &execs[i]))
		}
	}

	knList(w, r, runVersion, "Task", out, func(v *knTask) *knMeta { return &v.Metadata })
}

func (h *Handler) knGetTask(w http.ResponseWriter, r *http.Request, k *knRequest) {
	t, err := h.cr.GetTask(k.lookup(r, kindTasks, k.name))
	if err != nil {
		writeErr(w, err)
		return
	}

	e, err := h.knExecution(r, k, t.Execution)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, taskToV1(k, t, e))
}
