package cloudrun_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	run "google.golang.org/api/run/v2"
)

// These tests pin GCP-127: every documented input field of a service, a job and
// their containers is stored and returned.

const fullContainers = `[
	{"name":"app","image":"img1","workingDir":"/app","baseImageUri":"us-docker.pkg.dev/base/go","sandboxLauncher":true,
	 "ports":[{"name":"http1","containerPort":9090}],
	 "volumeMounts":[{"name":"mem","mountPath":"/cache","subPath":"a"},{"name":"sec","mountPath":"/secrets"},
		{"name":"sql","mountPath":"/cloudsql"},{"name":"share","mountPath":"/nfs"},{"name":"bucket","mountPath":"/gcs"}],
	 "startupProbe":{"tcpSocket":{"port":8080},"initialDelaySeconds":5,"timeoutSeconds":240,"periodSeconds":240,"failureThreshold":1},
	 "livenessProbe":{"httpGet":{"path":"/h","port":8081,"httpHeaders":[{"name":"X-A","value":"1"}]},
		"timeoutSeconds":2,"periodSeconds":20,"failureThreshold":4},
	 "readinessProbe":{"grpc":{"port":8082,"service":"health"},"timeoutSeconds":1,"periodSeconds":10,"failureThreshold":3},
	 "sourceCode":{"cloudStorageSource":{"bucket":"src","object":"app.zip","generation":"123456789012"}},
	 "dependsOn":["side"]},
	{"name":"side","image":"img2"}]`

const fullVolumes = `[
	{"name":"mem","emptyDir":{"medium":"MEMORY","sizeLimit":"128Mi"}},
	{"name":"sec","secret":{"secret":"s","defaultMode":292,"items":[{"path":"p","version":"latest","mode":256}]}},
	{"name":"sql","cloudSqlInstance":{"instances":["p:us-central1:db"]}},
	{"name":"share","nfs":{"server":"10.0.0.1","path":"/export","readOnly":true}},
	{"name":"bucket","gcs":{"bucket":"b","readOnly":true,"mountOptions":["implicit-dirs","uid=1"]}}]`

const fullTask = `"volumes":` + fullVolumes + `,"containers":` + fullContainers + `,
	"encryptionKey":"projects/p/locations/us-central1/keyRings/r/cryptoKeys/k",
	"nodeSelector":{"accelerator":"nvidia-l4"},"gpuZonalRedundancyDisabled":false`

const fullService = `{
	"defaultUriDisabled":true,"iapEnabled":true,"sshEnabled":true,
	"binaryAuthorization":{"useDefault":true,"breakglassJustification":"incident"},
	"buildConfig":{"sourceLocation":"gs://b/o","functionTarget":"f","imageUri":"img","baseImage":"base","enableAutomaticUpdates":true,
		"workerPool":"w","environmentVariables":{"A":"1"},"serviceAccount":"projects/p/serviceAccounts/b@p.iam.gserviceaccount.com"},
	"multiRegionSettings":{"regions":["us-central1","us-east1"],"multiRegionId":"m"},
	"scaling":{"minInstanceCount":1,"maxInstanceCount":7,"scalingMode":"MANUAL","manualInstanceCount":0},
	"template":{` + fullTask + `,
		"client":"tf","clientVersion":"1.2","healthCheckDisabled":true,
		"encryptionKeyRevocationAction":"SHUTDOWN","encryptionKeyShutdownDuration":"7200s",
		"serviceMesh":{"mesh":"projects/p/locations/global/meshes/m"},
		"scaling":{"minInstanceCount":1,"maxInstanceCount":5,"cpuUtilization":0.5,"concurrencyUtilization":0}}}`

const fullJob = `{
	"client":"tf","clientVersion":"1.2","startExecutionToken":"start",
	"binaryAuthorization":{"policy":"projects/p/platforms/cloudRun/pol"},
	"template":{"labels":{"a":"b"},"annotations":{"note":"x"},"client":"tpl","clientVersion":"3",
		"template":{` + fullTask + `}}}`

func parseJSON(t *testing.T, raw string) map[string]any {
	t.Helper()

	var v map[string]any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}

	return v
}

