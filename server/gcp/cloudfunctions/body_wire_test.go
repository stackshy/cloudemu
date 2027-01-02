package cloudfunctions_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// deployBody is a create request for one API version, with extra fields added to
// its function.
func deployBody(version, extra string) string {
	if version == "v1" {
		return `{"runtime":"nodejs22","entryPoint":"h","httpsTrigger":{},` +
			`"sourceRepository":{"url":"https://source.developers.google.com/projects/p/repos/r"}` + extra + `}`
	}

	return `{"buildConfig":{"runtime":"nodejs22","entryPoint":"h","source":{"repoSource":{"repoName":"r"}}}` + extra + `}`
}

// wantRefusal checks that a reply is a 400 INVALID_ARGUMENT with this message.
func wantRefusal(t *testing.T, code int, reply, message string) {
	t.Helper()

	var out struct {
		Error struct{ Status, Message string }
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		t.Fatalf("decode %q: %v", reply, err)
	}

	if code != http.StatusBadRequest || out.Error.Status != "INVALID_ARGUMENT" || out.Error.Message != message {
		t.Errorf("reply = %d %s\nwant 400 INVALID_ARGUMENT %s", code, reply, message)
	}
}

// TestInvalidBodyFieldsAreRejected covers the protobuf JSON rules for the fields
// of a create and a patch: an unknown name and a string that names no value of
// the enum are errors, and neither request changes anything.
func TestInvalidBodyFieldsAreRejected(t *testing.T) {
	const (
		v1Enum = "(type.googleapis.com/google.cloud.functions.v1."
		v2Enum = "(type.googleapis.com/google.cloud.functions.v2."
	)

	unknown := func(name, at string) string {
		return `Invalid JSON payload received. Unknown name "` + name + `" at '` + at + `': Cannot find field.`
	}

	ts, _ := newUploadServer(t)
	urls := map[string]string{"v1": ts.URL + v1Functions, "v2": ts.URL + v2Functions}

	for version, url := range urls {
		if code, reply := send(t, http.MethodPost, url+"?functionId=kept"+version, deployBody(version, "")); code != http.StatusOK {
			t.Fatalf("%s create = %d %s", version, code, reply)
		}
	}

	for _, tc := range []struct{ version, extra, want string }{
		{"v1", `"availableMemroyMb":512`, unknown("availableMemroyMb", "function")},
		{"v1", `"serviceaccountemail":"x"`, unknown("serviceaccountemail", "function")},
		{"v1", `"eventTrigger":{"failurePolicy":{"retry":{"max":1}}}`, unknown("max", "function.event_trigger.failure_policy.retry")},
		{"v1", `"secretVolumes":[{},{"versions":[{"pth":"x"}]}]`, unknown("pth", "function.secret_volumes[1].versions[0]")},
		{"v2", `"bogusField":1,"anotherOne":2`, unknown("anotherOne", "function") + "\n" + unknown("bogusField", "function")},
		{"v2", `"serviceConfig":{"timeout":1}`, unknown("timeout", "function.service_config")},
		{"v1", `"ingressSettings":"BOGUS"`,
			`Invalid value at 'function.ingress_settings' ` + v1Enum + `CloudFunction.IngressSettings), "BOGUS"`},
		{"v1", `"ingressSettings":"allow_all"`,
			`Invalid value at 'function.ingress_settings' ` + v1Enum + `CloudFunction.IngressSettings), "allow_all"`},
		{"v1", `"vpc_connector_egress_settings":"BOGUS"`,
			`Invalid value at 'function.vpc_connector_egress_settings' ` + v1Enum + `CloudFunction.VpcConnectorEgressSettings), "BOGUS"`},
		{"v1", `"dockerRegistry":"BOGUS"`, `Invalid value at 'function.docker_registry' ` + v1Enum + `CloudFunction.DockerRegistry), "BOGUS"`},
		{"v1", `"httpsTrigger":{"securityLevel":"BOGUS"}`,
			`Invalid value at 'function.https_trigger.security_level' ` + v1Enum + `HttpsTrigger.SecurityLevel), "BOGUS"`},
		{"v2", `"serviceConfig":{"ingressSettings":"BOGUS"}`,
			`Invalid value at 'function.service_config.ingress_settings' ` + v2Enum + `ServiceConfig.IngressSettings), "BOGUS"`},
		{"v2", `"serviceConfig":{"directVpcEgress":"BOGUS"}`,
			`Invalid value at 'function.service_config.direct_vpc_egress' ` + v2Enum + `ServiceConfig.DirectVpcEgress), "BOGUS"`},
		{"v2", `"eventTrigger":{"retryPolicy":"BOGUS"}`,
			`Invalid value at 'function.event_trigger.retry_policy' ` + v2Enum + `EventTrigger.RetryPolicy), "BOGUS"`},
	} {
		t.Run(tc.version+" "+tc.extra, func(t *testing.T) {
			url := urls[tc.version]

			code, reply := send(t, http.MethodPost, url+"?functionId=refused", deployBody(tc.version, ","+tc.extra))
			wantRefusal(t, code, reply, tc.want)

			if code, reply = send(t, http.MethodGet, url+"/refused", ""); code != http.StatusNotFound {
				t.Errorf("get after the refused create = %d %s", code, reply)
			}

			kept := url + "/kept" + tc.version
			_, before := send(t, http.MethodGet, kept, "")

			// The mask leaves the wrong field out: it is a parse error all the same.
			code, reply = send(t, http.MethodPatch, kept+"?updateMask=description", `{"description":"new",`+tc.extra+`}`)
			wantRefusal(t, code, reply, tc.want)

			if _, after := send(t, http.MethodGet, kept, ""); after != before {
				t.Errorf("a refused patch changed the function: %s", after)
			}
		})
	}

	code, reply := send(t, http.MethodPost, ts.URL+v1Functions+"/keptv1:call", `{"dta":"x"}`)
	wantRefusal(t, code, reply, `Invalid JSON payload received. Unknown name "dta": Cannot find field.`)
}

