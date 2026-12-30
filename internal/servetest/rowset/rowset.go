// Package rowset says which rows of a real-user or Terraform leg one CI job
// runs, when it does not run all of them. The tests, runcheck and the guards
// share it, so what a job may leave out is what runcheck does not ask for.
package rowset

import (
	"slices"
	"strconv"
	"strings"
)

// firstHalf are the Terraform fixtures of the first half of a leg that runs in
// two jobs, about half of the measured time. Every other fixture, a new one
// too, is in the second.
func firstHalf() []string {
	return []string{
		"aws-compute-messaging", "aws-lambda-layer", "aws-security-management", "cloudwatch-logs", "core-services", "networking",
		"azure-containers-events", "azure-core", "azure-core-enforce-auth", "azure-cosmosdb", "azure-synapse",
	}
}

// Halves are the halves of a leg that runs in two jobs.
func Halves() []int { return []int{1, 2} }

// CutHalf splits the name of a Terraform leg that runs in two jobs:
// aws-serve-1 is the first half of aws-serve. The half is 0 for a whole leg.
func CutHalf(leg string) (whole string, half int) {
	for _, h := range Halves() {
		if whole, ok := strings.CutSuffix(leg, "-"+strconv.Itoa(h)); ok {
			return whole, h
		}
	}

	return leg, 0
}

// InHalf reports whether the half, 0 for the whole leg, runs the row of a
// fixture.
func InHalf(half int, row string) bool {
	return half == 0 || slices.Contains(firstHalf(), row) == (half == 1)
}
