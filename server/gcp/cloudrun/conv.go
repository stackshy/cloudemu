package cloudrun

import (
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// jobConfigFromWire maps a wire Job body onto a driver.JobConfig.
func jobConfigFromWire(name string, body *jobResource) driver.JobConfig {
	tt := body.Template.Template

	retries, retriesSet := 0, tt.MaxRetries != nil
	if retriesSet {
		retries = *tt.MaxRetries
	}

	return driver.JobConfig{
		Name:                 name,
		TaskCount:            body.Template.TaskCount,
		Parallelism:          body.Template.Parallelism,
		MaxRetries:           retries,
		MaxRetriesSet:        retriesSet,
		Etag:                 body.Etag,
		Timeout:              tt.Timeout,
		ServiceAccount:       tt.ServiceAccount,
		ExecutionEnvironment: tt.ExecutionEnvironment,
		LaunchStage:          body.LaunchStage,
		VPCAccess:            toDriverVPC(tt.VPCAccess),
		Containers:           toDriverContainers(tt.Containers),
		Labels:               body.Labels,
		Annotations:          body.Annotations,
		Settings:             body.JobSettings,
		ExecutionTemplate:    body.Template.ExecutionSettings,
		Task:                 tt.TaskSettings,
	}
}

func toDriverContainers(in []container) []driver.Container {
	out := make([]driver.Container, 0, len(in))
	for i := range in {
		out = append(out, driver.Container{
			Name:      in[i].Name,
			Image:     in[i].Image,
			Command:   in[i].Command,
			Args:      in[i].Args,
			Env:       toDriverEnv(in[i].Env),
			Ports:     toDriverPorts(in[i].Ports),
			Resources: toDriverResources(in[i].Resources),

			WorkingDir:      in[i].WorkingDir,
			VolumeMounts:    in[i].VolumeMounts,
			StartupProbe:    in[i].StartupProbe,
			LivenessProbe:   in[i].LivenessProbe,
			ReadinessProbe:  in[i].ReadinessProbe,
			DependsOn:       in[i].DependsOn,
			BaseImageURI:    in[i].BaseImageURI,
			SandboxLauncher: in[i].SandboxLauncher,
			SourceCode:      toDriverSource(in[i].SourceCode),
		})
	}

	return out
}

func toDriverPorts(in []containerPort) []driver.ContainerPort {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.ContainerPort, 0, len(in))

	for _, p := range in {
		port := driver.ContainerPort{Name: p.Name, Unset: p.ContainerPort == nil}
		if p.ContainerPort != nil {
			port.ContainerPort = *p.ContainerPort
		}

		out = append(out, port)
	}

	return out
}

func toWirePorts(in []driver.ContainerPort) []containerPort {
	if len(in) == 0 {
		return nil
	}

	out := make([]containerPort, 0, len(in))
	for _, p := range in {
		out = append(out, containerPort{Name: p.Name, ContainerPort: &p.ContainerPort})
	}

	return out
}

func toDriverEnv(in []envVar) []driver.EnvVar {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.EnvVar, 0, len(in))
	for _, e := range in {
		v := driver.EnvVar{Name: e.Name, Value: e.Value}
		if e.ValueSource != nil && e.ValueSource.SecretKeyRef != nil {
			v.Secret = e.ValueSource.SecretKeyRef.Secret
			v.SecretVersion = e.ValueSource.SecretKeyRef.Version
		}

		out = append(out, v)
	}

	return out
}

func toWireEnv(in []driver.EnvVar) []envVar {
	if len(in) == 0 {
		return nil
	}

	out := make([]envVar, 0, len(in))
	for _, e := range in {
		v := envVar{Name: e.Name, Value: e.Value}
		if e.Secret != "" {
			v.ValueSource = &envValueSource{SecretKeyRef: &secretKeySelector{Secret: e.Secret, Version: e.SecretVersion}}
		}

		out = append(out, v)
	}

	return out
}

func toContainers(in []driver.Container) []container {
	out := make([]container, 0, len(in))
	for i := range in {
		out = append(out, container{
			Name:      in[i].Name,
			Image:     in[i].Image,
			Command:   in[i].Command,
			Args:      in[i].Args,
			Env:       toWireEnv(in[i].Env),
			Ports:     toWirePorts(in[i].Ports),
			Resources: toWireResources(in[i].Resources),

			WorkingDir:      in[i].WorkingDir,
			VolumeMounts:    in[i].VolumeMounts,
			StartupProbe:    in[i].StartupProbe,
			LivenessProbe:   in[i].LivenessProbe,
			ReadinessProbe:  in[i].ReadinessProbe,
			DependsOn:       in[i].DependsOn,
			BaseImageURI:    in[i].BaseImageURI,
			SandboxLauncher: in[i].SandboxLauncher,
			SourceCode:      toWireSource(in[i].SourceCode),
		})
	}

	return out
}

