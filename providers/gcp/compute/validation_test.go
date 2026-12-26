package compute

import (
	"fmt"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
		"n2-standard-0", "n2-standard-2251799813685248", "custom-4",
		"n2-custom-4", "n2-custom-99999999999999999999-1024", "n2-custom-4-2251799813685248", "n2-custom-2147483648-1024", "n2-standard-*",
		"custom-0-1024", "n2-custom-4-0", "e2-custom-micro-0",
	} {
		if KnownMachineType(name) {
			t.Errorf("%s accepted", name)
		}
	}
}

// TestCustomMachineTypeLimits covers both sides of each limit in Google's custom
// machine type table.
func TestCustomMachineTypeLimits(t *testing.T) {
	for _, name := range []string{
		"n4-custom-80-655360", "n4-custom-2-4096", "n4d-custom-96-49152", "n4a-custom-3-6144", "n4a-custom-64-524288",
		"n2-custom-32-16384", "n2-custom-36-18432", "n2-custom-48-317440", "n2-custom-48-720896-ext",
		"n2d-custom-48-24576", "n2d-custom-2-65536-ext", "custom-1-1024", "custom-1-6656", "custom-10-9216",
		"custom-96-638976", "custom-2-638976-ext", "n1-custom-2-4096", "e2-custom-32-16384", "e2-custom-2-1280",
		"e2-custom-micro-2048", "e2-custom-small-2304", "e2-custom-small-4096", "e2-custom-medium-8192",
		"g2-custom-4-19456", "g2-custom-16-55296", "g2-custom-96-442368",
	} {
		if mt, ok := LookupMachineType(name); !ok || mt.GuestCPUs <= 0 || mt.MemoryMb <= 0 {
			t.Errorf("LookupMachineType(%s) = %+v, %v, want it known", name, mt, ok)
		}

		if problem := CustomMachineTypeProblem(name); problem != "" {
			t.Errorf("CustomMachineTypeProblem(%s) = %q, want none", name, problem)
		}
	}

	for name, want := range map[string]string{
		"n2-custom-4":                      "SERIES-",
		"c2-custom-4-8192":                 "c2 series does not support",
		"n2-custom-micro-1024":             "SERIES-",
		"n2-custom-2147483648-1024":        "2147483648 vCPUs",
		"n2-custom-2147483646-1024":        "2147483646 vCPUs",
		"n2-custom-34-34816":               "34 vCPUs",
		"n2-custom-132-270336":             "132 vCPUs",
		"n2d-custom-6-8192":                "6 vCPUs",
		"n4-custom-82-262144":              "82 vCPUs",
		"n4a-custom-65-262144":             "65 vCPUs",
		"custom-3-4096":                    "3 vCPUs",
		"custom-98-262144":                 "98 vCPUs",
		"e2-custom-34-34816":               "34 vCPUs",
		"g2-custom-20-81920":               "20 vCPUs",
		"n2-custom-4-8193":                 "multiple of 256",
		"g2-custom-4-16640":                "multiple of 1024",
		"n2-custom-4-1792":                 "between 2048 and 32768",
		"n2-custom-4-33024":                "between 2048 and 32768",
		"n4-custom-2-3840":                 "between 4096 and 16384",
		"custom-1-6912":                    "between 1024 and 6656",
		"n2-custom-4-885760-ext":           "between 2048 and 884736",
		"n2-custom-4-2251799813685248":     "between 2048 and 32768",
		"n2-custom-4-99999999999999999999": "between 2048 and 32768",
		"e2-custom-micro-2304":             "between 1024 and 2048",
		"g2-custom-16-49152":               "between 55296 and 65536",
		"e2-custom-4-65536-ext":            "extended memory",
		"g2-custom-4-65536-ext":            "extended memory",
	} {
		if mt, ok := LookupMachineType(name); ok {
			t.Errorf("LookupMachineType(%s) = %+v, want it unknown", name, mt)
		}

		if problem := CustomMachineTypeProblem(name); !strings.Contains(problem, want) {
			t.Errorf("CustomMachineTypeProblem(%s) = %q, want %q in it", name, problem, want)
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
		{Name: "e2-medium", Description: "Efficient Instance, 2 vCPUs (shared), 4 GB RAM", GuestCPUs: 2, MemoryMb: 4096},
		{Name: "f1-micro", Description: "1 vCPU (shared), 0.6 GB RAM", GuestCPUs: 1, MemoryMb: 614},
		{Name: "n1-standard-1", Description: "1 vCPU, 3.75 GB RAM", GuestCPUs: 1, MemoryMb: 3840},
		{Name: "c4d-standard-384-lssd-metal", Description: "384 vCPUs, 1536 GB RAM", GuestCPUs: 384, MemoryMb: 1572864},
		{Name: "m1-megamem-96", Description: "96 vCPUs, 1433.6 GB RAM", GuestCPUs: 96, MemoryMb: 1468006},
		{Name: "c4n-standard-192-lssd", Description: "192 vCPUs, 720 GB RAM", GuestCPUs: 192, MemoryMb: 737280},
		{Name: "c4n-highmem-192-lssd", Description: "192 vCPUs, 1488 GB RAM", GuestCPUs: 192, MemoryMb: 1523712},
		{Name: "a3-edgegpu-8g", Description: "208 vCPUs, 1872 GB RAM", GuestCPUs: 208, MemoryMb: 1916928},
		{Name: "ct4p-hightpu-4t", Description: "240 vCPUs", GuestCPUs: 240, MemoryMb: 0},
		{Name: "n2-custom-4-8192-ext", Description: "Custom (4 vCPUs, 8192 MiB)", GuestCPUs: 4, MemoryMb: 8192},
		{Name: "e2-custom-micro-1024", Description: "Custom (2 vCPUs, 1024 MiB)", GuestCPUs: 2, MemoryMb: 1024},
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

// assertRefused fails unless err has the code and exactly the message want.
func assertRefused(t *testing.T, err error, code cerrors.Code, want string) {
	t.Helper()

	if cerrors.GetCode(err) != code || cerrors.Message(err) != want {
		t.Errorf("error = %v, want %v %q", err, code, want)
	}
}
