package containerapps_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appcontainers/armappcontainers/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	jobName   = "nightly"
	jobsPath  = "/subscriptions/" + subID + "/resourceGroups/" + rgName + "/providers/Microsoft.App/jobs"
	envIDPath = "/subscriptions/" + subID + "/resourceGroups/" + rgName +
		"/providers/Microsoft.App/managedEnvironments/" + envName
)

func jobsClient(t *testing.T, ts *httptest.Server) *armappcontainers.JobsClient {
	t.Helper()

	c, err := armappcontainers.NewJobsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// done waits for a Begin call to finish.
func done[T any](t *testing.T, poller *runtime.Poller[T], err error) T {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}

	res, err := poller.PollUntilDone(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

func wantCode(t *testing.T, what string, err error, status int, code string) *azcore.ResponseError {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != status || re.ErrorCode != code {
		t.Fatalf("%s: err = %v, want %d %s", what, err, status, code)
	}

	return re
}

func scheduledJob() armappcontainers.Job {
	return armappcontainers.Job{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"team": to.Ptr("core")},
		Identity: &armappcontainers.ManagedServiceIdentity{
			Type: to.Ptr(armappcontainers.ManagedServiceIdentityTypeSystemAssigned),
		},
		Properties: &armappcontainers.JobProperties{
			EnvironmentID: to.Ptr(envIDPath),
			Configuration: &armappcontainers.JobConfiguration{
				TriggerType:           to.Ptr(armappcontainers.TriggerTypeSchedule),
				ReplicaTimeout:        to.Ptr[int32](600),
				ReplicaRetryLimit:     to.Ptr[int32](0),
				ScheduleTriggerConfig: &armappcontainers.JobConfigurationScheduleTriggerConfig{CronExpression: to.Ptr("0 * * * *")},
				Secrets:               []*armappcontainers.Secret{{Name: to.Ptr("token"), Value: to.Ptr("job-secret-canary")}},
				Registries: []*armappcontainers.RegistryCredentials{{
					Server: to.Ptr("reg.example.com"), Username: to.Ptr("u"), PasswordSecretRef: to.Ptr("token"),
				}},
			},
			Template: &armappcontainers.JobTemplate{
				Containers: []*armappcontainers.Container{{
					Name: to.Ptr("main"), Image: to.Ptr("busybox"), Command: []*string{to.Ptr("sh")}, Args: []*string{to.Ptr("-c")},
					Env:       []*armappcontainers.EnvironmentVar{{Name: to.Ptr("T"), SecretRef: to.Ptr("token")}},
					Resources: &armappcontainers.ContainerResources{CPU: to.Ptr(0.5), Memory: to.Ptr("1Gi")},
				}},
				InitContainers: []*armappcontainers.InitContainer{{Name: to.Ptr("init"), Image: to.Ptr("busybox")}},
				Volumes: []*armappcontainers.Volume{{
					Name: to.Ptr("scratch"), StorageType: to.Ptr(armappcontainers.StorageTypeEmptyDir),
				}},
			},
		},
	}
}

func putJob(t *testing.T, c *armappcontainers.JobsClient, job armappcontainers.Job) armappcontainers.Job {
	t.Helper()

	poller, err := c.BeginCreateOrUpdate(context.Background(), rgName, jobName, job, nil)

	return done(t, poller, err).Job
}

type execution struct {
	ID, Name, Type string
	Properties     struct {
		Status             string
		StartTime, EndTime time.Time
		Template           struct{ Containers []struct{ Image string } }
	}
}

// getExecutions reads executions from the raw body: the Go SDK looks for the
// status and times beside the name, while the API returns them in properties.
func getExecutions(t *testing.T, ts *httptest.Server, method, path string) []execution {
	t.Helper()

	status, body := rawDo(t, ts, method, path)
	if status != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, status, body)
	}

	var list struct{ Value []execution }
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}

	if list.Value != nil {
		return list.Value
	}

	var one execution
	if err := json.Unmarshal(body, &one); err != nil {
		t.Fatal(err)
	}

	return []execution{one}
}