// missing lists every value of want that got does not have at the same path.
func missing(at string, want, got any) []string {
	switch w := want.(type) {
	case map[string]any:
		g, _ := got.(map[string]any)

		var out []string
		for k, v := range w {
			out = append(out, missing(at+"."+k, v, g[k])...)
		}

		if g == nil {
			out = append(out, at)
		}

		return out
	case []any:
		g, _ := got.([]any)
		if len(g) != len(w) {
			return []string{fmt.Sprintf("%s = %v, want %v", at, got, want)}
		}

		var out []string
		for i := range w {
			out = append(out, missing(fmt.Sprintf("%s[%d]", at, i), w[i], g[i])...)
		}

		return out
	default:
		if want != got {
			return []string{fmt.Sprintf("%s = %v, want %v", at, got, want)}
		}

		return nil
	}
}

func wantFields(t *testing.T, what string, want, got any) {
	t.Helper()

	lost := missing("", want, got)
	slices.Sort(lost)

	for _, m := range lost {
		t.Errorf("%s: %s", what, m)
	}
}

func TestServiceFieldsRoundTrip(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent + "/services"

	if code, body := rawCall(t, http.MethodPost, base+"?serviceId=web", fullService); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	want := parseJSON(t, fullService)
	got, _ := getJSON(t, base+"/web")
	wantFields(t, "service", want, got)

	// The revision holds the template, apart from the deploy-time health check.
	list, _ := getJSON(t, base+"/web/revisions")
	template := want["template"].(map[string]any)
	delete(template, "healthCheckDisabled")
	wantFields(t, "revision", template, list["revisions"].([]any)[0])

	// Sending the same template again cuts no revision. Leaving it out clears it.
	if code, body := rawCall(t, http.MethodPatch, base+"/web", fullService); code != http.StatusOK {
		t.Fatalf("patch = %d %s", code, body)
	}

	if list, _ = getJSON(t, base+"/web/revisions"); len(list["revisions"].([]any)) != 1 {
		t.Errorf("an unchanged template cut a revision: %v", list)
	}

	if code, body := rawCall(t, http.MethodPatch, base+"/web", `{"template":{"containers":[{"image":"img1"}]}}`); code != http.StatusOK {
		t.Fatalf("clearing patch = %d %s", code, body)
	}

	got, _ = getJSON(t, base+"/web")
	for _, field := range []string{"defaultUriDisabled", "binaryAuthorization", "buildConfig", "scaling", "iapEnabled"} {
		if got[field] != nil {
			t.Errorf("%s after a full replace without it = %v, want none", field, got[field])
		}
	}

	if v := got["template"].(map[string]any)["volumes"]; v != nil {
		t.Errorf("volumes after a full replace without them = %v, want none", v)
	}
}

func TestJobFieldsRoundTrip(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent + "/jobs"
	want := parseJSON(t, fullJob)

	if code, body := rawCall(t, http.MethodPost, base+"?jobId=batch", fullJob); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	got, _ := getJSON(t, base+"/batch")
	wantFields(t, "created job", want, got)

	if code, body := rawCall(t, http.MethodPost, base+"?jobId=plain", `{"template":{"template":{"containers":[{"image":"i"}]}}}`); code != http.StatusOK {
		t.Fatalf("create plain = %d %s", code, body)
	}

	if code, body := rawCall(t, http.MethodPatch, base+"/plain", fullJob); code != http.StatusOK {
		t.Fatalf("patch = %d %s", code, body)
	}

	got, _ = getJSON(t, base+"/plain")
	wantFields(t, "patched job", want, got)
}

