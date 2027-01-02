package backupdr

import (
	"context"
	"regexp"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
)

type result struct {
	vault *bdrdriver.BackupVault
	op    *bdrdriver.Operation
	err   error
}

func (r result) clone() result {
	if r.vault != nil {
		v := r.vault.Clone()
		r.vault = &v
	}

	if r.op != nil {
		op := *r.op
		r.op = &op
	}

	return r
}

// savedRequest is a completed write. A retry with its request id within
// requestWindow gets the same answer.
type savedRequest struct {
	Expires   time.Time
	Vault     *bdrdriver.BackupVault
	Operation *bdrdriver.Operation
}

const zeroUUID = "00000000-0000-0000-0000-000000000000"

var requestID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// requestWindow is how long a request id is remembered after its write.
const requestWindow = time.Hour

// once runs a write, or returns the result of the earlier write with the same
// request id, action and target. A retry waits for a write in progress. A
// failed or validate-only write is not remembered.
func (m *Mock) once(ctx context.Context, id, action, target string, dry bool, run func() result) result {
	if id == "" {
		return run()
	}

	id = strings.ToLower(id)
	if !requestID.MatchString(id) || id == zeroUUID {
		return result{err: cerrors.New(cerrors.InvalidArgument, "requestId must be a nonzero UUID")}
	}

	if dry {
		return run()
	}

	key := idempotency.Scoped(id, action, target)

	release := m.requestIDs.HoldKeys(ctx, key)
	defer release()

	if saved, ok := m.earlier(key); ok {
		return saved
	}

	out := run()
	if out.err == nil {
		saved := out.clone()
		m.completed.Set(key, savedRequest{
			Expires: m.opts.Clock.Now().Add(requestWindow), Vault: saved.vault, Operation: saved.op,
		})
	}

	return out
}

// earlier returns the result remembered under key and drops the expired ones.
func (m *Mock) earlier(key string) (result, bool) {
	now := m.opts.Clock.Now()

	for k, r := range m.completed.All() {
		if !now.Before(r.Expires) {
			m.completed.Delete(k)
		}
	}

	r, ok := m.completed.Get(key)

	return result{vault: r.Vault, op: r.Operation}.clone(), ok
}

func (m *Mock) mutate(ctx context.Context, cfg *bdrdriver.BackupVaultConfig, action string, mask []string) (
	*bdrdriver.BackupVault, *bdrdriver.Operation, error) {
	key := resourceName(cfg.Project, cfg.Location, cfg.ID)
	out := m.once(ctx, cfg.RequestID, action, key, cfg.ValidateOnly, func() result {
		var v *bdrdriver.BackupVault

		var err error
		if action == opCreate {
			v, err = m.create(cfg)
		} else {
			v, err = m.update(cfg, mask)
		}

		if err != nil {
			return result{err: err}
		}

		op, err := m.newOp(cfg.Project, cfg.Location, action, key, v, cfg.ValidateOnly)
		if err != nil {
			return result{err: err}
		}

		return result{vault: v, op: op}
	})

	return out.vault, out.op, out.err
}
