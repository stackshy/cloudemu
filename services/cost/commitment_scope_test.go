package cost

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func scopeLine(id, service, typ, sku, region string) Line {
	return Line{ID: id, Service: service, Type: typ, SKU: sku, Region: region, MonthlyUSD: 730}
}

// coveredBy sums the covered spend per commitment id across the lines.
func coveredBy(lines []LineItem) map[string]float64 {
	out := map[string]float64{}

	for i := range lines {
		if lines[i].CommitmentID != "" {
			out[lines[i].CommitmentID] += lines[i].UnblendedCostUSD
		}
	}

	return out
}

func scopeBucket(priced []Line, commitments []Commitment) []LineItem {
	start := day(2026, time.January, 1)
	end := start.Add(time.Hour)
	far := end.Add(24 * time.Hour)

	for i := range commitments {
		commitments[i].Start, commitments[i].End = start.Add(-time.Hour), far
	}

	return bucketLines(priced, commitments, start, end)
}

func TestInstanceFamilyCommitmentOnlyCoversItsFamily(t *testing.T) {
	m5 := Commitment{ID: "ec2-m5", HourlyCommitmentUSD: 10, InstanceFamily: "m5", Region: "us-east-1"}

	t.Run("other family is not covered", func(t *testing.T) {
		got := coveredBy(scopeBucket([]Line{scopeLine("i-1", "compute", "Instance", "t3.micro", "us-east-1")}, []Commitment{m5}))
		assert.Empty(t, got)
	})

	t.Run("same family in region is covered", func(t *testing.T) {
		got := coveredBy(scopeBucket([]Line{scopeLine("i-1", "compute", "Instance", "m5.large", "us-east-1")}, []Commitment{m5}))
		assert.InDelta(t, 1.0, got["ec2-m5"], 1e-9)
	})

	t.Run("region mismatch is not covered", func(t *testing.T) {
		got := coveredBy(scopeBucket([]Line{scopeLine("i-1", "compute", "Instance", "m5.large", "eu-west-1")}, []Commitment{m5}))
		assert.Empty(t, got)
	})

	t.Run("non-instance usage is not covered", func(t *testing.T) {
		got := coveredBy(scopeBucket([]Line{scopeLine("v-1", "compute", "Volume", "gp3", "us-east-1")}, []Commitment{m5}))
		assert.Empty(t, got)
	})
}

func TestComputeCommitmentCoversAnyUsage(t *testing.T) {
	compute := Commitment{ID: "compute", HourlyCommitmentUSD: 10}
	lines := []Line{
		scopeLine("i-1", "compute", "Instance", "t3.micro", "eu-west-1"),
		scopeLine("f-1", "serverless", "Function", "", "us-east-1"),
	}

	got := coveredBy(scopeBucket(lines, []Commitment{compute}))
	assert.InDelta(t, 2.0, got["compute"], 1e-9)
}

// TestInstanceFamilyAppliedBeforeCompute: the EC2 Instance plan is drawn down
// first on its own usage, and the Compute plan takes the rest, even though the
// Compute plan sorts first by id.
func TestInstanceFamilyAppliedBeforeCompute(t *testing.T) {
	commitments := []Commitment{
		{ID: "a-compute", HourlyCommitmentUSD: 10},
		{ID: "z-ec2-m5", HourlyCommitmentUSD: 0.5, InstanceFamily: "m5", Region: "us-east-1"},
	}
	lines := []Line{
		scopeLine("i-m5", "compute", "Instance", "m5.large", "us-east-1"),
		scopeLine("i-t3", "compute", "Instance", "t3.micro", "us-east-1"),
	}

	got := coveredBy(scopeBucket(lines, commitments))

	assert.InDelta(t, 0.5, got["z-ec2-m5"], 1e-9, "EC2 Instance plan covers m5 usage first")
	assert.InDelta(t, 1.5, got["a-compute"], 1e-9, "Compute plan covers the m5 remainder and all t3 usage")
}