// TestServiceMaskedSettings patches one field at a time: the named one changes
// and the others stay.
func TestServiceMaskedSettings(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent + "/services"

	if code, body := rawCall(t, http.MethodPost, base+"?serviceId=web", fullService); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	want := parseJSON(t, fullService)

	for mask, value := range map[string]any{
		"binaryAuthorization.breakglassJustification": "other",
		"buildConfig.functionTarget":                  "g", "buildConfig.sourceLocation": "gs://b/2", "buildConfig.imageUri": "i2",
		"buildConfig.baseImage": "b2", "buildConfig.workerPool": "w2", "buildConfig.serviceAccount": "sa2",
		"buildConfig.environmentVariables": map[string]any{"B": "2"},
		"multiRegionSettings.regions":      []any{"us-east4"}, "multiRegionSettings.multiRegionId": "m2",
		"scaling.maxInstanceCount": 9.0, "scaling.scalingMode": "AUTOMATIC", "scaling.manualInstanceCount": 3.0,
		"template.nodeSelector.accelerator": "nvidia-rtx", "template.serviceMesh.mesh": "mesh2",
		"template.encryptionKey": "key2", "template.encryptionKeyRevocationAction": "PREVENT_NEW",
		"template.encryptionKeyShutdownDuration": "3600s", "template.gpuZonalRedundancyDisabled": true,
		"template.client": "c2", "template.clientVersion": "2",
		"template.scaling.cpuUtilization": 0.6, "template.scaling.concurrencyUtilization": 0.7,
	} {
		path := strings.Split(mask, ".")
		body := map[string]any{path[len(path)-1]: value}

		for i := len(path) - 2; i >= 0; i-- {
			body = map[string]any{path[i]: body}
		}

		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}

		if code, out := rawCall(t, http.MethodPatch, base+"/web?updateMask="+mask, string(raw)); code != http.StatusOK {
			t.Fatalf("patch %s = %d %s", mask, code, out)
		}

		at := want
		for _, p := range path[:len(path)-1] {
			at = at[p].(map[string]any)
		}

		at[path[len(path)-1]] = value

		got, _ := getJSON(t, base+"/web")
		wantFields(t, "after a patch of "+mask, want, got)
	}

	const cleared = "defaultUriDisabled,iap_enabled,sshEnabled,binaryAuthorization,buildConfig,multiRegionSettings"
	if code, out := rawCall(t, http.MethodPatch, base+"/web?updateMask="+cleared, `{}`); code != http.StatusOK {
		t.Fatalf("clearing patch = %d %s", code, out)
	}

	got, _ := getJSON(t, base+"/web")
	for _, field := range []string{
		"defaultUriDisabled", "iapEnabled", "sshEnabled", "binaryAuthorization", "buildConfig", "multiRegionSettings",
	} {
		if got[field] != nil {
			t.Errorf("%s = %v after a patch that clears it", field, got[field])
		}
	}
}

// TestNumericSettingEnums covers the GAPIC REST client, which sends an enum as a
// number.
func TestNumericSettingEnums(t *testing.T) {
	svc, url := newRunWithURL(t)

	if code, body := rawCall(t, http.MethodPost, url+"/v2/"+parent+"/services?serviceId=web", `{"scaling":{"scalingMode":2},
		"template":{"encryptionKeyRevocationAction":1,"volumes":[{"name":"v","emptyDir":{"medium":2}}],
		"containers":[{"image":"i"}]}}`); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	got := getWeb(t, svc)
	if got.Scaling.ScalingMode != "MANUAL" || got.Template.EncryptionKeyRevocationAction != "PREVENT_NEW" ||
		got.Template.Volumes[0].EmptyDir.Medium != "DISK" {
		t.Errorf("enums = %q %q %+v", got.Scaling.ScalingMode, got.Template.EncryptionKeyRevocationAction, got.Template.Volumes[0])
	}
}

// TestSDKProbeDefaults checks what Cloud Run fills in for a probe that names only
// its action.
func TestSDKProbeDefaults(t *testing.T) {
	svc := newRun(t, nil)

	in := sdkService()
	in.Template.Containers[0].StartupProbe = &run.GoogleCloudRunV2Probe{TcpSocket: &run.GoogleCloudRunV2TCPSocketAction{}}
	in.Template.Containers[0].LivenessProbe = &run.GoogleCloudRunV2Probe{HttpGet: &run.GoogleCloudRunV2HTTPGetAction{}}
	createWebService(t, svc, in)

	c := getWeb(t, svc).Template.Containers[0]
	for name, p := range map[string]*run.GoogleCloudRunV2Probe{"startup": c.StartupProbe, "liveness": c.LivenessProbe} {
		if p == nil || p.TimeoutSeconds != 1 || p.PeriodSeconds != 10 || p.FailureThreshold != 3 || p.InitialDelaySeconds != 0 {
			t.Fatalf("%s probe = %+v, want timeout 1, period 10, threshold 3", name, p)
		}
	}

	if c.StartupProbe.TcpSocket.Port != 8080 || c.LivenessProbe.HttpGet.Port != 8080 || c.LivenessProbe.HttpGet.Path != "/" {
		t.Errorf("actions = %+v %+v, want port 8080 and path /", c.StartupProbe.TcpSocket, c.LivenessProbe.HttpGet)
	}
}

