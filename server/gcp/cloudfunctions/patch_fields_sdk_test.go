package cloudfunctions_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
)

// TestSDKGen2PatchInstanceCount reproduces the dropped-scaling finding: a gen2
// PATCH of serviceConfig.maxInstanceCount must reflect on the next Get instead of
// being silently discarded by the merge.
func TestSDKGen2PatchInstanceCount(t *testing.T) {
	svc := newGCPV2Service(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"
	name := parent + "/functions/scale"

	if _, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{Runtime: "python312", EntryPoint: "Hello", Source: gen2Source()},
		ServiceConfig: &cloudfunctions2.ServiceConfig{
			MaxInstanceCount: 7,
			MinInstanceCount: 1,
		},
	}).FunctionId("scale").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.ServiceConfig.MaxInstanceCount != 7 {
		t.Fatalf("maxInstanceCount = %d at create, want 7", got.ServiceConfig.MaxInstanceCount)
	}

	if _, err := svc.Projects.Locations.Functions.Patch(name, &cloudfunctions2.Function{
		ServiceConfig: &cloudfunctions2.ServiceConfig{MaxInstanceCount: 20},
	}).UpdateMask("serviceConfig.maxInstanceCount").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got2, err := svc.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if got2.ServiceConfig.MaxInstanceCount != 20 {
		t.Fatalf("maxInstanceCount = %d after patch, want 20", got2.ServiceConfig.MaxInstanceCount)
	}

	// The unmasked minInstanceCount must survive the scaling patch.
	if got2.ServiceConfig.MinInstanceCount != 1 {
		t.Fatalf("minInstanceCount = %d after patch, want 1 preserved", got2.ServiceConfig.MinInstanceCount)
	}
}

// TestSDKGen2PatchPartialBuildConfig reproduces the wholesale-buildConfig-replace
// finding: a partial buildConfig PATCH must merge sub-fields, leaving the
// unmasked runtime and entryPoint intact.
func TestSDKGen2PatchPartialBuildConfig(t *testing.T) {
	svc := newGCPV2Service(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"
	name := parent + "/functions/build"

	if _, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{Runtime: "python312", EntryPoint: "Hello", Source: gen2Source()},
	}).FunctionId("build").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := svc.Projects.Locations.Functions.Patch(name, &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{
			EnvironmentVariables: map[string]string{"K": "V"},
		},
	}).UpdateMask("buildConfig.environmentVariables").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := svc.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if got.BuildConfig.Runtime != "python312" {
		t.Fatalf("buildConfig.runtime = %q after partial patch, want python312 preserved", got.BuildConfig.Runtime)
	}

	if got.BuildConfig.EntryPoint != "Hello" {
		t.Fatalf("buildConfig.entryPoint = %q after partial patch, want Hello preserved", got.BuildConfig.EntryPoint)
	}

	if got.BuildConfig.EnvironmentVariables["K"] != "V" {
		t.Fatalf("buildConfig.environmentVariables = %v, want K=V applied", got.BuildConfig.EnvironmentVariables)
	}
}

