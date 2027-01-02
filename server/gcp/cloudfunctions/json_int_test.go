package cloudfunctions_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	v1Functions = "/v1/projects/demo/locations/us-central1/functions"
	v2Functions = "/v2/projects/demo/locations/us-central1/functions"
)

func send(t *testing.T, method, url, body string) (status int, reply string) {
	t.Helper()

	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(raw)
}

// TestIntegersAcceptNumbersAndStrings covers the protobuf JSON mapping: an
// integer may be sent as a number or a string. An int64 is returned as a string
// and an int32 as a number.
func TestIntegersAcceptNumbersAndStrings(t *testing.T) {
	ts, _, cloud := newUploadCloud(t)
	// Without Cloud Storage the named object and generation are not read.
	cloud.CloudFunctions.SetObjects(nil)

	for id, value := range map[string]string{"num": `123`, "str": `"123"`, "exp": `1.23e2`, "expstr": `"123.0"`} {
		code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId="+id,
			`{"buildConfig":{"runtime":"nodejs22","entryPoint":"h","source":{"storageSource":{"bucket":"sources","object":"o",`+
				`"generation":`+value+`}}},"serviceConfig":{"timeoutSeconds":`+value+`,"maxInstanceCount":`+value+`}}`)
		if code != http.StatusOK {
			t.Errorf("v2 create with %s = %d %s", value, code, body)
			continue
		}

		var got struct {
			BuildConfig struct {
				Source struct {
					StorageSource struct {
						Generation json.RawMessage `json:"generation"`
					} `json:"storageSource"`
				} `json:"source"`
			} `json:"buildConfig"`
			ServiceConfig struct {
				TimeoutSeconds   json.RawMessage `json:"timeoutSeconds"`
				MaxInstanceCount json.RawMessage `json:"maxInstanceCount"`
			} `json:"serviceConfig"`
		}

		getJSON(t, ts.URL+v2Functions+"/"+id, &got)

		if g := string(got.BuildConfig.Source.StorageSource.Generation); g != `"123"` {
			t.Errorf("%s: generation = %s, want \"123\"", value, g)
		}

		if sc := got.ServiceConfig; string(sc.TimeoutSeconds) != "123" || string(sc.MaxInstanceCount) != "123" {
			t.Errorf("%s: timeoutSeconds %s maxInstanceCount %s, want 123", value, sc.TimeoutSeconds, sc.MaxInstanceCount)
		}
	}

	fn := `{"name":"projects/demo/locations/us-central1/functions/v1fn","runtime":"nodejs22","entryPoint":"h","httpsTrigger":{},`
	if code, body := send(t, http.MethodPost, ts.URL+v1Functions, fn+`"availableMemoryMb":"512","maxInstances":"4",`+
		`"sourceRepository":{"url":"https://source.developers.google.com/projects/p/repos/r"}}`); code != http.StatusOK {
		t.Fatalf("v1 create = %d %s", code, body)
	}

	if code, body := send(t, http.MethodPatch, ts.URL+v1Functions+"/v1fn?updateMask=minInstances", `{"minInstances":"2"}`); code != http.StatusOK {
		t.Fatalf("v1 patch = %d %s", code, body)
	}

	var got struct{ AvailableMemoryMb, MaxInstances, MinInstances int }

	getJSON(t, ts.URL+v1Functions+"/v1fn", &got)

	if got.AvailableMemoryMb != 512 || got.MaxInstances != 4 || got.MinInstances != 2 {
		t.Errorf("v1 function = %+v", got)
	}
}

// TestIntegersRejectOtherValues checks that a value that is no integer of the
// field's size is a 400 that names the field.
func TestIntegersRejectOtherValues(t *testing.T) {
	ts, _ := newUploadServer(t)

	for _, value := range []string{`"abc"`, `""`, `"null"`, `1.5`, `"1.5"`, `2147483648`, `"2147483648"`, `true`, `{}`} {
		code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=bad",
			`{"buildConfig":{"runtime":"nodejs22"},"serviceConfig":{"timeoutSeconds":`+value+`}}`)
		if code != http.StatusBadRequest || !strings.Contains(body, "INVALID_ARGUMENT") ||
			!strings.Contains(body, "serviceConfig.timeoutSeconds") {
			t.Errorf("timeoutSeconds %s = %d %s", value, code, body)
		}
	}

	code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=bad",
		`{"buildConfig":{"runtime":"nodejs22","source":{"storageSource":{"generation":"9223372036854775808"}}}}`)
	if code != http.StatusBadRequest {
		t.Errorf("generation above int64 = %d %s", code, body)
	}
}

// TestIntegersKeepEveryDigit: a decimal form is not rounded through a float64.
func TestIntegersKeepEveryDigit(t *testing.T) {
	ts, _, cloud := newUploadCloud(t)
	cloud.CloudFunctions.SetObjects(nil)

	build := func(generation string) string {
		return `{"buildConfig":{"runtime":"nodejs22","source":{"storageSource":{"bucket":"b","object":"o","generation":` +
			generation + `}}}}`
	}

	code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=big", build(`"9007199254740993.0"`))
	if code != http.StatusOK {
		t.Fatalf("create = %d %s", code, body)
	}

	if _, got := send(t, http.MethodGet, ts.URL+v2Functions+"/big", ""); !strings.Contains(got, `"9007199254740993"`) {
		t.Errorf("generation was rounded: %s", got)
	}

	for _, value := range []string{`"-9223372036854775809"`, `"9223372036854775807.5"`} {
		if code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=out", build(value)); code != http.StatusBadRequest {
			t.Errorf("generation %s = %d %s", value, code, body)
		}
	}
}

// TestOversizedIntegerRefused: a number longer than any 64-bit integer is
// refused before it is parsed, though its value is integral.
func TestOversizedIntegerRefused(t *testing.T) {
	ts, _, _ := newUploadCloud(t)
	value := `"1.` + strings.Repeat("0", 100) + `"`

	code, body := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=big",
		`{"buildConfig":{"runtime":"nodejs22"},"serviceConfig":{"timeoutSeconds":`+value+`}}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "INVALID_ARGUMENT") ||
		!strings.Contains(body, "timeout_seconds") && !strings.Contains(body, "timeoutSeconds") {
		t.Errorf("create = %d %s", code, body)
	}
}
