package gcp_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	resourcemanagerdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// callLog records the calls of a provider and fails them all with err when set.
type callLog struct {
	mu  sync.Mutex
	ops []string
	err error
}

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	l.mu.Lock()
	l.ops = append(l.ops, c.Native+"."+c.Operation)
	err := l.err
	l.mu.Unlock()

	if err != nil {
		return err
	}

	return next(ctx)
}

func (l *callLog) reset(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.ops, l.err = nil, err
}

func (l *callLog) seen() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.ops)
}

// TestManagementDriversRunTheChain makes one write and one read of Cloud KMS,
// Resource Manager and the resource IAM policies through their drivers: each is
// recorded once under its own name, and an injected error stops it before the
// provider changes anything.
func TestManagementDriversRunTheChain(t *testing.T) {
	log := &callLog{}
	p := gcp.New(config.WithInterceptors(log))
	ctx := t.Context()

	var (
		kms      kmsdriver.CloudKMS                    = p.KMS
		projects resourcemanagerdriver.ResourceManager = p.ResourceManager
		policies resourceiamdriver.ResourceIAM         = p.ResourceIAM
	)

	ring := &kmsdriver.GCPKeyRef{Project: "p", Location: "global", KeyRing: "r"}

	cases := []struct {
		write, read string
		doWrite     func() error
		doRead      func() error
	}{
		{
			"kms.CreateKeyRing", "kms.GetKeyRing",
			func() error { _, err := kms.CreateKeyRing(ctx, ring); return err },
			func() error { _, err := kms.GetKeyRing(ctx, ring); return err },
		},
		{
			"resourcemanager.CreateProject", "resourcemanager.GetProject",
			func() error {
				_, err := projects.CreateProject(ctx, &resourcemanagerdriver.CreateProjectInput{ID: "proj-one"})
				return err
			},
			func() error { _, err := projects.GetProject(ctx, "proj-one"); return err },
		},
		{
			"resourceiam.SetIamPolicy", "resourceiam.GetIamPolicy",
			func() error {
				_, err := policies.SetIamPolicy(ctx, "projects/p", resourceiamdriver.Policy{}, "")
				return err
			},
			func() error { _, err := policies.GetIamPolicy(ctx, "projects/p"); return err },
		},
	}

	injected := cerrors.New(cerrors.Unavailable, "injected")

	for _, c := range cases {
		t.Run(c.write, func(t *testing.T) {
			log.reset(injected)

			for _, do := range []func() error{c.doWrite, c.doRead} {
				if err := do(); !errors.Is(err, injected) {
					t.Errorf("with an injected error: err = %v, want it", err)
				}
			}

			// The write must succeed now, so the failed one stored nothing.
			log.reset(nil)

			for _, do := range []func() error{c.doWrite, c.doRead} {
				if err := do(); err != nil {
					t.Errorf("without an injected error: %v", err)
				}
			}

			if got, want := log.seen(), []string{c.write, c.read}; !slices.Equal(got, want) {
				t.Errorf("recorded %v, want %v", got, want)
			}
		})
	}
}
