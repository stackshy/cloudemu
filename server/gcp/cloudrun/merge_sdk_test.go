package cloudrun_test

import "testing"

// TestSDKKnativeReplaceReadsLocationLabel replaces, on a host without a region,
// the service of the location the manifest is labeled with.
func TestSDKKnativeReplaceReadsLocationLabel(t *testing.T) {
	_, url := newRunWithURL(t)
	global := v1Client(t, url).Namespaces

	const (
		ns  = "namespaces/" + project
		svc = ns + "/services/kn"
	)

	for _, region := range []string{"us-central1", "europe-west1"} {
		if _, err := regionalV1Client(t, url, region).Services.Create(ns, knSpec("img:v1")).Do(); err != nil {
			t.Fatal(err)
		}
	}

	spec := knSpec("img:v2")
	spec.Metadata.Labels = map[string]string{"cloud.googleapis.com/location": "europe-west1"}

	if _, err := global.Services.ReplaceService(svc, spec).Do(); err != nil {
		t.Fatal(err)
	}

	for region, want := range map[string]string{"us-central1": "img:v1", "europe-west1": "img:v2"} {
		got, err := regionalV1Client(t, url, region).Services.Get(svc).Do()
		if err != nil || got.Spec.Template.Spec.Containers[0].Image != want {
			t.Errorf("%s = %+v, %v, want image %s", region, got, err, want)
		}
	}
}