// TestSDKGen1EventTriggerRoundTrip reproduces the missing-eventTrigger finding: an
// event-driven gen1 function must round-trip its eventTrigger and advertise NO
// httpsTrigger (the two are mutually exclusive).
func TestSDKGen1EventTriggerRoundTrip(t *testing.T) {
	svc := newGCPSDKService(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"
	name := parent + "/functions/onpublish"

	if _, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             name,
		Runtime:          "python312",
		EventTrigger: &cloudfunctions.EventTrigger{
			EventType: "google.pubsub.topic.publish",
			Resource:  "projects/demo/topics/events",
			Service:   "pubsub.googleapis.com",
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.EventTrigger == nil {
		t.Fatal("eventTrigger missing, want it round-tripped")
	}

	if got.EventTrigger.EventType != "google.pubsub.topic.publish" {
		t.Fatalf("eventType = %q, want google.pubsub.topic.publish", got.EventTrigger.EventType)
	}

	if got.EventTrigger.Resource != "projects/demo/topics/events" {
		t.Fatalf("resource = %q, want the created topic", got.EventTrigger.Resource)
	}

	if got.HttpsTrigger != nil {
		t.Fatalf("httpsTrigger = %+v, want nil for an event-driven function", got.HttpsTrigger)
	}
}

// TestSDKGen1FieldRoundTrip reproduces the dropped-field finding: description and
// vpcConnector supplied at create must round-trip through Get.
func TestSDKGen1FieldRoundTrip(t *testing.T) {
	svc := newGCPSDKService(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"
	name := parent + "/functions/rich"

	if _, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             name,
		Runtime:          "python312",
		Description:      "handles orders",
		VpcConnector:     "projects/demo/locations/us-central1/connectors/vpc",
		MaxInstances:     5,
		HttpsTrigger:     &cloudfunctions.HttpsTrigger{},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Description != "handles orders" {
		t.Fatalf("description = %q, want 'handles orders'", got.Description)
	}

	if got.VpcConnector != "projects/demo/locations/us-central1/connectors/vpc" {
		t.Fatalf("vpcConnector = %q, want the created connector", got.VpcConnector)
	}

	if got.MaxInstances != 5 {
		t.Fatalf("maxInstances = %d, want 5", got.MaxInstances)
	}
}

// TestSDKGen1UpdateMaskClears reproduces the ignored-updateMask finding: a masked
// field must be CLEARED when the PATCH body omits it, and an unmasked field must
// survive the same patch.
func TestSDKGen1UpdateMaskClears(t *testing.T) {
	svc := newGCPSDKService(t)
	ctx := context.Background()

	parent := "projects/demo/locations/us-central1"
	name := parent + "/functions/clearable"

	if _, err := svc.Projects.Locations.Functions.Create(parent, &cloudfunctions.CloudFunction{
		SourceRepository: gen1Source(),
		Name:             name,
		Runtime:          "python312",
		Description:      "keep me",
		VpcConnector:     "projects/demo/locations/us-central1/connectors/vpc",
		HttpsTrigger:     &cloudfunctions.HttpsTrigger{},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Mask names vpcConnector but the body omits it -> clear vpcConnector, while
	// the unmasked description survives.
	if _, err := svc.Projects.Locations.Functions.Patch(name, &cloudfunctions.CloudFunction{
		Name: name,
	}).UpdateMask("vpcConnector").Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	got, err := svc.Projects.Locations.Functions.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if got.VpcConnector != "" {
		t.Fatalf("vpcConnector = %q after masked clear, want empty", got.VpcConnector)
	}

	if got.Description != "keep me" {
		t.Fatalf("description = %q after unrelated patch, want 'keep me' preserved", got.Description)
	}
}

// TestSDKGen2FieldRoundTrip checks that get returns every settable v2 field a
// create sets.
func TestSDKGen2FieldRoundTrip(t *testing.T) {
	svc := newGCPV2Service(t)

	want := &cloudfunctions2.Function{
		KmsKeyName: "projects/p/locations/us-central1/keyRings/k/cryptoKeys/c",
		BuildConfig: &cloudfunctions2.BuildConfig{
			Runtime: "nodejs22", EntryPoint: "h", SourceToken: "tok",
			OnDeployUpdatePolicy: &cloudfunctions2.OnDeployUpdatePolicy{},
			Source: &cloudfunctions2.Source{RepoSource: &cloudfunctions2.RepoSource{
				ProjectId: "p", RepoName: "r", BranchName: "main", Dir: "src",
			}},
		},
		ServiceConfig: &cloudfunctions2.ServiceConfig{
			BinaryAuthorizationPolicy: "projects/p/platforms/cloudRun/policies/x",
			SecurityLevel:             "SECURE_ALWAYS",
			DirectVpcEgress:           "VPC_EGRESS_ALL_TRAFFIC",
			DirectVpcNetworkInterface: []*cloudfunctions2.DirectVpcNetworkInterface{
				{Network: "n", Subnetwork: "s", Tags: []string{"t"}},
			},
		},
		EventTrigger: &cloudfunctions2.EventTrigger{
			EventType:   "google.cloud.pubsub.topic.v1.messagePublished",
			PubsubTopic: "projects/demo/topics/t",
			Channel:     "projects/p/locations/us-central1/channels/c",
			Service:     "pubsub.googleapis.com",
		},
	}

	if _, err := svc.Projects.Locations.Functions.Create(runParent, want).FunctionId("full").Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got := getGen2(t, svc, "full")

	if repo := got.BuildConfig.Source.RepoSource; repo == nil || repo.RepoName != "r" || repo.BranchName != "main" ||
		repo.ProjectId != "p" || repo.Dir != "src" {
		t.Errorf("repoSource = %+v", repo)
	}

	if bc := got.BuildConfig; bc.OnDeployUpdatePolicy == nil || bc.AutomaticUpdatePolicy != nil || bc.SourceToken != "tok" {
		t.Errorf("buildConfig = %+v", bc)
	}

	sc, ws := got.ServiceConfig, want.ServiceConfig
	if sc.BinaryAuthorizationPolicy != ws.BinaryAuthorizationPolicy || sc.SecurityLevel != ws.SecurityLevel ||
		sc.DirectVpcEgress != ws.DirectVpcEgress {
		t.Errorf("serviceConfig = %+v", sc)
	}

	if nics := sc.DirectVpcNetworkInterface; len(nics) != 1 || nics[0].Network != "n" || nics[0].Subnetwork != "s" ||
		len(nics[0].Tags) != 1 {
		t.Errorf("directVpcNetworkInterface = %+v", nics)
	}

	if et := got.EventTrigger; et.Channel != want.EventTrigger.Channel || et.Service != want.EventTrigger.Service {
		t.Errorf("eventTrigger = %+v", et)
	}
}

func getGen2(t *testing.T, svc *cloudfunctions2.Service, id string) *cloudfunctions2.Function {
	t.Helper()

	got, err := svc.Projects.Locations.Functions.Get(runParent + "/functions/" + id).Do()
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}

	return got
}

// patchGen2 patches a function and returns it as the next get reads it.
func patchGen2(t *testing.T, svc *cloudfunctions2.Service, id, mask string, body *cloudfunctions2.Function) *cloudfunctions2.Function {
	t.Helper()

	call := svc.Projects.Locations.Functions.Patch(runParent+"/functions/"+id, body)
	if mask != "" {
		call = call.UpdateMask(mask)
	}

	if _, err := call.Do(); err != nil {
		t.Fatalf("Patch %q: %v", mask, err)
	}

	return getGen2(t, svc, id)
}

func createPatchTarget(t *testing.T, svc *cloudfunctions2.Service) *cloudfunctions2.Function {
	t.Helper()

	if _, err := svc.Projects.Locations.Functions.Create(runParent, &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{
			Runtime: "nodejs22", EntryPoint: "h", AutomaticUpdatePolicy: &cloudfunctions2.AutomaticUpdatePolicy{},
			Source: &cloudfunctions2.Source{StorageSource: &cloudfunctions2.StorageSource{Bucket: "sources", Object: "o.zip"}},
		},
		ServiceConfig: &cloudfunctions2.ServiceConfig{
			EnvironmentVariables: map[string]string{"X": "1"}, MaxInstanceCount: 5, MinInstanceCount: 1, AvailableMemory: "1Gi",
		},
		EventTrigger: &cloudfunctions2.EventTrigger{
			EventType: "google.cloud.pubsub.topic.v1.messagePublished", PubsubTopic: "projects/demo/topics/t",
			RetryPolicy: "RETRY_POLICY_RETRY",
		},
	}).FunctionId("fn").Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	return getGen2(t, svc, "fn")
}

// TestSDKGen2PatchMaskSetsAndClears checks that each path of updateMask takes
// the value of the body, and is cleared when the body has none.
func TestSDKGen2PatchMaskSetsAndClears(t *testing.T) {
	svc := newGCPV2Service(t)
	before := createPatchTarget(t, svc)

	const key = "projects/p/locations/us-central1/keyRings/k/cryptoKeys/c"
	if got := patchGen2(t, svc, "fn", "kmsKeyName", &cloudfunctions2.Function{KmsKeyName: key}); got.KmsKeyName != key {
		t.Errorf("kmsKeyName = %q, want %q", got.KmsKeyName, key)
	}

	got := patchGen2(t, svc, "fn", "event_trigger.retry_policy", &cloudfunctions2.Function{
		EventTrigger: &cloudfunctions2.EventTrigger{RetryPolicy: "RETRY_POLICY_DO_NOT_RETRY"},
	})
	if et := got.EventTrigger; et.RetryPolicy != "RETRY_POLICY_DO_NOT_RETRY" || et.PubsubTopic == "" ||
		et.Trigger != before.EventTrigger.Trigger {
		t.Errorf("eventTrigger = %+v, want only retryPolicy changed", et)
	}

	got = patchGen2(t, svc, "fn", "serviceConfig.environmentVariables,serviceConfig.maxInstanceCount", &cloudfunctions2.Function{})
	if sc := got.ServiceConfig; len(sc.EnvironmentVariables) != 0 || sc.MaxInstanceCount != 0 || sc.MinInstanceCount != 1 {
		t.Errorf("serviceConfig = %+v, want env and maxInstanceCount cleared", sc)
	}

	got = patchGen2(t, svc, "fn", "serviceConfig.binaryAuthorizationPolicy", &cloudfunctions2.Function{
		ServiceConfig: &cloudfunctions2.ServiceConfig{BinaryAuthorizationPolicy: "default"},
	})
	if got.ServiceConfig.BinaryAuthorizationPolicy != "default" {
		t.Errorf("binaryAuthorizationPolicy = %q", got.ServiceConfig.BinaryAuthorizationPolicy)
	}

	if got = patchGen2(t, svc, "fn", "eventTrigger", &cloudfunctions2.Function{}); got.EventTrigger != nil {
		t.Errorf("eventTrigger = %+v, want removed", got.EventTrigger)
	}

	if got.BuildConfig.Runtime != "nodejs22" || got.BuildConfig.Source.StorageSource == nil || got.CreateTime != before.CreateTime {
		t.Errorf("function = %+v, want the unmasked fields kept", got)
	}
}

// TestSDKGen2PatchMaskAllTraffic checks a false allTrafficOnLatestRevision, sent
// as a value and, as proto clients do, left out of the body.
func TestSDKGen2PatchMaskAllTraffic(t *testing.T) {
	svc := newGCPV2Service(t)
	createPatchTarget(t, svc)

	const mask = "serviceConfig.allTrafficOnLatestRevision"

	for _, body := range []*cloudfunctions2.ServiceConfig{
		{ForceSendFields: []string{"AllTrafficOnLatestRevision"}}, nil,
	} {
		if got := patchGen2(t, svc, "fn", mask, &cloudfunctions2.Function{ServiceConfig: body}); got.ServiceConfig.AllTrafficOnLatestRevision {
			t.Errorf("allTrafficOnLatestRevision = true after a patch to false (%+v)", body)
		}

		on := &cloudfunctions2.Function{ServiceConfig: &cloudfunctions2.ServiceConfig{AllTrafficOnLatestRevision: true}}
		if got := patchGen2(t, svc, "fn", mask, on); !got.ServiceConfig.AllTrafficOnLatestRevision {
			t.Error("allTrafficOnLatestRevision = false after a patch to true")
		}
	}
}

// TestSDKGen2PatchReplacesObjectAndUnion checks a mask that names a whole object
// or one member of a union, and the CPU derived from the memory size.
func TestSDKGen2PatchReplacesObjectAndUnion(t *testing.T) {
	svc := newGCPV2Service(t)
	before := createPatchTarget(t, svc)

	got := patchGen2(t, svc, "fn", "serviceConfig", &cloudfunctions2.Function{
		ServiceConfig: &cloudfunctions2.ServiceConfig{TimeoutSeconds: 30},
	})
	if sc := got.ServiceConfig; sc.TimeoutSeconds != 30 || sc.MaxInstanceCount != 0 || sc.AvailableMemory != "256M" ||
		sc.AvailableCpu != "0.1666" || sc.Uri != before.ServiceConfig.Uri || !sc.AllTrafficOnLatestRevision {
		t.Errorf("serviceConfig = %+v, want the defaults, timeout 30 and uri %q", sc, before.ServiceConfig.Uri)
	}

	got = patchGen2(t, svc, "fn", "buildConfig.onDeployUpdatePolicy,buildConfig.source.repoSource", &cloudfunctions2.Function{
		BuildConfig: &cloudfunctions2.BuildConfig{
			OnDeployUpdatePolicy: &cloudfunctions2.OnDeployUpdatePolicy{},
			Source:               &cloudfunctions2.Source{RepoSource: &cloudfunctions2.RepoSource{RepoName: "r"}},
		},
	})
	if bc := got.BuildConfig; bc.OnDeployUpdatePolicy == nil || bc.AutomaticUpdatePolicy != nil ||
		bc.Source.RepoSource == nil || bc.Source.StorageSource != nil {
		raw, _ := json.Marshal(bc)
		t.Errorf("buildConfig = %s, want one member of each union", raw)
	}
}

// TestSDKGen2PatchWithoutMask checks that a patch without a mask changes the
// fields it carries and clears nothing, and that a bad result is rejected.
func TestSDKGen2PatchWithoutMask(t *testing.T) {
	svc := newGCPV2Service(t)
	createPatchTarget(t, svc)

	got := patchGen2(t, svc, "fn", "", &cloudfunctions2.Function{
		Description: "d", ServiceConfig: &cloudfunctions2.ServiceConfig{MaxInstanceCount: 9},
	})
	if sc := got.ServiceConfig; got.Description != "d" || sc.MaxInstanceCount != 9 || sc.MinInstanceCount != 1 ||
		sc.EnvironmentVariables["X"] != "1" || got.EventTrigger == nil || got.BuildConfig.EntryPoint != "h" {
		t.Errorf("function = %+v, serviceConfig %+v", got, sc)
	}

	_, err := svc.Projects.Locations.Functions.Patch(runParent+"/functions/fn", &cloudfunctions2.Function{}).
		UpdateMask("eventTrigger.eventType").Do()
	wantAPIError(t, err, http.StatusBadRequest)

	if got := getGen2(t, svc, "fn"); got.EventTrigger.EventType == "" {
		t.Error("a rejected patch changed the function")
	}
}

// TestSDKGen1PatchWritesOnlyMaskedFields checks that a v1 patch writes the
// fields its updateMask names and no other, and that a named field the body
// leaves out goes back to its default.
func TestSDKGen1PatchWritesOnlyMaskedFields(t *testing.T) {
	v1, _ := newBothGenerations(t)
	fns := v1.Projects.Locations.Functions
	name := runParent + "/functions/masked"

	createGen1(t, v1, "masked", &cloudfunctions.CloudFunction{
		HttpsTrigger: &cloudfunctions.HttpsTrigger{}, AvailableMemoryMb: 512, Timeout: "90s",
		ServiceAccountEmail: "own@x.iam.gserviceaccount.com", IngressSettings: "ALLOW_INTERNAL_ONLY",
		DockerRegistry: "CONTAINER_REGISTRY",
		Labels:         map[string]string{"a": "b"}, EnvironmentVariables: map[string]string{"X": "1"},
		SourceRepository: &cloudfunctions.SourceRepository{Url: "https://source.developers.google.com/projects/p/repos/r"},
	})

	patch := func(mask string, body *cloudfunctions.CloudFunction) *cloudfunctions.CloudFunction {
		t.Helper()

		if _, err := fns.Patch(name, body).UpdateMask(mask).Do(); err != nil {
			t.Fatalf("patch %s: %v", mask, err)
		}

		got, err := fns.Get(name).Do()
		if err != nil {
			t.Fatalf("get: %v", err)
		}

		return got
	}

	got := patch("description", &cloudfunctions.CloudFunction{
		Description: "new", Runtime: "python312", EntryPoint: "other", AvailableMemoryMb: 1024, Timeout: "10s",
		ServiceAccountEmail: "other@x.iam.gserviceaccount.com", IngressSettings: "ALLOW_ALL", DockerRegistry: "ARTIFACT_REGISTRY",
		Labels: map[string]string{"z": "z"}, EnvironmentVariables: map[string]string{"Z": "2"},
		SourceArchiveUrl: "gs://none/none.zip",
	})
	if got.Description != "new" || got.Runtime != "nodejs22" || got.EntryPoint != "h" || got.AvailableMemoryMb != 512 ||
		got.Timeout != "90s" || got.ServiceAccountEmail != "own@x.iam.gserviceaccount.com" ||
		got.IngressSettings != "ALLOW_INTERNAL_ONLY" || got.DockerRegistry != "CONTAINER_REGISTRY" ||
		got.Labels["a"] != "b" || got.EnvironmentVariables["X"] != "1" || got.SourceArchiveUrl != "" ||
		got.SourceRepository == nil {
		t.Errorf("after a patch of description = %+v", got)
	}

	got = patch("runtime,entryPoint,available_memory_mb,labels", &cloudfunctions.CloudFunction{
		Runtime: "python312", EntryPoint: "g", AvailableMemoryMb: 1024, Labels: map[string]string{"z": "z"},
	})
	if got.Runtime != "python312" || got.EntryPoint != "g" || got.AvailableMemoryMb != 1024 ||
		len(got.Labels) != 1 || got.Labels["z"] != "z" || got.Timeout != "90s" {
		t.Errorf("after a patch with values = %+v", got)
	}

	got = patch("labels,environmentVariables,availableMemoryMb,timeout,entryPoint,"+
		"serviceAccountEmail,ingressSettings,dockerRegistry", &cloudfunctions.CloudFunction{})
	if len(got.Labels) != 0 || len(got.EnvironmentVariables) != 0 || got.AvailableMemoryMb != 256 || got.Timeout != "60s" ||
		got.EntryPoint != "masked" || got.ServiceAccountEmail != "demo@appspot.gserviceaccount.com" ||
		got.IngressSettings != "ALLOW_ALL" || got.DockerRegistry != "ARTIFACT_REGISTRY" ||
		got.Description != "new" || got.Runtime != "python312" {
		t.Errorf("after a patch that clears = %+v", got)
	}

	_, err := fns.Patch(name, &cloudfunctions.CloudFunction{}).UpdateMask("runtime").Do()
	wantAPIError(t, err, http.StatusBadRequest)
}

// TestGen1PatchReplacesSource checks that a masked source is deployed and takes
// the place of the previous one, since a function has a single source.
func TestGen1PatchReplacesSource(t *testing.T) {
	ts, eng, cloud := newArchiveServer(t)
	ctx := context.Background()

	if err := cloud.GCS.CreateBucket(ctx, "src"); err != nil {
		t.Fatal(err)
	}

	for _, object := range []string{"a.zip", "b.zip"} {
		if err := cloud.GCS.PutObject(ctx, "src", object, []byte(object), "application/zip", nil); err != nil {
			t.Fatal(err)
		}
	}

	uploadURL := genUploadURL(t, ts)
	if code := put(t, uploadURL, []byte("uploaded")); code != http.StatusOK {
		t.Fatalf("PUT %s = %d", uploadURL, code)
	}

	if code := createFn(t, ts, "src-fn", "hello", uploadURL); code != http.StatusOK {
		t.Fatalf("create = %d", code)
	}

	url := ts.URL + functionsPath + "/src-fn?updateMask="
	if code, reply := send(t, http.MethodPatch, url+"description", `{"sourceArchiveUrl":"gs://src/a.zip"}`); code != http.StatusOK {
		t.Fatalf("patch = %d %s", code, reply)
	}

	if got := string(eng.deployed[functionName("src-fn")]); got != "uploaded" {
		t.Errorf("deployed after a patch of description = %q", got)
	}

	if code, reply := send(t, http.MethodPatch, url+"sourceArchiveUrl", `{"sourceArchiveUrl":"gs://src/b.zip"}`); code != http.StatusOK {
		t.Fatalf("patch = %d %s", code, reply)
	}

	if got := string(eng.deployed[functionName("src-fn")]); got != "b.zip" {
		t.Errorf("deployed after a patch of the source = %q", got)
	}

	var fn struct{ SourceArchiveURL, SourceUploadURL string }

	getJSON(t, ts.URL+functionsPath+"/src-fn", &fn)

	if fn.SourceArchiveURL != "gs://src/b.zip" || fn.SourceUploadURL != "" {
		t.Errorf("source = %+v", fn)
	}
}