func toDriverSource(in *sourceCode) *driver.SourceCode {
	if in == nil || in.CloudStorageSource == nil {
		return nil
	}

	src := in.CloudStorageSource

	return &driver.SourceCode{Bucket: src.Bucket, Object: src.Object, Generation: int64(src.Generation)}
}

func toWireSource(in *driver.SourceCode) *sourceCode {
	if in == nil {
		return nil
	}

	return &sourceCode{CloudStorageSource: &cloudStorageSource{
		Bucket: in.Bucket, Object: in.Object, Generation: quotedInt(in.Generation),
	}}
}

func toDriverResources(in *resourceRequirements) *driver.ResourceRequirements {
	if in == nil {
		return nil
	}

	return &driver.ResourceRequirements{Limits: in.Limits, CPUIdle: in.CPUIdle, StartupCPUBoost: in.StartupCPUBoost}
}

func toWireResources(in *driver.ResourceRequirements) *resourceRequirements {
	if in == nil {
		return nil
	}

	return &resourceRequirements{Limits: in.Limits, CPUIdle: in.CPUIdle, StartupCPUBoost: in.StartupCPUBoost}
}

func toDriverVPC(in *vpcAccess) *driver.VpcAccess {
	if in == nil {
		return nil
	}

	out := &driver.VpcAccess{Connector: in.Connector, Egress: in.Egress}
	for _, ni := range in.NetworkInterfaces {
		out.NetworkInterfaces = append(out.NetworkInterfaces, driver.VpcNetworkInterface{
			Network:    ni.Network,
			Subnetwork: ni.Subnetwork,
			Tags:       ni.Tags,
		})
	}

	return out
}

func toWireVPC(in *driver.VpcAccess) *vpcAccess {
	if in == nil {
		return nil
	}

	out := &vpcAccess{Connector: in.Connector, Egress: in.Egress}
	for _, ni := range in.NetworkInterfaces {
		out.NetworkInterfaces = append(out.NetworkInterfaces, networkInterface{
			Network:    ni.Network,
			Subnetwork: ni.Subnetwork,
			Tags:       ni.Tags,
		})
	}

	return out
}

func toConditions(in []driver.Condition) []condition {
	if len(in) == 0 {
		return nil
	}

	out := make([]condition, 0, len(in))
	for _, c := range in {
		out = append(out, condition{Type: c.Type, State: c.State, Message: c.Message, Reason: c.Reason})
	}

	return out
}

func toWireCondition(in *driver.Condition) *condition {
	if in == nil {
		return nil
	}

	return &condition{Type: in.Type, State: in.State, Message: in.Message, Reason: in.Reason}
}

func toJobResource(j *driver.Job, p *crPath) jobResource {
	return jobResource{
		Name:               p.jobName(j.Name),
		UID:                j.UID,
		Generation:         strconv.FormatInt(j.Generation, 10),
		CreateTime:         formatTime(j.CreateTime),
		UpdateTime:         formatTime(j.UpdateTime),
		DeleteTime:         formatTime(j.DeleteTime),
		ExpireTime:         formatTime(j.ExpireTime),
		LaunchStage:        j.LaunchStage,
		ExecutionCount:     j.ExecutionCount,
		Labels:             j.Labels,
		Annotations:        j.Annotations,
		ObservedGeneration: strconv.FormatInt(j.ObservedGeneration, 10),
		TerminalCondition:  toWireCondition(j.TerminalCondition),
		Conditions:         toConditions(j.Conditions),
		Reconciling:        j.Reconciling,
		Etag:               j.Etag,
		JobSettings:        j.Settings,
		Template: execTemplate{
			ExecutionSettings: j.ExecutionTemplate,
			Parallelism:       j.Parallelism,
			TaskCount:         j.TaskCount,
			Template: taskTemplate{
				Containers:           toContainers(j.Containers),
				MaxRetries:           &j.MaxRetries,
				Timeout:              j.Timeout,
				ServiceAccount:       j.ServiceAccount,
				ExecutionEnvironment: j.ExecutionEnvironment,
				VPCAccess:            toWireVPC(j.VPCAccess),
				TaskSettings:         j.Task,
			},
		},
		LatestCreatedExecution: toWireExecRef(j.LatestCreatedExecution, p),
	}
}

func toWireExecRef(ref *driver.ExecutionReference, p *crPath) *executionReference {
	if ref == nil {
		return nil
	}

	return &executionReference{
		Name:           p.jobName(execJobID(ref.Name)) + "/executions/" + ref.Name,
		CreateTime:     formatTime(ref.CreateTime),
		CompletionTime: formatTime(ref.CompletionTime),
	}
}

// execJobID recovers the job id from an execution id of the form {job}-{suffix}.
func execJobID(execName string) string {
	if i := lastDash(execName); i >= 0 {
		return execName[:i]
	}

	return execName
}

func lastDash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '-' {
			return i
		}
	}

	return -1
}