func TestSDKJobLifecycle(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	envs := createEnv(t, ts)
	jobs := jobsClient(t, ts)

	created := putJob(t, jobs, scheduledJob())
	if *created.Type != "Microsoft.App/jobs" || *created.Properties.ProvisioningState != "Succeeded" ||
		created.Identity.PrincipalID == nil {
		t.Fatalf("created = %+v", created)
	}

	got, err := jobs.Get(ctx, rgName, jobName, nil)
	if err != nil {
		t.Fatal(err)
	}

	cfg, tmpl := got.Properties.Configuration, got.Properties.Template
	if *cfg.ScheduleTriggerConfig.CronExpression != "0 * * * *" || *cfg.ScheduleTriggerConfig.Parallelism != 1 ||
		*cfg.ReplicaRetryLimit != 0 || *cfg.Registries[0].PasswordSecretRef != "token" || cfg.Secrets[0].Value != nil {
		t.Errorf("configuration = %+v", cfg)
	}

	if *tmpl.Containers[0].Command[0] != "sh" || *tmpl.Containers[0].Resources.CPU != 0.5 ||
		*tmpl.InitContainers[0].Name != "init" || *tmpl.Volumes[0].Name != "scratch" {
		t.Errorf("template = %+v", tmpl)
	}

	if _, body := rawDo(t, ts, http.MethodGet, jobsPath+"/"+jobName); strings.Contains(string(body), "job-secret-canary") {
		t.Errorf("GET returned a secret value: %s", body)
	}

	secrets, err := jobs.ListSecrets(ctx, rgName, jobName, nil)
	if err != nil || *secrets.Value[0].Value != "job-secret-canary" {
		t.Errorf("ListSecrets = %+v, %v", secrets, err)
	}

	byGroup, err := jobs.NewListByResourceGroupPager(rgName, nil).NextPage(ctx)
	if err != nil || len(byGroup.Value) != 1 {
		t.Errorf("list by group = %v, %v", byGroup.Value, err)
	}

	bySub, err := jobs.NewListBySubscriptionPager(nil).NextPage(ctx)
	if err != nil || len(bySub.Value) != 1 || bySub.Value[0].Properties.Configuration.Secrets[0].Value != nil {
		t.Errorf("list by subscription = %v, %v", bySub.Value, err)
	}

	graph, err := armresourcegraph.NewClientFactory(sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	rows, err := graph.NewClient().Resources(ctx, armresourcegraph.QueryRequest{
		Query:         to.Ptr("Resources | where type =~ 'microsoft.app/jobs'"),
		Subscriptions: []*string{to.Ptr(subID)},
	}, nil)
	if data, _ := rows.Data.([]any); err != nil || len(data) != 1 {
		t.Errorf("Resource Graph rows = %v, %v", rows.Data, err)
	}

	_, err = envs.BeginDelete(ctx, rgName, envName, nil)
	wantCode(t, "delete the job's environment", err, http.StatusConflict, "ManagedEnvironmentHasContainerApps")

	del, err := jobs.BeginDelete(ctx, rgName, jobName, nil)
	done(t, del, err)

	_, err = jobs.Get(ctx, rgName, jobName, nil)
	wantCode(t, "get after delete", err, http.StatusNotFound, "ResourceNotFound")

	if status, _ := rawDo(t, ts, http.MethodDelete, jobsPath+"/"+jobName); status != http.StatusNoContent {
		t.Errorf("second delete = %d, want 204", status)
	}

	delEnv, err := envs.BeginDelete(ctx, rgName, envName, nil)
	done(t, delEnv, err)
}

func TestSDKJobPatch(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	createEnv(t, ts)
	jobs := jobsClient(t, ts)
	putJob(t, jobs, scheduledJob())

	poller, err := jobs.BeginUpdate(ctx, rgName, jobName, armappcontainers.JobPatchProperties{
		Tags: map[string]*string{"stage": to.Ptr("prod")},
	}, nil)
	patched := done(t, poller, err).Job

	if patched.Tags["team"] == nil || patched.Tags["stage"] == nil || patched.Identity == nil ||
		*patched.Properties.Template.Containers[0].Image != "busybox" {
		t.Fatalf("a tags patch changed more than the tags: %+v", patched)
	}

	secrets, err := jobs.ListSecrets(ctx, rgName, jobName, nil)
	if err != nil || secrets.Value[0].Value == nil || *secrets.Value[0].Value != "job-secret-canary" {
		t.Errorf("secrets after a patch = %+v, %v", secrets.Value, err)
	}

	_, err = jobs.BeginUpdate(ctx, rgName, "ghost", armappcontainers.JobPatchProperties{}, nil)
	wantCode(t, "patch a missing job", err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKJobExecutions(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 10, 30, 0, 0, time.UTC))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(subID), config.WithClock(clock))))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, rgName)

	ctx := context.Background()
	createEnv(t, ts)
	jobs := jobsClient(t, ts)
	putJob(t, jobs, scheduledJob())

	start, err := jobs.BeginStart(ctx, rgName, jobName, nil)
	first := done(t, start, err)

	if !strings.HasPrefix(*first.Name, jobName+"-") || !strings.HasSuffix(*first.ID, "/jobs/"+jobName+"/executions/"+*first.Name) {
		t.Fatalf("start = %+v", first.JobExecutionBase)
	}

	stop, err := jobs.BeginStopExecution(ctx, rgName, jobName, *first.Name, nil)
	done(t, stop, err)

	api, err := armappcontainers.NewContainerAppsAPIClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	if got, err := api.JobExecution(ctx, rgName, jobName, *first.Name, nil); err != nil || *got.ID != *first.ID {
		t.Fatalf("get execution = %+v, %v", got.JobExecution, err)
	}

	executions := jobsPath + "/" + jobName + "/executions"
	if e := getExecutions(t, ts, http.MethodGet, executions+"/"+*first.Name)[0]; e.Properties.Status != "Stopped" ||
		!e.Properties.EndTime.Equal(clock.Now()) || e.Type != "Microsoft.App/jobs/executions" {
		t.Fatalf("stopped execution = %+v", e)
	}

	start, err = jobs.BeginStart(ctx, rgName, jobName, &armappcontainers.JobsClientBeginStartOptions{
		Template: &armappcontainers.JobExecutionTemplate{Containers: []*armappcontainers.JobExecutionContainer{{
			Name: to.Ptr("main"), Image: to.Ptr("alpine"),
		}}},
	})
	second := done(t, start, err)

	stopAll, err := jobs.BeginStopMultipleExecutions(ctx, rgName, jobName, nil)
	if res := done(t, stopAll, err); len(res.Value) != 1 || *res.Value[0].Name != *second.Name {
		t.Fatalf("stop all = %+v", res.Value)
	}

	if e := getExecutions(t, ts, http.MethodGet, executions+"/"+*second.Name)[0]; e.Properties.Template.Containers[0].Image != "alpine" {
		t.Fatalf("overridden execution = %+v", e)
	}

	// The Azure CLI stops one execution on this path.
	start, err = jobs.BeginStart(ctx, rgName, jobName, nil)
	third := done(t, start, err)

	if status, body := rawDo(t, ts, http.MethodPost, jobsPath+"/"+jobName+"/stop/"+*third.Name); status != http.StatusOK {
		t.Fatalf("CLI stop = %d %s", status, body)
	}

	clock.Advance(31 * time.Minute)

	execs := getExecutions(t, ts, http.MethodGet, executions)
	if len(execs) != 4 || execs[0].Properties.Status != "Succeeded" || execs[0].Properties.StartTime.Hour() != 11 {
		t.Fatalf("executions after the schedule fired = %+v", execs)
	}

	listClient, err := armappcontainers.NewJobsExecutionsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	if page, err := listClient.NewListPager(rgName, jobName, nil).NextPage(ctx); err != nil || len(page.Value) != 4 {
		t.Fatalf("SDK execution list = %v, %v", page.Value, err)
	}

	_, err = api.JobExecution(ctx, rgName, jobName, "ghost", nil)
	wantCode(t, "missing execution", err, http.StatusNotFound, "JobExecutionNotFound")

	_, err = jobs.BeginStart(ctx, rgName, "ghost", nil)
	wantCode(t, "start a missing job", err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKEnvironmentReference(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	envs := createEnv(t, ts)

	apps, err := armappcontainers.NewContainerAppsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	ghost := strings.Replace(envIDPath, envName, "ghost", 1)
	app := armappcontainers.ContainerApp{
		Location:   to.Ptr("eastus"),
		Properties: &armappcontainers.ContainerAppProperties{EnvironmentID: to.Ptr(ghost)},
	}

	_, err = apps.BeginCreateOrUpdate(ctx, rgName, appName, app, nil)
	re := wantCode(t, "app in a missing environment", err, http.StatusNotFound, "ManagedEnvironmentNotFound")

	if !strings.Contains(re.Error(), "Environment "+ghost+" was not found.") {
		t.Errorf("message = %v", re)
	}

	if status, _ := rawDo(t, ts, http.MethodGet, strings.Replace(jobsPath, "jobs", "containerApps", 1)+"/"+appName); status != 404 {
		t.Errorf("the rejected app exists: %d", status)
	}

	job := scheduledJob()
	job.Properties.EnvironmentID = to.Ptr(ghost)
	_, err = jobsClient(t, ts).BeginCreateOrUpdate(ctx, rgName, jobName, job, nil)
	wantCode(t, "job in a missing environment", err, http.StatusNotFound, "ManagedEnvironmentNotFound")

	app.Properties.EnvironmentID = to.Ptr(envIDPath)
	poller, err := apps.BeginCreateOrUpdate(ctx, rgName, appName, app, nil)
	done(t, poller, err)

	_, err = envs.BeginDelete(ctx, rgName, envName, nil)
	re = wantCode(t, "delete an environment with an app", err, http.StatusConflict, "ManagedEnvironmentHasContainerApps")

	if !strings.Contains(re.Error(), "still contains 1 ContainerApps") {
		t.Errorf("message = %v", re)
	}
}

// PATCH is a JSON merge patch: what it does not name stays.
func TestSDKPatchKeepsTheRest(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	envs := createEnv(t, ts)

	apps, err := armappcontainers.NewContainerAppsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	putRevisionApp(t, ctx, apps, envIDPath, "v1", "nginx:1", nil)

	poller, err := apps.BeginUpdate(ctx, rgName, appName, armappcontainers.ContainerApp{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"a": to.Ptr("b")},
	}, nil)
	app := done(t, poller, err).ContainerApp

	if app.Tags["a"] == nil || app.Properties.Configuration.Ingress == nil ||
		*app.Properties.Template.Containers[0].Image != "nginx:1" || *app.Properties.LatestRevisionName != appName+"--v1" {
		t.Fatalf("patched app = %+v", app.Properties)
	}

	envPoller, err := envs.BeginUpdate(ctx, rgName, envName, armappcontainers.ManagedEnvironment{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"a": to.Ptr("b")},
	}, nil)
	if env := done(t, envPoller, err).ManagedEnvironment; env.Tags["a"] == nil || env.Tags["team"] == nil {
		t.Fatalf("patched environment tags = %v", env.Tags)
	}
}

