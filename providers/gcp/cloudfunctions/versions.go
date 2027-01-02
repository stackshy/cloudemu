package cloudfunctions

import (
	"context"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// latestVersion is the symbolic version for the current function code.
const latestVersion = "$LATEST"

// PublishVersion snapshots the current function state as an immutable generation.
func (m *Mock) PublishVersion(_ context.Context, functionName, description string) (*driver.FunctionVersion, error) {
	var verStr, sha string

	now := m.opts.Clock.Now().UTC().Format(time.RFC3339)

	key, _, err := m.lookup(functionName)
	if err != nil {
		return nil, err
	}

	if !m.funcs.Update(key, func(fd funcData) funcData {
		verStr = strconv.Itoa(fd.nextVersion)
		sha = codeSHA(&fd.info)

		fd.nextVersion++
		fd.versions = append(fd.versions, &versionData{
			config:    snapshotConfig(&fd.info),
			version:   verStr,
			codeSHA:   sha,
			createdAt: now,
		})

		return fd
	}) {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	return &driver.FunctionVersion{
		FunctionName: functionName,
		Version:      verStr,
		Description:  description,
		CodeSHA256:   sha,
		CreatedAt:    now,
	}, nil
}

// ListVersions returns all published generations for a function.
func (m *Mock) ListVersions(_ context.Context, functionName string) ([]driver.FunctionVersion, error) {
	_, fd, err := m.lookup(functionName)
	if err != nil {
		return nil, err
	}

	result := make([]driver.FunctionVersion, 0, len(fd.versions)+1)
	result = append(result, driver.FunctionVersion{
		FunctionName: functionName,
		Version:      latestVersion,
		CodeSHA256:   codeSHA(&fd.info),
	})

	for _, v := range fd.versions {
		result = append(result, driver.FunctionVersion{
			FunctionName: functionName,
			Version:      v.version,
			CodeSHA256:   v.codeSHA,
			CreatedAt:    v.createdAt,
		})
	}

	return result, nil
}

// snapshotConfig creates a FunctionConfig snapshot from a FunctionInfo.
func snapshotConfig(info *driver.FunctionInfo) driver.FunctionConfig {
	env := make(map[string]string, len(info.Environment))
	for k, v := range info.Environment {
		env[k] = v
	}

	tags := make(map[string]string, len(info.Tags))
	for k, v := range info.Tags {
		tags[k] = v
	}

	return driver.FunctionConfig{
		Name:        info.Name,
		Runtime:     info.Runtime,
		Handler:     info.Handler,
		Memory:      info.Memory,
		Timeout:     info.Timeout,
		Environment: env,
		Tags:        tags,
	}
}
