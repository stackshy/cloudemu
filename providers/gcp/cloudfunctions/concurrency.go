package cloudfunctions

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// PutFunctionConcurrency sets max instances (concurrency) for a Cloud Function.
func (m *Mock) PutFunctionConcurrency(_ context.Context, cfg driver.ConcurrencyConfig) error {
	if !m.funcs.Update(cfg.FunctionName, func(fd funcData) funcData {
		fd.concurrency = &driver.ConcurrencyConfig{
			FunctionName:                 cfg.FunctionName,
			ReservedConcurrentExecutions: cfg.ReservedConcurrentExecutions,
		}

		return fd
	}) {
		return cerrors.Newf(cerrors.NotFound, "function %s not found", cfg.FunctionName)
	}

	return nil
}

// GetFunctionConcurrency retrieves the max instances configuration for a Cloud Function.
func (m *Mock) GetFunctionConcurrency(_ context.Context, functionName string) (*driver.ConcurrencyConfig, error) {
	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	if fd.concurrency == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "no concurrency config for function %s", functionName)
	}

	result := *fd.concurrency

	return &result, nil
}

// DeleteFunctionConcurrency removes the max instances configuration for a Cloud Function.
func (m *Mock) DeleteFunctionConcurrency(_ context.Context, functionName string) error {
	if !m.funcs.Update(functionName, func(fd funcData) funcData {
		fd.concurrency = nil

		return fd
	}) {
		return cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	return nil
}
