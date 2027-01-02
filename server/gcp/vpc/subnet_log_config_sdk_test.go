package vpc_test

import (
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/proto"
)

const flowLogSubnets = "regions/" + testRegion + "/subnetworks"

// TestSDKSubnetFlowLogs (GCP-104): the flow log settings of a subnetwork read
// back after an insert, and a patch merges into them.
func TestSDKSubnetFlowLogs(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := t.Context()
	subs := newSubClient(t, ts.URL, ts.Client())

	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	get := func() *computepb.Subnetwork {
		t.Helper()

		s, err := subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: "s1"})
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		return s
	}

	check := func(what string, enabled bool, want *computepb.SubnetworkLogConfig) {
		t.Helper()

		if got := get(); got.GetEnableFlowLogs() != enabled || !proto.Equal(got.GetLogConfig(), want) {
			t.Fatalf("%s: enableFlowLogs %v logConfig %v, want %v %v", what, got.GetEnableFlowLogs(), got.GetLogConfig(), enabled, want)
		}
	}

	op, err := subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: testRegion,
		SubnetworkResource: &computepb.Subnetwork{
			Name: ptrStr("s1"), Network: ptrStr("global/networks/n1"), IpCidrRange: ptrStr("10.21.0.0/24"),
			EnableFlowLogs: ptrBool(true),
			LogConfig: &computepb.SubnetworkLogConfig{
				Enable: ptrBool(true), AggregationInterval: ptrStr("INTERVAL_10_MIN"), FlowSampling: proto.Float32(0.25),
				Metadata: ptrStr("CUSTOM_METADATA"), MetadataFields: []string{"src_instance"}, FilterExpr: ptrStr("true"),
			},
		}})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("insert wait: %v", err)
	}

	want := &computepb.SubnetworkLogConfig{
		Enable: ptrBool(true), AggregationInterval: ptrStr("INTERVAL_10_MIN"), FlowSampling: proto.Float32(0.25),
		Metadata: ptrStr("CUSTOM_METADATA"), MetadataFields: []string{"src_instance"}, FilterExpr: ptrStr("true"),
	}
	check("insert", true, want)

	patch := func(s *computepb.Subnetwork) {
		t.Helper()

		s.Fingerprint = ptrStr(get().GetFingerprint())

		op, err := subs.Patch(ctx, &computepb.PatchSubnetworkRequest{
			Project: testProject, Region: testRegion, Subnetwork: "s1", SubnetworkResource: s})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}

		if err := op.Wait(ctx); err != nil {
			t.Fatalf("patch wait: %v", err)
		}
	}

	patch(&computepb.Subnetwork{Description: ptrStr("unrelated")})
	check("patch without logConfig", true, want)

	patch(&computepb.Subnetwork{LogConfig: &computepb.SubnetworkLogConfig{FlowSampling: proto.Float32(1)}})

	want.FlowSampling = proto.Float32(1)
	check("patch one setting", true, want)

	patch(&computepb.Subnetwork{LogConfig: &computepb.SubnetworkLogConfig{Enable: ptrBool(false)}})

	want.Enable = ptrBool(false)
	check("disable", false, want)

	patch(&computepb.Subnetwork{EnableFlowLogs: ptrBool(true)})

	want.Enable = ptrBool(true)
	check("enable with enableFlowLogs", true, want)

	patch(&computepb.Subnetwork{LogConfig: &computepb.SubnetworkLogConfig{Metadata: ptrStr("INCLUDE_ALL_METADATA")}})

	want.Metadata, want.MetadataFields = ptrStr("INCLUDE_ALL_METADATA"), nil
	check("leave CUSTOM_METADATA", true, want)
}

