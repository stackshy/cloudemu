package driver

import "context"

// InstanceFinder is an OPTIONAL capability, discovered by type assertion:
// AWS RDS describes the instances that match every filter, each with any of its
// values. A filter name RDS does not know is an InvalidArgument.
type InstanceFinder interface {
	FindInstances(ctx context.Context, ids []string, filters map[string][]string) ([]Instance, error)
}