// rawPatch sends a body the SDK cannot build, such as one with a null.
func rawPatch(t *testing.T, ts *httptest.Server, path, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch,
		ts.URL+path+"?api-version=2024-03-01", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(out)
}

// createAll puts the environment, app and job and returns their paths.
func createAll(t *testing.T, ts *httptest.Server) map[string]string {
	t.Helper()
	createEnv(t, ts)

	apps, err := armappcontainers.NewContainerAppsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	putRevisionApp(t, context.Background(), apps, envIDPath, "v1", "nginx:1", nil)
	putJob(t, jobsClient(t, ts), scheduledJob())

	return map[string]string{
		"environment": envIDPath,
		"app":         strings.Replace(jobsPath, "jobs", "containerApps", 1) + "/" + appName,
		"job":         jobsPath + "/" + jobName,
	}
}

func TestPatchTagsMerge(t *testing.T) {
	ts := newServer(t)

	for what, id := range createAll(t, ts) {
		for _, step := range []struct {
			body string
			want map[string]string
		}{
			{`{"tags":{"team":"core"}}`, map[string]string{"team": "core"}},
			{`{"tags":{"stage":"prod"}}`, map[string]string{"team": "core", "stage": "prod"}},
			{`{"tags":{"team":null}}`, map[string]string{"stage": "prod"}},
		} {
			status, body := rawPatch(t, ts, id, step.body)

			var got struct{ Tags map[string]string }
			if err := json.Unmarshal([]byte(body), &got); err != nil || status != http.StatusOK || !maps.Equal(got.Tags, step.want) {
				t.Errorf("%s: PATCH %s = %d, tags %v, want %v", what, step.body, status, got.Tags, step.want)
			}
		}
	}
}