const v1Pod = `"nodeSelector":{"run.googleapis.com/accelerator":"nvidia-l4"},
	"volumes":[{"name":"mem","emptyDir":{"medium":"Memory","sizeLimit":"128Mi"}},
		{"name":"sec","secret":{"secretName":"s","defaultMode":292,"items":[{"key":"latest","path":"p","mode":256}]}},
		{"name":"share","nfs":{"server":"10.0.0.1","path":"/export","readOnly":true}},
		{"name":"bucket","csi":{"driver":"gcsfuse.run.googleapis.com","readOnly":true,
			"volumeAttributes":{"bucketName":"b","mountOptions":"implicit-dirs,uid=1"}}}],
	"containers":[{"name":"app","image":"img1","workingDir":"/app","sandboxLauncher":true,
		"volumeMounts":[{"name":"mem","mountPath":"/cache"},{"name":"sec","mountPath":"/secrets"}],
		"startupProbe":{"tcpSocket":{"port":8080},"timeoutSeconds":240,"periodSeconds":240,"failureThreshold":1},
		"livenessProbe":{"httpGet":{"path":"/h","port":8080},"timeoutSeconds":1,"periodSeconds":10,"failureThreshold":3}},
		{"name":"side","image":"img2"}]`

const v1TaskAnnotations = `"run.googleapis.com/encryption-key":"projects/p/locations/us-central1/keyRings/r/cryptoKeys/k",
	"run.googleapis.com/cloudsql-instances":"p:us-central1:db,p:us-central1:db2",
	"run.googleapis.com/gpu-zonal-redundancy-disabled":"true",
	"run.googleapis.com/base-images":"{\"app\":\"base\"}",
	"run.googleapis.com/container-dependencies":"{\"app\":[\"side\"]}"`

const v1ServiceBody = `{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"web","annotations":{
	"run.googleapis.com/binary-authorization":"default","run.googleapis.com/binary-authorization-breakglass":"incident",
	"run.googleapis.com/default-url-disabled":"true","run.googleapis.com/iap-enabled":"true",
	"run.googleapis.com/maxScale":"7","run.googleapis.com/scalingMode":"manual","run.googleapis.com/manualInstanceCount":"0"}},
	"spec":{"template":{"metadata":{"annotations":{` + v1TaskAnnotations + `,"run.googleapis.com/health-check-disabled":"true",
		"run.googleapis.com/post-key-revocation-action-type":"shut-down","run.googleapis.com/encryption-key-shutdown-hours":"2",
		"run.googleapis.com/mesh":"m"}},"spec":{` + v1Pod + `}}}}`

const v1JobBody = `{"apiVersion":"run.googleapis.com/v1","kind":"Job","metadata":{"name":"batch","annotations":{
	"run.googleapis.com/binary-authorization":"projects/p/platforms/cloudRun/pol"}},
	"spec":{"template":{"metadata":{"labels":{"a":"b"},"annotations":{` + v1TaskAnnotations + `,"custom":"x"}},
		"spec":{"template":{"spec":{` + v1Pod + `}}}}}}`