// TestDocumentedBodyFieldsAreAccepted covers forms the strict decoder must keep
// taking: proto field names, null, map keys of any form, output-only fields and
// documented fields the emulator does not store.
func TestDocumentedBodyFieldsAreAccepted(t *testing.T) {
	ts, _ := newUploadServer(t)

	for id, extra := range map[string]string{
		"names": `,"available_memory_mb":512,"ingress_settings":"ALLOW_INTERNAL_ONLY","environment_variables":{"snake_key":"a","camelKey":"b"}`,
		"nulls": `,"ingressSettings":null,"labels":null,"eventTrigger":null,"timeout":null`,
		"other": `,"status":"ACTIVE","updateTime":"2026-01-02T03:04:05Z","buildEnvironmentVariables":{"A":"b"},` +
			`"secretEnvironmentVariables":[{"key":"K","projectId":"p","secret":"s","version":"1"}],"automaticUpdatePolicy":{}`,
	} {
		if code, reply := send(t, http.MethodPost, ts.URL+v1Functions+"?functionId="+id, deployBody("v1", extra)); code != http.StatusOK {
			t.Errorf("v1 create %s = %d %s", id, code, reply)
		}
	}

	var fn struct {
		AvailableMemoryMb    int
		IngressSettings      string
		EnvironmentVariables map[string]string
	}

	getJSON(t, ts.URL+v1Functions+"/names", &fn)

	if fn.AvailableMemoryMb != 512 || fn.IngressSettings != "ALLOW_INTERNAL_ONLY" ||
		fn.EnvironmentVariables["snake_key"] != "a" || fn.EnvironmentVariables["camelKey"] != "b" {
		t.Errorf("function sent with proto names = %+v", fn)
	}

	if code, reply := send(t, http.MethodPost, ts.URL+v2Functions+"?functionId=v2fn", deployBody("v2",
		`,"service_config":{"directVpcEgress":"VPC_EGRESS_ALL_TRAFFIC","max_instance_count":3},"state":"ACTIVE","satisfiesPzs":true`)); code !=
		http.StatusOK {
		t.Errorf("v2 create = %d %s", code, reply)
	}
}

// TestFieldSentUnderBothNames: neither value can be chosen.
func TestFieldSentUnderBothNames(t *testing.T) {
	ts, _ := newUploadServer(t)

	code, reply := send(t, http.MethodPost, ts.URL+v1Functions+"?functionId=twice",
		deployBody("v1", `,"max_instances":5,"maxInstances":2`))
	wantRefusal(t, code, reply,
		`Invalid JSON payload received. Field "max_instances" at 'function' is already set as "maxInstances".`)
}
