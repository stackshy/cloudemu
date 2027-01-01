package securesourcemanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

const (
	branchRulesColl = "branchRules"
	etagHexLen      = 16
	jsonNull        = "null"
	etagKey         = "etag"
)

// branchRuleName builds projects/{p}/locations/{l}/repositories/{r}/branchRules/{id}.
func branchRuleName(project, location, repo, id string) string {
	return resourceName(repositoriesColl, project, location, repo) + "/" + branchRulesColl + "/" + id
}

// computeEtag derives the etag from every field except etag itself.
func computeEtag(fields map[string]json.RawMessage) string {
	view := make(map[string]json.RawMessage, len(fields))

	for k, v := range fields {
		if k != etagKey {
			view[k] = v
		}
	}

	b, _ := json.Marshal(view) // map keys marshal sorted; RawMessage values are valid JSON
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])[:etagHexLen]
}

// intField reads a JSON integer that may arrive as a number or a quoted int64.
func intField(raw json.RawMessage) (int64, bool) {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}

	var s string
	if json.Unmarshal(raw, &s) == nil {
		v, err := strconv.ParseInt(s, 10, 64)

		return v, err == nil
	}

	return 0, false
}

// validateBranchRule enforces the field constraints of a BranchRule.
func validateBranchRule(fields map[string]json.RawMessage) error {
	for _, k := range []string{"minimumReviewsCount", "minimumApprovalsCount"} {
		raw, ok := fields[k]
		if !ok || string(raw) == jsonNull {
			continue
		}

		n, valid := intField(raw)
		if !valid {
			return cerrors.Newf(cerrors.InvalidArgument, "%s must be an integer", k)
		}

		if n < 0 {
			return cerrors.Newf(cerrors.InvalidArgument, "%s must not be negative", k)
		}
	}

	return validateStatusChecks(fields["requiredStatusChecks"])
}

// validateStatusChecks requires a context on every required status check.
func validateStatusChecks(raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == jsonNull {
		return nil
	}

	var checks []struct {
		Context string `json:"context"`
	}

	if err := json.Unmarshal(raw, &checks); err != nil {
		return cerrors.New(cerrors.InvalidArgument, "requiredStatusChecks is malformed")
	}

	for i := range checks {
		if checks[i].Context == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "requiredStatusChecks[%d].context is required", i)
		}
	}

	return nil
}

// CreateBranchRule creates a branch rule under an existing repository.
func (m *Mock) CreateBranchRule(_ context.Context, cfg *ssmdriver.Config) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID(branchRulesColl)
	}

	fields := maps.Clone(cfg.Fields)
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}

	if err := validateBranchRule(fields); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.repositories.Has(resourceName(repositoriesColl, cfg.Project, cfg.Location, cfg.Repository)) {
		return nil, nil, notFoundErr(repositoriesColl, cfg.Project, cfg.Location, cfg.Repository)
	}

	key := branchRuleName(cfg.Project, cfg.Location, cfg.Repository, cfg.ID)
	if m.branchRules.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "branch rule %q already exists", key)
	}

	delete(fields, etagKey)
	fields["uid"] = json.RawMessage(`"` + idgen.UUID() + `"`)
	fields[etagKey] = json.RawMessage(`"` + computeEtag(fields) + `"`)

	now := m.opts.Clock.Now().UTC()
	res := ssmdriver.Resource{
		Project: cfg.Project, Location: cfg.Location, Repository: cfg.Repository, ID: cfg.ID,
		CreateTime: now, UpdateTime: now, Fields: fields,
	}
	m.branchRules.Set(key, res.Clone())

	out := res.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// GetBranchRule returns a branch rule by identity.
func (m *Mock) GetBranchRule(_ context.Context, project, location, repo, id string) (*ssmdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.branchRules.Get(branchRuleName(project, location, repo, id))
	if !ok {
		return nil, branchRuleNotFound(project, location, repo, id)
	}

	out := r.Clone()

	return &out, nil
}

// ListBranchRules returns the branch rules of one repository ordered by name.
func (m *Mock) ListBranchRules(_ context.Context, project, location, repo string) ([]ssmdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	repoKey := resourceName(repositoriesColl, project, location, repo)
	if !m.repositories.Has(repoKey) {
		return nil, notFoundErr(repositoriesColl, project, location, repo)
	}

	prefix := repoKey + "/" + branchRulesColl + "/"
	all := m.branchRules.SortedValues()
	out := make([]ssmdriver.Resource, 0, len(all))

	for i := range all {
		if strings.HasPrefix(branchRuleName(all[i].Project, all[i].Location, all[i].Repository, all[i].ID), prefix) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// PatchBranchRule applies a masked update, honoring a body etag precondition.
func (m *Mock) PatchBranchRule(_ context.Context, cfg *ssmdriver.Config, mask []string, validateOnly bool) (
	*ssmdriver.Resource, *ssmdriver.Operation, error,
) {
	desired := maps.Clone(cfg.Fields)
	delete(desired, "uid")

	var sentEtag string

	if raw, ok := desired[etagKey]; ok {
		_ = json.Unmarshal(raw, &sentEtag)

		delete(desired, etagKey)
	}

	if err := validateBranchRule(desired); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := branchRuleName(cfg.Project, cfg.Location, cfg.Repository, cfg.ID)

	r, ok := m.branchRules.Get(key)
	if !ok {
		return nil, nil, branchRuleNotFound(cfg.Project, cfg.Location, cfg.Repository, cfg.ID)
	}

	r = r.Clone()

	var current string

	_ = json.Unmarshal(r.Fields[etagKey], &current)

	if sentEtag != "" && sentEtag != current {
		return nil, nil, cerrors.NewReasonf(cerrors.Aborted, ssmdriver.ErrBranchRuleEtagMismatch.Reason,
			"branch rule %q: %s", key, ssmdriver.ErrBranchRuleEtagMismatch.Message)
	}

	applyMask(&r, desired, cleanMask(mask))
	r.Fields[etagKey] = json.RawMessage(`"` + computeEtag(r.Fields) + `"`)
	r.UpdateTime = m.opts.Clock.Now().UTC()

	if !validateOnly {
		m.branchRules.Set(key, r.Clone())
	}

	out := r.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// cleanMask drops output-only paths a client may echo in an updateMask. A mask
// that held only such paths becomes a no-op rather than a full-body update.
func cleanMask(mask []string) []string {
	out := make([]string, 0, len(mask))

	for _, p := range mask {
		switch p {
		case "name", "uid", etagKey, "createTime", "updateTime":
		default:
			out = append(out, p)
		}
	}

	if len(out) == 0 && len(mask) > 0 {
		return []string{"-"}
	}

	return out
}

// DeleteBranchRule removes a branch rule.
func (m *Mock) DeleteBranchRule(_ context.Context, project, location, repo, id string, allowMissing bool) (
	*ssmdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := branchRuleName(project, location, repo, id)
	if !m.branchRules.Has(key) {
		if allowMissing {
			return m.newOp(project, location, "delete", key, nil)
		}

		return nil, branchRuleNotFound(project, location, repo, id)
	}

	m.branchRules.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// deleteRulesUnder removes every branch rule of the repository named repoKey.
// The caller holds the write lock.
func (m *Mock) deleteRulesUnder(repoKey string) {
	prefix := repoKey + "/" + branchRulesColl + "/"

	for _, k := range m.branchRules.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.branchRules.Delete(k)
		}
	}
}

func branchRuleNotFound(project, location, repo, id string) error {
	return cerrors.Newf(cerrors.NotFound, "branch rule %q not found", branchRuleName(project, location, repo, id))
}
