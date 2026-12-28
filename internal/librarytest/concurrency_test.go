package librarytest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// childEnv marks the re-run of the test binary that hosts the crash child.
const childEnv = "CLOUDEMU_CHILD"

const (
	childWorkers  = 4
	childDuration = 5 * time.Second
	childTagKeys  = 16
)

var errChildFailed = errors.New("child failed")

// TestLibraryModifyInstanceCrash is L03: Go callers that tag Azure VMs and
// GCP instances while others describe and export them must not crash the
// process. A concurrent map write is a fatal error that no recover catches,
// so the work runs in a child copy of this test binary and the parent asks
// for exit 0.
func TestLibraryModifyInstanceCrash(t *testing.T) {
	t.Run("library/modify-instance-crash", func(t *testing.T) {
		servetest.Expect(t, nil, "library/modify-instance-crash", func() error { return runCrashChild(t) })
	})
}

func runCrashChild(t *testing.T) error {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	//nolint:gosec // re-runs this test binary with a fixed test name
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLibraryModifyInstanceChild$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), childEnv+"=1")

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %w\n%s", errChildFailed, err, tail(out))
	}

	return nil
}

// tail keeps the end of the child's output, where a fatal error starts.
func tail(out []byte) []byte {
	const keep = 4096

	if len(out) > keep {
		return out[len(out)-keep:]
	}

	return out
}

// TestLibraryModifyInstanceChild is the work of L03. It runs only inside the
// child that TestLibraryModifyInstanceCrash starts.
func TestLibraryModifyInstanceChild(t *testing.T) {
	if os.Getenv(childEnv) != "1" {
		t.Skip("runs only as the child of TestLibraryModifyInstanceCrash")
	}

	ctx := t.Context()
	az, gcp := cloudemu.NewAzure(), cloudemu.NewGCP()
	azID := stoppedInstance(t, ctx, az.VirtualMachines)
	gcpID := stoppedInstance(t, ctx, gcp.GCE)

	azServices, err := az.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	gcpServices, err := gcp.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	targets := map[string]persist.Services{"azure": azServices, "gcp": gcpServices}

	deadline := time.Now().Add(childDuration)

	var wg sync.WaitGroup

	errs := make(chan error, childWorkers)

	for w := range childWorkers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := 0; time.Now().Before(deadline); i++ {
				if err := childStep(ctx, w+i, az.VirtualMachines, azID, gcp.GCE, gcpID, targets); err != nil {
					errs <- err

					return
				}
			}
		}()
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}
}

// childStep runs one of the three operations, so every worker mixes tag
// writes with describes and exports.
func childStep(ctx context.Context, n int, az computedriver.Compute, azID string,
	gcp computedriver.Compute, gcpID string, targets map[string]persist.Services,
) error {
	switch n % 3 {
	case 0:
		tags := map[string]string{fmt.Sprintf("k%d", n%childTagKeys): fmt.Sprint(n)}
		if err := az.ModifyInstance(ctx, azID, computedriver.ModifyInstanceInput{Tags: tags}); err != nil {
			return fmt.Errorf("azure ModifyInstance: %w", err)
		}

		if err := gcp.ModifyInstance(ctx, gcpID, computedriver.ModifyInstanceInput{Tags: tags}); err != nil {
			return fmt.Errorf("gcp ModifyInstance: %w", err)
		}
	case 1:
		if _, err := az.DescribeInstances(ctx, []string{azID}, nil); err != nil {
			return fmt.Errorf("azure DescribeInstances: %w", err)
		}

		if _, err := gcp.DescribeInstances(ctx, nil, nil); err != nil {
			return fmt.Errorf("gcp DescribeInstances: %w", err)
		}
	default:
		if _, err := persisttest.Export(ctx, targets, persist.Options{}); err != nil {
			return fmt.Errorf("export: %w", err)
		}
	}

	return nil
}

func stoppedInstance(t *testing.T, ctx context.Context, c computedriver.Compute) string {
	t.Helper()

	insts, err := c.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ubuntu-22.04", InstanceType: "small", Tags: map[string]string{"app": "l03"},
	}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	if err := c.StopInstances(ctx, []string{insts[0].ID}); err != nil {
		t.Fatalf("StopInstances: %v", err)
	}

	return insts[0].ID
}
