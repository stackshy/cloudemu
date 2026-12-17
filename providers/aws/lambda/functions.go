package lambda

import (
	"context"
	"encoding/json"
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

var _ driver.LambdaRequests = (*Mock)(nil)

// reasonValidation is the code of the checks Lambda makes on its API model.
const reasonValidation = "ValidationException"

// functionNamePattern and functionNameMaxLen are the constraints on a bare name.
const functionNamePattern = `[a-zA-Z0-9-_]+`
const functionNameMaxLen = 64

// roleARNPattern is the Role constraint from the Lambda API model.
const roleARNPattern = `arn:(aws[a-zA-Z-]*)?:iam::\d{12}:role/?[a-zA-Z_0-9+=,.@\-_/]+`

// envKeyPattern is the environment variable key constraint from the Lambda
// API model. A key starts with a letter and has at least two characters.
const envKeyPattern = `[a-zA-Z]([a-zA-Z0-9_])+`

const (
	packageTypeZip = "Zip"

	archX8664 = "x86_64"
	archArm64 = "arm64"

	minEphemeralStorageMB = 512
	maxEphemeralStorageMB = 10240
)

var (
	functionNameRe = regexp.MustCompile(`^` + functionNamePattern + `$`)
	roleARNRe      = regexp.MustCompile(`^` + roleARNPattern + `$`) //nolint:gocritic // copied verbatim from the API model.
	envKeyRe       = regexp.MustCompile(`^` + envKeyPattern + `$`)
)

// CheckNewFunction implements driver.LambdaRequests.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckNewFunction(_ context.Context, f *driver.LambdaFunction) error {
	if err := checkFunctionName(f.Name); err != nil {
		return err
	}

	if err := checkModelConstraints(f); err != nil {
		return err
	}

	if f.PackageType == "" || f.PackageType == packageTypeZip {
		if f.Runtime == "" {
			return cerrors.New(cerrors.InvalidArgument, "Runtime is required if the deployment package is a .zip file archive.")
		}

		if f.Handler == "" {
			return cerrors.New(cerrors.InvalidArgument, "Handler is required if the deployment package is a .zip file archive.")
		}
	}

	if err := checkArchitectures(f.Architectures); err != nil {
		return err
	}

	return checkEphemeralStorage(f.EphemeralStorage)
}

// CheckFunctionUpdate implements driver.LambdaRequests.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckFunctionUpdate(_ context.Context, f *driver.LambdaFunction) error {
	if err := checkModelConstraints(f); err != nil {
		return err
	}

	return checkEphemeralStorage(f.EphemeralStorage)
}

// CheckCodeLocation implements driver.LambdaRequests.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckCodeLocation(_ context.Context, bucket, key string) error {
	if bucket == "" || key == "" {
		return cerrors.New(cerrors.InvalidArgument, "Code.S3Bucket and Code.S3Key must both be set")
	}

	return nil
}

// UpdateFunctionCode implements driver.LambdaRequests.
func (m *Mock) UpdateFunctionCode(
	ctx context.Context, name string, code []byte, architectures []string,
) (*driver.FunctionInfo, error) {
	if err := checkArchitectures(architectures); err != nil {
		return nil, err
	}

	if len(code) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"UpdateFunctionCode requires a deployment package (ZipFile or S3Bucket/S3Key)")
	}

	info, err := m.UpdateFunction(ctx, name, driver.FunctionConfig{Name: name, Code: code})
	if err != nil || len(architectures) == 0 {
		return info, err
	}

	return info, m.SetFunctionAWSConfig(ctx, name, driver.AWSFunctionConfig{Architectures: architectures}, false)
}

// GetFunctionVersion implements driver.LambdaRequests.
func (m *Mock) GetFunctionVersion(ctx context.Context, name, version string) (*driver.FunctionVersion, error) {
	all, err := m.ListVersions(ctx, name)
	if err != nil {
		return nil, err
	}

	for i := range all {
		if all[i].Version == version {
			return &all[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "version %s not found for %s", version, name)
}

// GetPermission implements driver.LambdaRequests.
func (m *Mock) GetPermission(ctx context.Context, name, qualifier, statementID string) (string, error) {
	policy, err := m.GetPolicy(ctx, name, qualifier)
	if err != nil {
		return "", err
	}

	var doc struct {
		Statement []json.RawMessage `json:"Statement"`
	}

	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		return "", err
	}

	for _, raw := range doc.Statement {
		var stmt struct {
			Sid string `json:"Sid"`
		}

		if json.Unmarshal(raw, &stmt) == nil && stmt.Sid == statementID {
			return string(raw), nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "statement %s not found", statementID)
}

// checkFunctionName validates the resolved bare name of a new function.
func checkFunctionName(name string) error {
	if !functionNameRe.MatchString(name) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, reasonValidation,
			"1 validation error detected: Value '%s' at 'functionName' failed to satisfy constraint: "+
				"Member must satisfy regular expression pattern: %s", name, functionNamePattern)
	}

	if len(name) > functionNameMaxLen {
		return cerrors.NewReasonf(cerrors.InvalidArgument, reasonValidation,
			"1 validation error detected: Value '%s' at 'functionName' failed to satisfy constraint: "+
				"Member must have length less than or equal to %d", name, functionNameMaxLen)
	}

	return nil
}

// checkModelConstraints makes the checks of the API model, which come before
// all others. An empty role is allowed because an update may leave it out.
func checkModelConstraints(f *driver.LambdaFunction) error {
	if f.Role != "" && !roleARNRe.MatchString(f.Role) {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonValidation,
			"1 validation error detected: Value '"+f.Role+"' at 'role' failed to satisfy constraint: "+
				"Member must satisfy regular expression pattern: "+roleARNPattern)
	}

	for k := range f.Environment {
		if !envKeyRe.MatchString(k) {
			return cerrors.NewReason(cerrors.InvalidArgument, reasonValidation,
				"1 validation error detected: Value at 'environment.variables' failed to satisfy constraint: "+
					"Map keys must satisfy constraint: [Member must satisfy regular expression pattern: "+envKeyPattern+"]")
		}
	}

	return nil
}

func checkArchitectures(arch []string) error {
	for _, a := range arch {
		if a != archX8664 && a != archArm64 {
			return cerrors.Newf(cerrors.InvalidArgument,
				"value '%s' at 'architectures' failed to satisfy constraint: "+
					"Member must satisfy enum value set: [%s, %s]", a, archX8664, archArm64)
		}
	}

	return nil
}

func checkEphemeralStorage(e *driver.EphemeralStorage) error {
	if e == nil || (e.Size >= minEphemeralStorageMB && e.Size <= maxEphemeralStorageMB) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "'ephemeralStorage.size' value %d must be >= %d and <= %d",
		e.Size, minEphemeralStorageMB, maxEphemeralStorageMB)
}