func toExecutionResource(e *driver.Execution, p *crPath) executionResource {
	return executionResource{
		Name:               p.jobName(e.JobName) + "/executions/" + e.Name,
		UID:                e.UID,
		Generation:         strconv.FormatInt(e.Generation, 10),
		ObservedGeneration: strconv.FormatInt(e.ObservedGeneration, 10),
		Job:                p.jobName(e.JobName),
		CreateTime:         formatTime(e.CreateTime),
		StartTime:          formatTime(e.StartTime),
		CompletionTime:     formatTime(e.CompletionTime),
		UpdateTime:         formatTime(e.UpdateTime),
		DeleteTime:         formatTime(e.DeleteTime),
		ExpireTime:         formatTime(e.ExpireTime),
		LaunchStage:        e.LaunchStage,
		Parallelism:        e.Parallelism,
		TaskCount:          e.TaskCount,
		SucceededCount:     e.SucceededCount,
		FailedCount:        e.FailedCount,
		RunningCount:       e.RunningCount,
		CancelledCount:     e.CancelledCount,
		LogURI:             e.LogURI,
		Conditions:         toConditions(e.Conditions),
		Etag:               e.Etag,
		ExecutionSettings:  e.Settings,
		Template: taskTemplate{
			Containers:           toContainers(e.Containers),
			MaxRetries:           &e.MaxRetries,
			Timeout:              e.Timeout,
			ServiceAccount:       e.ServiceAccount,
			ExecutionEnvironment: e.ExecutionEnvironment,
			VPCAccess:            toWireVPC(e.VPCAccess),
			TaskSettings:         e.Task,
		},
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}

func runOptionsFromWire(body *runRequest, queryValidateOnly bool) driver.RunOptions {
	opts := driver.RunOptions{ValidateOnly: body.ValidateOnly || queryValidateOnly, Etag: body.Etag}

	if body.Overrides == nil {
		return opts
	}

	opts.TaskCount = body.Overrides.TaskCount
	opts.Timeout = body.Overrides.Timeout

	for _, co := range body.Overrides.ContainerOverrides {
		opts.ContainerOverrides = append(opts.ContainerOverrides, driver.ContainerOverride{
			Name: co.Name, Args: co.Args, ClearArgs: co.ClearArgs, Env: toDriverEnv(co.Env),
		})
	}

	return opts
}

func toTaskResource(t *driver.Task, e *driver.Execution, p *crPath) taskResource {
	execName := p.jobName(e.JobName) + "/executions/" + e.Name

	res := taskResource{
		Name:               execName + "/tasks/" + t.Name,
		UID:                t.UID,
		Generation:         "1",
		ObservedGeneration: "1",
		CreateTime:         formatTime(e.CreateTime),
		ScheduledTime:      formatTime(e.CreateTime),
		StartTime:          formatTime(e.StartTime),
		UpdateTime:         formatTime(e.UpdateTime),
		Job:                p.jobName(e.JobName),
		Execution:          execName,
		Containers:         toContainers(e.Containers),
		Timeout:            e.Timeout,
		MaxRetries:         e.MaxRetries,
		ServiceAccount:     e.ServiceAccount,
		ExecutionEnv:       e.ExecutionEnvironment,
		VPCAccess:          toWireVPC(e.VPCAccess),
		Labels:             e.Settings.Labels,
		Annotations:        e.Settings.Annotations,
		Etag:               e.Etag,
		TaskSettings:       e.Task,
		Index:              t.Index,
		Retried:            t.Retried,
		LogURI:             e.LogURI,
		Conditions:         []condition{taskCondition(t)},
	}

	if t.State == taskStateSucceeded || t.State == taskStateFailed || t.State == taskStateCanceled {
		res.CompletionTime = formatTime(e.CompletionTime)
	}

	if t.State != taskStateCanceled {
		res.LastAttemptResult = &taskAttemptResult{ExitCode: t.ExitCode}
	}

	return res
}

func taskCondition(t *driver.Task) condition {
	switch t.State {
	case taskStateSucceeded:
		return condition{Type: condCompleted, State: condSucceeded}
	case taskStateCanceled:
		return condition{Type: condCompleted, State: condFailed, Reason: "Canceled", Message: "Task was canceled."}
	case taskStateFailed:
		return condition{Type: condCompleted, State: condFailed, Reason: "ContainerFailed",
			Message: "Task failed with exit code " + strconv.Itoa(t.ExitCode)}
	default:
		return condition{Type: condCompleted, State: condPending}
	}
}

const (
	condCompleted = "Completed"
	condSucceeded = "CONDITION_SUCCEEDED"
	condFailed    = "CONDITION_FAILED"
	condPending   = "CONDITION_PENDING"

	taskStateSucceeded = "Succeeded"
	taskStateFailed    = "Failed"
	taskStateCanceled  = "Canceled"
)