// TestV1SettingsRoundTrip covers the same fields through the v1 API: they come
// back as sent, v2 shows them as typed fields, and a v1 read and replace of the
// service keeps them.
func TestV1SettingsRoundTrip(t *testing.T) {
	_, url := newRunWithURL(t)

	const (
		services = "/apis/serving.knative.dev/v1/namespaces/" + project + "/services"
		jobs     = "/apis/run.googleapis.com/v1/namespaces/" + project + "/jobs"
	)

	task := `"encryptionKey":"projects/p/locations/us-central1/keyRings/r/cryptoKeys/k","nodeSelector":{"accelerator":"nvidia-l4"},
		"gpuZonalRedundancyDisabled":true,"volumes":[{"name":"mem","emptyDir":{"medium":"MEMORY","sizeLimit":"128Mi"}},
		{"name":"sec","secret":{"secret":"s","items":[{"version":"latest","path":"p","mode":256}]}},{"name":"share"},
		{"name":"bucket","gcs":{"bucket":"b","readOnly":true,"mountOptions":["implicit-dirs","uid=1"]}},
		{"name":"cloudsql","cloudSqlInstance":{"instances":["p:us-central1:db","p:us-central1:db2"]}}],
		"containers":[{"workingDir":"/app","dependsOn":["side"],"baseImageUri":"base","volumeMounts":[{"name":"mem"},{"name":"sec"},
		{"name":"cloudsql","mountPath":"/cloudsql"}]},{"name":"side"}]`

	for _, tt := range []struct{ kind, collection, id, body, v2 string }{
		{"services", services, "web", v1ServiceBody, `{"defaultUriDisabled":true,"iapEnabled":true,
			"binaryAuthorization":{"useDefault":true,"breakglassJustification":"incident"},
			"scaling":{"maxInstanceCount":7,"scalingMode":"MANUAL","manualInstanceCount":0},
			"template":{"healthCheckDisabled":true,"encryptionKeyRevocationAction":"SHUTDOWN",
			"encryptionKeyShutdownDuration":"7200s","serviceMesh":{"mesh":"m"},` + task + `}}`},
		{"jobs", jobs, "batch", v1JobBody, `{"binaryAuthorization":{"policy":"projects/p/platforms/cloudRun/pol"},
			"template":{"labels":{"a":"b"},"annotations":{"custom":"x"},"template":{` + task + `}}}`},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			if code, body := rawCall(t, http.MethodPost, url+tt.collection, tt.body); code != http.StatusOK {
				t.Fatalf("create = %d %s", code, body)
			}

			item := url + tt.collection + "/" + tt.id
			_, read := rawCall(t, http.MethodGet, item, "")
			wantFields(t, "v1", parseJSON(t, tt.body), parseJSON(t, read))

			got, _ := getJSON(t, url+"/v2/"+parent+"/"+tt.kind+"/"+tt.id)
			wantFields(t, "v2", parseJSON(t, tt.v2), got)

			if code, body := rawCall(t, http.MethodPut, item, read); code != http.StatusOK {
				t.Fatalf("replace = %d %s", code, body)
			}

			got, _ = getJSON(t, url+"/v2/"+parent+"/"+tt.kind+"/"+tt.id)
			wantFields(t, "v2 after a v1 replace", parseJSON(t, tt.v2), got)
		})
	}
}

// TestExecutionReportsItsTemplate pins GCP-141: an execution and its tasks report
// the template they came from, through both API versions.
func TestExecutionReportsItsTemplate(t *testing.T) {
	_, url := newRunWithURL(t)
	base := url + "/v2/" + parent + "/jobs"

	job := `{"launchStage":"BETA","template":{"labels":{"a":"b"},"annotations":{"note":"x"},"taskCount":4,"parallelism":2,
		"template":{"serviceAccount":"sa@p.iam.gserviceaccount.com","maxRetries":1,"timeout":"60s",
		"executionEnvironment":"EXECUTION_ENVIRONMENT_GEN2","vpcAccess":{"connector":"c","egress":"ALL_TRAFFIC"},` + fullTask + `}}}`
	if code, body := rawCall(t, http.MethodPost, base+"?jobId=batch", job); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	op := postJSON(t, base+"/batch:run", map[string]any{})
	name := op["response"].(map[string]any)["name"].(string)

	template := parseJSON(t, job)["template"].(map[string]any)
	task := template["template"].(map[string]any)
	want := map[string]any{
		"parallelism": 2.0, "taskCount": 4.0, "observedGeneration": "1", "launchStage": "BETA",
		"labels": template["labels"], "annotations": template["annotations"], "template": task,
	}

	got, _ := getJSON(t, url+"/v2/"+name)
	wantFields(t, "execution", want, got)
	wantFields(t, "run response", want, op["response"])

	for _, field := range []string{"etag", "updateTime"} {
		if got[field] == nil {
			t.Errorf("execution has no %s", field)
		}
	}

	taskWant := map[string]any{"labels": template["labels"], "annotations": template["annotations"], "etag": got["etag"]}
	for k, v := range task {
		taskWant[k] = v
	}

	tasks, _ := getJSON(t, url+"/v2/"+name+"/tasks")
	wantFields(t, "listed task", taskWant, tasks["tasks"].([]any)[0])

	one, _ := getJSON(t, url+"/v2/"+name+"/tasks/"+lastSeg(name)+"-0")
	wantFields(t, "task", taskWant, one)

	spec := map[string]any{
		"maxRetries": 1.0, "timeoutSeconds": "60", "serviceAccountName": "sa@p.iam.gserviceaccount.com",
		"nodeSelector": map[string]any{"run.googleapis.com/accelerator": "nvidia-l4"},
	}
	metadata := map[string]any{
		"labels": map[string]any{"a": "b"},
		"annotations": map[string]any{
			"note": "x", "run.googleapis.com/execution-environment": "gen2", "run.googleapis.com/vpc-access-connector": "c",
			"run.googleapis.com/cloudsql-instances": "p:us-central1:db",
		},
	}
	v1 := url + "/apis/run.googleapis.com/v1/namespaces/" + project

	got, _ = getJSON(t, v1+"/executions/"+lastSeg(name))
	wantFields(t, "v1 execution", map[string]any{
		"metadata": metadata,
		"spec":     map[string]any{"parallelism": 2.0, "taskCount": 4.0, "template": map[string]any{"spec": spec}},
	}, got)

	got, _ = getJSON(t, v1+"/tasks/"+lastSeg(name)+"-0")
	wantFields(t, "v1 task", map[string]any{"metadata": metadata, "spec": spec}, got)
}

