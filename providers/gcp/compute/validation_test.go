package compute

import (
	"fmt"
	"strings"
	"testing"
)

func TestKnownMachineType(t *testing.T) {
	for _, name := range []string{
		"f1-micro", "e2-medium", "n1-standard-1", "n2-highmem-8", "c3-standard-4-lssd", "a2-highgpu-1g",
		"m1-ultramem-40",
		"ct5lp-hightpu-4t", "ct4p-hightpu-4t", "ct6e-standard-4t", "x4-480-6t-metal", "x4-megamem-960-metal",
		"a4x-maxgpu-4g-metal", "a3-ultragpu-8g", "z3-highmem-14-standardlssd", "c4d-standard-384-metal", "n4-highcpu-2", "custom-4-8192", "n2-custom-4-8192-ext", "e2-custom-micro-1024",
	} {
		if !KnownMachineType(name) {
			t.Errorf("%s rejected", name)
		}
	}

	for _, name := range []string{"", "nope-99", "n9-standard-1", "n1-standard", "t2.micro"} {
		if KnownMachineType(name) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidateNamesAndPlatforms(t *testing.T) {
	for _, p := range cpuPlatforms() {
		assertNil(t, ValidateMinCPUPlatform(p))
	}

	assertNil(t, ValidateResourceName("a-1"))
	assertNil(t, ValidateHostname("a.example.com"))

	for _, err := range []error{
		ValidateResourceName("Bad_Name"), ValidateResourceName("a-"), ValidateHostname("single"),
		ValidateMinCPUPlatform("Intel Pentium"),
	} {
		if err == nil {
			t.Error("invalid value accepted")
		}
	}
}

func TestValidateLabels(t *testing.T) {
	long := strings.Repeat("é", 63)

	assertNil(t, ValidateLabels("labels", nil))
	assertNil(t, ValidateLabels("labels", map[string]string{"a": "", "env-1_b": "1-_", "日本": "語", long: long}))

	full := map[string]string{}
	for i := range MaxLabels {
		full[fmt.Sprintf("k%d", i)] = "v"
	}

	assertNil(t, ValidateLabels("labels", full))

	full["one-more"] = "v"

	for _, bad := range []map[string]string{
		full, {"": "v"}, {"Env": "v"}, {"1a": "v"}, {"-a": "v"}, {"a.b": "v"}, {long + "a": "v"},
		{"a": "V"}, {"a": "b c"}, {"a": long + "a"}, {"a\n": "v"}, {"a": "v\n"},
	} {
		if ValidateLabels("labels", bad) == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func assertNil(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}