func TestSDKLocationCannotChange(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	ids := createAll(t, ts)

	envs, err := armappcontainers.NewManagedEnvironmentsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	_, err = envs.BeginCreateOrUpdate(ctx, rgName, envName, armappcontainers.ManagedEnvironment{Location: to.Ptr("westus")}, nil)
	wantCode(t, "PUT environment", err, http.StatusConflict, "InvalidResourceLocation")

	job := scheduledJob()
	job.Location = to.Ptr("westus")
	_, err = jobsClient(t, ts).BeginCreateOrUpdate(ctx, rgName, jobName, job, nil)
	wantCode(t, "PUT job", err, http.StatusConflict, "InvalidResourceLocation")

	for _, what := range []string{"environment", "app"} {
		if status, body := rawPatch(t, ts, ids[what], `{"location":"West US"}`); status != http.StatusConflict ||
			!strings.Contains(body, "InvalidResourceLocation") {
			t.Errorf("PATCH %s to another location = %d %s", what, status, body)
		}

		if status, body := rawPatch(t, ts, ids[what], `{"location":"East US"}`); status != http.StatusOK {
			t.Errorf("PATCH %s to the same location = %d %s", what, status, body)
		}
	}

	// JobPatchProperties has no location, so one in the body has no effect.
	if status, body := rawPatch(t, ts, ids["job"], `{"location":"westus"}`); status != http.StatusOK ||
		!strings.Contains(body, `"location":"eastus"`) {
		t.Errorf("PATCH job with a location = %d %s", status, body)
	}
}

