package driver_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestKnownMachineType(t *testing.T) {
	for _, name := range []string{
		"f1-micro", "e2-medium", "n1-standard-1", "n2-highmem-8", "c3-standard-4-lssd", "a2-highgpu-1g",
		"m1-ultramem-40",
		"ct5lp-hightpu-4t", "ct4p-hightpu-4t", "ct6e-standard-4t", "x4-480-6t-metal", "x4-megamem-960-metal",
		"a4x-maxgpu-4g-metal", "a3-ultragpu-8g", "z3-highmem-14-standardlssd", "c4d-standard-384-metal", "n4-highcpu-2", "custom-4-8192", "n2-custom-4-8192-ext", "e2-custom-micro-1024",
	} {
		if !driver.KnownGCPMachineType(name) {
			t.Errorf("%s rejected", name)
		}
	}

	for _, name := range []string{"", "nope-99", "n9-standard-1", "n1-standard", "t2.micro"} {
		if driver.KnownGCPMachineType(name) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidateNamesAndPlatforms(t *testing.T) {
	for _, p := range []string{"", "Automatic", "AMD Genoa", "Intel Haswell", "Intel Skylake"} {
		if err := driver.ValidateGCPMinCPUPlatform(p); err != nil {
			t.Error(err)
		}
	}

	if err := driver.ValidateGCPResourceName("a-1"); err != nil {
		t.Error(err)
	}

	if err := driver.ValidateGCPHostname("a.example.com"); err != nil {
		t.Error(err)
	}

	for _, err := range []error{
		driver.ValidateGCPResourceName("Bad_Name"), driver.ValidateGCPResourceName("a-"), driver.ValidateGCPHostname("single"),
		driver.ValidateGCPMinCPUPlatform("Intel Pentium"),
	} {
		if err == nil {
			t.Error("invalid value accepted")
		}
	}
}
