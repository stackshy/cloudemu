package lambda

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func TestCheckNewFunction(t *testing.T) {
	m := newTestMock()

	for name, change := range map[string]func(*driver.LambdaFunction){
		"'functionName'":          func(f *driver.LambdaFunction) { f.Name = "bad name" },
		"'role'":                  func(f *driver.LambdaFunction) { f.Role = "bad" },
		"'environment.variables'": func(f *driver.LambdaFunction) { f.Environment = map[string]string{"1": "v"} },
		"Runtime is required":     func(f *driver.LambdaFunction) { f.Runtime = "" },
		"Handler is required":     func(f *driver.LambdaFunction) { f.PackageType, f.Handler = "Zip", "" },
		"'architectures'":         func(f *driver.LambdaFunction) { f.Architectures = []string{"arm64", "mips"} },
		"must be >= 512":          func(f *driver.LambdaFunction) { f.EphemeralStorage = &driver.EphemeralStorage{Size: 511} },
	} {
		f := driver.LambdaFunction{Name: "valid-name", Runtime: "python3.12", Handler: "i.h", Role: "arn:aws:iam::123456789012:role/r"}
		change(&f)

		if err := m.CheckNewFunction(t.Context(), &f); !cerrors.IsInvalidArgument(err) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}

	if err := m.CheckNewFunction(t.Context(), &driver.LambdaFunction{Name: "valid-name", PackageType: "Image"}); err != nil {
		t.Errorf("an image needs no runtime: %v", err)
	}
}

func TestCreateFunctionNameValidation(t *testing.T) {
	m := newTestMock()

	for _, name := range []string{"", "bad name", "bad.name", strings.Repeat("x", 65)} {
		_, err := m.CreateFunction(t.Context(), driver.FunctionConfig{Name: name, Runtime: "python3.12", Handler: "i.h"})
		if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != reasonValidation {
			t.Errorf("CreateFunction(%q) = %v, want ValidationException", name, err)
		}
	}

	if _, err := m.CreateFunction(t.Context(), driver.FunctionConfig{
		Name: strings.Repeat("x", 64), Runtime: "python3.12", Handler: "i.h",
	}); err != nil {
		t.Fatalf("64-character name rejected: %v", err)
	}
}

func TestCheckFunctionUpdate(t *testing.T) {
	m := newTestMock()

	if err := m.CheckFunctionUpdate(t.Context(), &driver.LambdaFunction{}); err != nil {
		t.Errorf("an update that sets nothing: %v", err)
	}

	big := &driver.LambdaFunction{EphemeralStorage: &driver.EphemeralStorage{Size: 10241}}
	if err := m.CheckFunctionUpdate(t.Context(), big); !cerrors.IsInvalidArgument(err) {
		t.Errorf("storage of 10241 MB = %v, want InvalidArgument", err)
	}

	if err := m.CheckCodeLocation(t.Context(), "bucket", ""); !cerrors.IsInvalidArgument(err) {
		t.Errorf("a bucket without a key = %v, want InvalidArgument", err)
	}
}

func TestUpdateFunctionCode(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateFunction(t.Context(), driver.FunctionConfig{Name: "f", Runtime: "python3.12", Handler: "i.h"}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.UpdateFunctionCode(t.Context(), "f", nil, nil); !cerrors.IsInvalidArgument(err) {
		t.Errorf("no package = %v, want InvalidArgument", err)
	}

	if _, err := m.UpdateFunctionCode(t.Context(), "f", []byte("z"), []string{"mips"}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("unknown architecture = %v, want InvalidArgument", err)
	}

	for _, arch := range [][]string{{"arm64"}, nil} {
		if _, err := m.UpdateFunctionCode(t.Context(), "f", []byte("z"), arch); err != nil {
			t.Fatal(err)
		}

		if cfg, err := m.GetFunctionAWSConfig(t.Context(), "f"); err != nil || len(cfg.Architectures) != 1 || cfg.Architectures[0] != "arm64" {
			t.Errorf("architectures = %v, %v, want arm64", cfg.Architectures, err)
		}
	}
}

func TestVersionAndPermissionLookups(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateFunction(t.Context(), driver.FunctionConfig{Name: "f", Runtime: "python3.12", Handler: "i.h"}); err != nil {
		t.Fatal(err)
	}

	if v, err := m.GetFunctionVersion(t.Context(), "f", "$LATEST"); err != nil || v.Version != "$LATEST" {
		t.Errorf("$LATEST = %v, %v", v, err)
	}

	if _, err := m.GetFunctionVersion(t.Context(), "f", "9"); !cerrors.IsNotFound(err) {
		t.Errorf("version 9 = %v, want NotFound", err)
	}

	stmt := driver.PermissionStatement{StatementID: "s", Action: "lambda:InvokeFunction", Principal: "sns.amazonaws.com"}
	if err := m.AddPermission(t.Context(), "f", "", stmt); err != nil {
		t.Fatal(err)
	}

	if got, err := m.GetPermission(t.Context(), "f", "", "s"); err != nil || !strings.Contains(got, `"Sid":"s"`) {
		t.Errorf("statement = %s, %v", got, err)
	}

	if _, err := m.GetPermission(t.Context(), "f", "", "none"); !cerrors.IsNotFound(err) {
		t.Errorf("missing statement = %v, want NotFound", err)
	}
}