func TestSDKJobPatchChangesTrigger(t *testing.T) {
	ts := newServer(t)
	id := createAll(t, ts)["job"]
	event := `{"properties":{"configuration":{"triggerType":"Event","eventTriggerConfig":{"parallelism":2}}}}`

	if status, body := rawPatch(t, ts, id, event); status != http.StatusOK {
		t.Fatalf("PATCH to Event = %d %s", status, body)
	}

	got, err := jobsClient(t, ts).Get(context.Background(), rgName, jobName, nil)
	if err != nil {
		t.Fatal(err)
	}

	if c := got.Properties.Configuration; c.ScheduleTriggerConfig != nil || c.ManualTriggerConfig != nil ||
		*c.TriggerType != armappcontainers.TriggerTypeEvent || *c.EventTriggerConfig.Parallelism != 2 {
		t.Errorf("configuration after the change = %+v", c)
	}
}

// A merge patch keeps the revision suffix it does not name. The Azure CLI sends
// null to get a generated one.
func TestPatchImageKeepsRevisionSuffix(t *testing.T) {
	ts := newServer(t)
	id := createAll(t, ts)["app"]
	image := `"containers":[{"name":"main","image":"nginx:2"}]`

	if status, body := rawPatch(t, ts, id, `{"properties":{"template":{`+image+`}}}`); status != http.StatusBadRequest ||
		!strings.Contains(body, "already exists") {
		t.Errorf("new image under the old suffix = %d %s", status, body)
	}

	status, body := rawPatch(t, ts, id, `{"properties":{"template":{"revisionSuffix":null,`+image+`}}}`)
	if status != http.StatusOK || strings.Contains(body, `"latestRevisionName":"`+appName+`--v1"`) {
		t.Errorf("new image with a null suffix = %d %s", status, body)
	}
}

