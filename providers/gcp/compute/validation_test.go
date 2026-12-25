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
		"ct5lp-hightpu-4t", "ct4p-hightpu-4t", "ct6e-standard-4t", "x4-480-6t-metal", "x4-960-16t-metal",
		"a4x-maxgpu-4g-metal", "a3-ultragpu-8g", "z3-highmem-14-standardlssd", "c4d-standard-384-metal", "n4-highcpu-2", "custom-4-8192", "n2-custom-4-8192-ext", "e2-custom-micro-1024",
	} {
		if !KnownMachineType(name) {
			t.Errorf("%s rejected", name)
		}
	}

	for _, name := range []string{"", "nope-99", "n9-standard-1", "n1-standard", "t2.micro", "c2-standard-5", "a2-highgpu-3g",
		"n2-custom-4", "n2-custom-99999999999999999999-1024", "n2-standard-*",
		"custom-0-1024", "n2-custom-4-0", "e2-custom-micro-0",
	} {
		if KnownMachineType(name) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestPredefinedMachineTypes(t *testing.T) {
	all := PredefinedMachineTypes()

	for i := range all {
		if i > 0 && all[i-1].Name >= all[i].Name {
			t.Errorf("%s listed after %s", all[i].Name, all[i-1].Name)
		}

		if got, ok := LookupMachineType(all[i].Name); !ok || got != all[i] {
			t.Errorf("LookupMachineType(%s) = %+v, %v, want %+v", all[i].Name, got, ok, all[i])
		}
	}
}

func TestLookupMachineType(t *testing.T) {
	for _, want := range []MachineType{
		{"e2-medium", "Efficient Instance, 2 vCPUs (shared), 4 GB RAM", 2, 4096},
		{"f1-micro", "1 vCPU (shared), 0.6 GB RAM", 1, 614},
		{"n1-standard-1", "1 vCPU, 3.75 GB RAM", 1, 3840},
		{"c4d-standard-384-lssd-metal", "384 vCPUs, 1536 GB RAM", 384, 1572864},
		{"m1-megamem-96", "96 vCPUs, 1433.6 GB RAM", 96, 1468006},
		{"c4n-standard-192-lssd", "192 vCPUs, 720 GB RAM", 192, 737280},
		{"c4n-highmem-192-lssd", "192 vCPUs, 1488 GB RAM", 192, 1523712},
		{"ct4p-hightpu-4t", "240 vCPUs", 240, 0},
		{"n2-custom-4-8192-ext", "Custom (4 vCPUs, 8192 MiB)", 4, 8192},
		{"e2-custom-micro-1024", "Custom (2 vCPUs, 1024 MiB)", 2, 1024},
	} {
		if got, ok := LookupMachineType(want.Name); !ok || got != want {
			t.Errorf("LookupMachineType(%s) = %+v, %v, want %+v", want.Name, got, ok, want)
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
