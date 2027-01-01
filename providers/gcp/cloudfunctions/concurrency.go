package cloudfunctions

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// PutFunctionConcurrency sets max instances (concurrency) for a Cloud Function.
func (m *Mock) PutFunctionConcurrency(_ context.Context, cfg driver.ConcurrencyConfig) error {
	key, _, err := m.lookup(cfg.FunctionName)
	if err != nil {
		return err
	}

	if !m.funcs.Update(key, func(fd funcData) funcData {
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
	_, fd, err := m.lookup(functionName)
	if err != nil {
		return nil, err
	}

	if fd.concurrency == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "no concurrency config for function %s", functionName)
	}

	result := *fd.concurrency

	return &result, nil
}

// DeleteFunctionConcurrency removes the max instances configuration for a Cloud Function.
func (m *Mock) DeleteFunctionConcurrency(_ context.Context, functionName string) error {
	key, _, err := m.lookup(functionName)
	if err != nil {
		return err
	}

	if !m.funcs.Update(key, func(fd funcData) funcData {
		fd.concurrency = nil

		return fd
	}) {
		return cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	return nil
}