func TestJobPathsAreGuarded(t *testing.T) {
	ts := newServer(t)
	createEnv(t, ts)
	putJob(t, jobsClient(t, ts), scheduledJob())

	job := jobsPath + "/" + jobName
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, job + "/start", http.StatusMethodNotAllowed},
		{http.MethodGet, job + "/listSecrets", http.StatusMethodNotAllowed},
		{http.MethodDelete, job + "/executions", http.StatusMethodNotAllowed},
		{http.MethodGet, job + "/executions/e/stop", http.StatusMethodNotAllowed},
		{http.MethodPost, job, http.StatusMethodNotAllowed},
		{http.MethodPost, job + "/executions/ghost/stop", http.StatusNotFound},
	} {
		if status, body := rawDo(t, ts, tc.method, tc.path); status != tc.want {
			t.Errorf("%s %s = %d %s, want %d", tc.method, tc.path, status, body, tc.want)
		}
	}

	if _, body := rawDo(t, ts, http.MethodGet, job+"/executions"); !json.Valid(body) || !strings.Contains(string(body), `"value":[]`) {
		t.Errorf("empty execution list = %s", body)
	}
}

// The Azure CLI fails a create whose 201 has no Azure-AsyncOperation URL.
func TestSDKCreateReturnsOperationURL(t *testing.T) {
	ts := newServer(t)
	createEnv(t, ts)

	var created *http.Response

	ctx := policy.WithCaptureResponse(context.Background(), &created)
	if _, err := jobsClient(t, ts).BeginCreateOrUpdate(ctx, rgName, jobName, scheduledJob(), nil); err != nil {
		t.Fatal(err)
	}

	status, err := url.Parse(created.Header.Get("Azure-AsyncOperation"))
	if err != nil || created.StatusCode != http.StatusCreated ||
		!strings.Contains(status.Path, "/providers/Microsoft.App/locations/eastus/operationStatuses/") {
		t.Fatalf("create = %d, operation URL %v, %v", created.StatusCode, status, err)
	}

	if code, body := rawDo(t, ts, http.MethodGet, status.Path); code != http.StatusOK || !strings.Contains(string(body), "Succeeded") {
		t.Errorf("operation status = %d %s", code, body)
	}

	if code, _ := rawDo(t, ts, http.MethodGet, path.Dir(status.Path)+"/ghost"); code != http.StatusNotFound {
		t.Errorf("unknown operation = %d, want 404", code)
	}
}

// azurerm reads the verification id and the mTLS switch without a nil check, so
// an environment always returns both.
func TestSDKEnvironmentPeerSettings(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	envs := createEnv(t, ts)

	env, err := envs.Get(ctx, rgName, envName, nil)
	if err != nil || env.Properties.PeerAuthentication == nil || *env.Properties.PeerAuthentication.Mtls.Enabled ||
		len(*env.Properties.CustomDomainConfiguration.CustomDomainVerificationID) != 64 {
		t.Fatalf("new environment = %+v, %v", env.Properties, err)
	}

	for _, change := range []armappcontainers.ManagedEnvironment{
		{Location: to.Ptr("eastus"), Properties: &armappcontainers.ManagedEnvironmentProperties{
			PeerAuthentication: &armappcontainers.ManagedEnvironmentPropertiesPeerAuthentication{
				Mtls: &armappcontainers.Mtls{Enabled: to.Ptr(true)},
			},
		}},
		{Location: to.Ptr("eastus"), Tags: map[string]*string{"a": to.Ptr("b")}},
	} {
		poller, err := envs.BeginUpdate(ctx, rgName, envName, change, nil)
		if got := done(t, poller, err); !*got.Properties.PeerAuthentication.Mtls.Enabled {
			t.Fatalf("mTLS is off after the update %+v", change)
		}
	}
}