// A v1 replace keeps the launch stage a v2 create set.
func TestV1ReplaceKeepsLaunchStage(t *testing.T) {
	_, url := newRunWithURL(t)

	for _, tt := range []struct{ kind, idParam, v1, body string }{
		{"services", "serviceId", "/apis/serving.knative.dev/v1/namespaces/" + project + "/services",
			`{"launchStage":"BETA","template":{"containers":[{"image":"i"}]}}`},
		{"jobs", "jobId", "/apis/run.googleapis.com/v1/namespaces/" + project + "/jobs",
			`{"launchStage":"BETA","template":{"template":{"containers":[{"image":"i"}]}}}`},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			v2 := url + "/v2/" + parent + "/" + tt.kind
			if code, body := rawCall(t, http.MethodPost, v2+"?"+tt.idParam+"=staged", tt.body); code != http.StatusOK {
				t.Fatalf("create = %d %s", code, body)
			}

			_, read := rawCall(t, http.MethodGet, url+tt.v1+"/staged", "")
			if code, body := rawCall(t, http.MethodPut, url+tt.v1+"/staged", read); code != http.StatusOK {
				t.Fatalf("replace = %d %s", code, body)
			}

			got, _ := getJSON(t, v2+"/staged")
			wantFields(t, "after a v1 replace", parseJSON(t, `{"launchStage":"BETA"}`), got)
		})
	}
}

// A v1 annotation that cannot be read is refused, and what is stored stays.
func TestV1MalformedAnnotationRefused(t *testing.T) {
	_, url := newRunWithURL(t)
	services := url + "/apis/serving.knative.dev/v1/namespaces/" + project + "/services"

	manifest := func(key, value string, template bool) string {
		ann := `{"annotations":{"` + key + `":` + strconv.Quote(value) + `}}`
		meta, tmpl := `{"name":"web","annotations":{"run.googleapis.com/maxScale":"7"}}`, `{}`

		if template {
			tmpl = ann
		} else if key != "" {
			meta = `{"name":"web","annotations":{"` + key + `":` + strconv.Quote(value) + `}}`
		}

		return `{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":` + meta +
			`,"spec":{"template":{"metadata":` + tmpl + `,"spec":{"containers":[{"image":"i"}]}}}}`
	}

	if code, body := rawCall(t, http.MethodPost, services, manifest("", "", false)); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	for _, tt := range []struct {
		key      string
		template bool
	}{
		{"run.googleapis.com/maxScale", false},
		{"run.googleapis.com/manualInstanceCount", false},
		{"run.googleapis.com/encryption-key-shutdown-hours", true},
		{"run.googleapis.com/container-dependencies", true},
		{"run.googleapis.com/base-images", true},
	} {
		code, body := rawCall(t, http.MethodPut, services+"/web", manifest(tt.key, "abc", tt.template))
		if code != http.StatusBadRequest || !strings.Contains(body, "INVALID_ARGUMENT") || !strings.Contains(body, tt.key) {
			t.Errorf("%s: replace = %d %s, want 400 naming it", tt.key, code, body)
		}
	}

	got, _ := getJSON(t, url+"/v2/"+parent+"/services/web")
	wantFields(t, "stored", parseJSON(t, `{"scaling":{"maxInstanceCount":7}}`), got)
}
