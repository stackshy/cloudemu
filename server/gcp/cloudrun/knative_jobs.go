package cloudrun

import (
	"maps"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func notFoundInRegion(kind string, k *knRequest) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, k.name)
}

func jobConfigFromV1(k *knRequest, body *knJob) driver.JobConfig {
	labels := maps.Clone(body.Metadata.Labels)
	location := labels[labelLocation]
	delete(labels, labelLocation)

	if k.region != "" {
		location = k.region
	}

	ann := maps.Clone(body.Metadata.Annotations)
	delete(ann, annCreator)

	spec := &body.Spec.Template.Spec
	task := &spec.Template.Spec
	cfg := driver.JobConfig{
		Name: body.Metadata.Name, Location: location, Project: k.project, Labels: labels, Annotations: ann,
		TaskCount: spec.TaskCount, Parallelism: spec.Parallelism,
		ServiceAccount: task.ServiceAccountName, Containers: containersFromV1(task.Containers),
	}

	execAnn := maps.Clone(body.Spec.Template.Metadata.Annotations)
	if execAnn == nil {
		execAnn = map[string]string{}
	}

	cfg.ExecutionEnvironment = execEnvFromV1(takeAnnotation(execAnn, annExecEnv))
	cfg.VPCAccess = vpcFromV1(execAnn)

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
	execAnn := map[string]string{}
	setAnnotation(execAnn, annExecEnv, v1ExecEnv(j.ExecutionEnvironment))
	vpcToV1(execAnn, j.VPCAccess)

	out := knJob{
		APIVersion: runVersion,
		Kind:       "Job",
		Metadata: knMeta{
			Name: j.Name, Namespace: k.project, UID: j.UID, Generation: j.Generation,
			SelfLink:        runPrefix + k.project + "/jobs/" + j.Name,
			ResourceVersion: resourceVersion(j.Etag), CreationTimestamp: formatTime(j.CreateTime),
			Labels: withLabels(j.Labels, labelLocation, j.Location), Annotations: j.Annotations,
		},
		Spec: knJobSpec{Template: knExecutionTemplate{
			Metadata: knMeta{Annotations: execAnn},
			Spec: knExecutionSpec{
				Parallelism: j.Parallelism, TaskCount: j.TaskCount,
				Template: knTaskTemplate{Spec: knTaskSpec{
					MaxRetries: &j.MaxRetries, TimeoutSeconds: quotedInt(timeoutSeconds(j.Timeout)),
					ServiceAccountName: j.ServiceAccount, Containers: containersToV1(j.Containers),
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

func executionToV1(k *knRequest, e *driver.Execution, location string) knExecution {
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
			Labels: withLabels(nil, labelJob, e.JobName, labelLocation, location),
		},
		Spec: knExecutionSpec{
			Parallelism: e.TaskCount, TaskCount: e.TaskCount,
			Template: knTaskTemplate{Spec: knTaskSpec{
				TimeoutSeconds: quotedInt(timeoutSeconds(e.Timeout)), Containers: containersToV1(e.Containers),
			}},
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

func v1ExecEnv(v string) string {
	ann := templateAnnotationsToV1(nil, nil, false, v, nil, nil)

	return ann[annExecEnv]
}

// knJob returns the named job when this regional endpoint serves it.
func (h *Handler) knJob(r *http.Request, k *knRequest, name string) (*driver.Job, error) {
	j, err := h.cr.GetJob(r.Context(), name)
	if err != nil {
		return nil, err
	}

	if !k.visible(j.Location) {
		return nil, cerrors.Newf(cerrors.NotFound, "job %q not found", name)
	}

	return j, nil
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
		j, err := h.knJob(r, k, k.name)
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
	location := func(j *driver.Job) string { return j.Location }
	conv := func(j *driver.Job) knJob { return jobToV1(k, j) }

	knListVisible(w, r, k, runVersion, "Job", list, location, conv, func(v *knJob) *knMeta { return &v.Metadata })
}

func (h *Handler) knWriteJob(w http.ResponseWriter, r *http.Request, k *knRequest, replace bool) {
	var body knJob
	if !decodeKnative(w, r, &body) {
		return
	}

	write := h.cr.CreateJob

	if replace {
		existing, err := h.knJob(r, k, k.name)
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
	if _, err := h.knJob(r, k, k.name); err != nil {
		writeErr(w, err)
		return
	}

	if _, err := h.cr.DeleteJobWithOptions(r.Context(), k.name, driver.DeleteOptions{ValidateOnly: knDryRun(r)}); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, knStatus())
}

func (h *Handler) knRunJob(w http.ResponseWriter, r *http.Request, k *knRequest) {
	var body knRunRequest
	if r.ContentLength != 0 && !decodeKnative(w, r, &body) {
		return
	}

	job, err := h.knJob(r, k, k.name)
	if err != nil {
		writeErr(w, err)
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

	exec, err := h.cr.RunJobWithOptions(r.Context(), k.name, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, executionToV1(k, exec, job.Location))
}

// knExecution resolves an execution and its job's location.
func (h *Handler) knExecution(r *http.Request, k *knRequest, name string) (*driver.Execution, string, error) {
	e, err := h.cr.GetExecution(r.Context(), name)
	if err != nil {
		return nil, "", err
	}

	j, err := h.knJob(r, k, e.JobName)
	if err != nil {
		return nil, "", cerrors.Newf(cerrors.NotFound, "execution %q not found", name)
	}

	return e, j.Location, nil
}

// executionsOf collects the executions this endpoint serves.
func (h *Handler) executionsOf(r *http.Request, k *knRequest) ([]driver.Execution, map[string]string, error) {
	jobs, err := h.cr.ListJobs(r.Context())
	if err != nil {
		return nil, nil, err
	}

	var out []driver.Execution

	locations := map[string]string{}

	for i := range jobs {
		if !k.visible(jobs[i].Location) {
			continue
		}

		execs, err := h.cr.ListExecutions(r.Context(), jobs[i].Name)
		if err != nil {
			return nil, nil, err
		}

		locations[jobs[i].Name] = jobs[i].Location

		out = append(out, execs...)
	}

	return out, locations, nil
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
	e, location, err := h.knExecution(r, k, k.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, executionToV1(k, e, location))
}

func (h *Handler) knListExecutions(w http.ResponseWriter, r *http.Request, k *knRequest) {
	execs, locations, err := h.executionsOf(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]knExecution, 0, len(execs))
	for i := range execs {
		out = append(out, executionToV1(k, &execs[i], locations[execs[i].JobName]))
	}

	knList(w, r, runVersion, "Execution", out, func(v *knExecution) *knMeta { return &v.Metadata })
}

// knExecutionWrite cancels or deletes an execution.
func (h *Handler) knExecutionWrite(w http.ResponseWriter, r *http.Request, k *knRequest, remove bool) {
	e, location, err := h.knExecution(r, k, k.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	if !knDryRun(r) {
		op := h.cr.CancelExecution
		if remove {
			op = h.cr.DeleteExecution
		}

		if e, err = op(r.Context(), k.name); err != nil {
			writeErr(w, err)
			return
		}
	}

	if remove {
		writeJSON(w, http.StatusOK, knStatus())
		return
	}

	writeJSON(w, http.StatusOK, executionToV1(k, e, location))
}

func taskToV1(k *knRequest, t *driver.Task, e *driver.Execution, location string) knTask {
	at := formatTime(e.CompletionTime)
	v2 := toTaskResource(t, e, k.path(location))
	cond := taskCondition(t)

	return knTask{
		APIVersion: runVersion,
		Kind:       "Task",
		Metadata: knMeta{
			Name: t.Name, Namespace: k.project, UID: v2.UID, Generation: 1,
			SelfLink:          runPrefix + k.project + "/tasks/" + t.Name,
			CreationTimestamp: formatTime(e.CreateTime),
			Labels:            withLabels(nil, labelExecution, e.Name, labelJob, e.JobName, labelLocation, location),
		},
		Spec: knTaskSpec{TimeoutSeconds: quotedInt(timeoutSeconds(e.Timeout)), Containers: containersToV1(e.Containers)},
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

	execs, locations, err := h.executionsOf(r, k)
	if err != nil {
		writeErr(w, err)
		return
	}

	var out []knTask

	for i := range execs {
		tasks, err := h.cr.ListTasks(r.Context(), execs[i].Name)
		if err != nil {
			writeErr(w, err)
			return
		}

		for j := range tasks {
			out = append(out, taskToV1(k, &tasks[j], &execs[i], locations[execs[i].JobName]))
		}
	}

	knList(w, r, runVersion, "Task", out, func(v *knTask) *knMeta { return &v.Metadata })
}

func (h *Handler) knGetTask(w http.ResponseWriter, r *http.Request, k *knRequest) {
	t, err := h.cr.GetTask(r.Context(), k.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	e, location, err := h.knExecution(r, k, t.Execution)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, taskToV1(k, t, e, location))
}