// TestSubnetFlowLogDefaults (GCP-104): the settings the API documents a default
// for read back once logging is on, a null goes back to them, and a subnetwork
// that never set the switch has neither field.
func TestSubnetFlowLogDefaults(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	insert := func(name, third, fields string) map[string]any {
		t.Helper()

		st, b := rawCall(t, ts, "POST", flowLogSubnets,
			`{"name":"`+name+`","network":"global/networks/n1","ipCidrRange":"10.8.`+third+`.0/24"`+fields+`}`)
		wantCode(t, "insert "+name, st, 200, b)

		_, got := rawCall(t, ts, "GET", flowLogSubnets+"/"+name, "")

		return got
	}

	wantDefaults := func(what string, got map[string]any) {
		t.Helper()

		cfg, _ := got["logConfig"].(map[string]any)
		if got["enableFlowLogs"] != true || cfg["enable"] != true || cfg["aggregationInterval"] != "INTERVAL_5_SEC" ||
			cfg["flowSampling"] != 0.5 || cfg["metadata"] != "EXCLUDE_ALL_METADATA" {
			t.Errorf("%s: enableFlowLogs %v logConfig %v, want the documented defaults", what, got["enableFlowLogs"], cfg)
		}
	}

	wantDefaults("logConfig.enable", insert("a", "0", `,"logConfig":{"enable":true}`))
	wantDefaults("enableFlowLogs", insert("b", "1", `,"enableFlowLogs":true`))

	got := insert("zero", "2", `,"logConfig":{"enable":true,"flowSampling":0,"aggregationInterval":"INTERVAL_15_MIN"}`)

	cfg, _ := got["logConfig"].(map[string]any)
	if cfg["flowSampling"] != float64(0) {
		t.Errorf("flowSampling = %v, want the explicit 0", cfg["flowSampling"])
	}

	fingerprint, _ := got["fingerprint"].(string)
	st, b = rawCall(t, ts, "PATCH", flowLogSubnets+"/zero",
		`{"fingerprint":"`+fingerprint+`","logConfig":{"flowSampling":null,"aggregationInterval":null}}`)
	wantCode(t, "patch nulls", st, 200, b)

	_, got = rawCall(t, ts, "GET", flowLogSubnets+"/zero", "")
	wantDefaults("null settings", got)

	fingerprint, _ = got["fingerprint"].(string)
	st, b = rawCall(t, ts, "PATCH", flowLogSubnets+"/zero", `{"fingerprint":"`+fingerprint+`","logConfig":null}`)
	wantCode(t, "patch null logConfig", st, 200, b)

	_, cleared := rawCall(t, ts, "GET", flowLogSubnets+"/zero", "")

	for name, s := range map[string]map[string]any{"never set": insert("plain", "3", ""), "cleared": cleared} {
		for _, field := range []string{"enableFlowLogs", "logConfig"} {
			if v, ok := s[field]; ok {
				t.Errorf("%s: %s = %v, want it absent", name, field, v)
			}
		}
	}

	off := insert("off", "4", `,"logConfig":{"enable":false}`)
	if cfg, _ := off["logConfig"].(map[string]any); off["enableFlowLogs"] != false || len(cfg) != 1 || cfg["enable"] != false {
		t.Errorf("explicitly off: enableFlowLogs %v logConfig %v, want both false", off["enableFlowLogs"], cfg)
	}
}

// TestSubnetFlowLogValidation (GCP-104): insert and patch reject flow log
// settings outside the documented values and leave the subnetwork unchanged.
func TestSubnetFlowLogValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	insert := func(name, cidr, fields string) (int, map[string]any) {
		return rawCall(t, ts, "POST", flowLogSubnets,
			`{"name":"`+name+`","network":"global/networks/n1","ipCidrRange":"`+cidr+`"`+fields+`}`)
	}

	st, b = insert("s1", "10.8.0.0/24", "")
	wantCode(t, "seed subnetwork", st, 200, b)

	_, got := rawCall(t, ts, "GET", flowLogSubnets+"/s1", "")
	fingerprint, _ := got["fingerprint"].(string)

	for _, c := range []struct{ config, want string }{
		{`"aggregationInterval":"INTERVAL_2_MIN"`, "'resource.logConfig.aggregationInterval': 'INTERVAL_2_MIN'"},
		{`"flowSampling":1.5`, "'resource.logConfig.flowSampling': '1.5'"},
		{`"flowSampling":-0.1`, "'resource.logConfig.flowSampling': '-0.1'"},
		{`"metadata":"SOME"`, "'resource.logConfig.metadata': 'SOME'"},
		{`"metadataFields":["src_instance"]`, "'resource.logConfig.metadataFields': 'src_instance'"},
		{`"flowSampling":"half"`, "flowSampling"},
	} {
		config := `"logConfig":{"enable":true,` + c.config + `}`

		st, b = insert("bad", "10.8.1.0/24", ","+config)
		if st != 400 || !strings.Contains(errMessage(b), c.want) {
			t.Errorf("insert %s: status %d message %q, want 400 with %s", c.config, st, errMessage(b), c.want)
		}

		st, b = rawCall(t, ts, "PATCH", flowLogSubnets+"/s1", `{"fingerprint":"`+fingerprint+`",`+config+`}`)
		if st != 400 || !strings.Contains(errMessage(b), c.want) {
			t.Errorf("patch %s: status %d message %q, want 400 with %s", c.config, st, errMessage(b), c.want)
		}
	}

	const proxy = `,"purpose":"REGIONAL_MANAGED_PROXY","role":"ACTIVE"`

	for _, fields := range []string{`,"enableFlowLogs":true`, `,"logConfig":{"enable":true}`} {
		st, b = insert("bad", "10.8.1.0/24", proxy+fields)
		if st != 400 || !strings.Contains(errMessage(b), "'resource.logConfig.enable': 'true'") {
			t.Errorf("proxy-only %s: status %d message %q, want 400", fields, st, errMessage(b))
		}
	}

	st, b = insert("proxy", "10.8.1.0/24", proxy+`,"logConfig":{"enable":false}`)
	wantCode(t, "proxy-only with logging off", st, 200, b)

	if _, got = rawCall(t, ts, "GET", flowLogSubnets+"/s1", ""); got["fingerprint"] != fingerprint {
		t.Error("a rejected patch changed the subnetwork")
	}
}
