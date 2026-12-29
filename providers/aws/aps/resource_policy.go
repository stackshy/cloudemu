package aps

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// opResourcePolicy scopes a PutResourcePolicy client token.
const opResourcePolicy = "resource-policy"

const fieldPolicyDocument = "policyDocument"

// policyStatement is the part of a policy statement that is validated.
type policyStatement struct {
	Effect       string `json:"Effect"`
	Principal    any    `json:"Principal"`
	NotPrincipal any    `json:"NotPrincipal"`
	Action       any    `json:"Action"`
	NotAction    any    `json:"NotAction"`
}

func (s *policyStatement) complete() bool {
	return (s.Effect == "Allow" || s.Effect == "Deny") &&
		(s.Principal != nil || s.NotPrincipal != nil) && (s.Action != nil || s.NotAction != nil)
}

func policyNotFound(workspaceID string) error {
	return notFound(kindWorkspace, workspaceID, "resource policy not found in workspace %s", workspaceID)
}

func (m *Mock) viewPolicy(p *driver.ResourcePolicy) *driver.ResourcePolicy {
	out := clone(p)
	out.Status = m.observe(p.Status, p.CreatedAt, p.ModifiedAt)

	return out
}

// checkPolicyDocument checks that a document is a JSON policy whose statements
// each have an effect, a principal and an action.
func checkPolicyDocument(document string) error {
	if document == "" {
		return validation(fieldPolicyDocument, "policyDocument is required")
	}

	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}

	if err := json.Unmarshal([]byte(document), &doc); err != nil {
		return validation(fieldPolicyDocument, "policyDocument is not a valid JSON policy: %v", err)
	}

	// The policy grammar allows a lone statement in place of a list of them.
	raw := doc.Statement
	if bytes.HasPrefix(raw, []byte("{")) {
		raw = slices.Concat([]byte("["), raw, []byte("]"))
	}

	var statements []policyStatement
	if err := json.Unmarshal(raw, &statements); err != nil || len(statements) == 0 {
		return validation(fieldPolicyDocument, "policyDocument must have at least one statement")
	}

	for i := range statements {
		if !statements[i].complete() {
			return validation(fieldPolicyDocument, "statement %d of policyDocument must have an Effect of Allow or Deny, "+
				"a Principal and an Action", i+1)
		}
	}

	return nil
}

// checkRevision checks an optional revision id against the current policy.
func checkRevision(workspaceID string, current *driver.ResourcePolicy, revision string) error {
	have := driver.NoPolicyRevision
	if current != nil {
		have = current.RevisionID
	}

	if revision != "" && revision != have {
		return conflict(kindWorkspace, workspaceID,
			"revision %s is not the current resource policy revision of workspace %s", revision, workspaceID)
	}

	return nil
}

// PutResourcePolicy attaches a resource policy to a workspace or replaces it,
// under a new revision id. A RevisionID that is not the current one yields a
// ConflictException. A retry carrying the same ClientToken returns the revision
// it created, for as long as that is still the current one.
func (m *Mock) PutResourcePolicy(ctx context.Context, in *driver.PutResourcePolicyInput) (*driver.ResourcePolicy, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkPolicyDocument(in.Document); err != nil {
		return nil, err
	}

	token := idempotency.Scoped(in.ClientToken, opResourcePolicy, in.WorkspaceID)

	return idempotency.Do(ctx, m.rgTokens, token, m.now(),
		func(ctx context.Context, revision string) (*driver.ResourcePolicy, error) {
			p, err := m.DescribeResourcePolicy(ctx, in.WorkspaceID)
			if err == nil && p.RevisionID != revision {
				return nil, policyNotFound(in.WorkspaceID)
			}

			return p, err
		},
		func() (*driver.ResourcePolicy, error) { return m.putPolicy(in) },
		func(p *driver.ResourcePolicy) string { return p.RevisionID })
}

func (m *Mock) putPolicy(in *driver.PutResourcePolicyInput) (*driver.ResourcePolicy, error) {
	var result *driver.ResourcePolicy

	err := m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		if err := checkRevision(in.WorkspaceID, w.Policy, in.RevisionID); err != nil {
			return err
		}

		now := m.now()
		policy := &driver.ResourcePolicy{
			Document: in.Document, Status: driver.StatusActive, RevisionID: idgen.UUID(), CreatedAt: now, ModifiedAt: now,
		}

		if w.Policy != nil {
			policy.CreatedAt = w.Policy.CreatedAt
		}

		w.Policy = policy
		result = m.viewPolicy(policy)

		return nil
	})

	return result, err
}

// DescribeResourcePolicy returns a copy of the workspace's resource policy.
func (m *Mock) DescribeResourcePolicy(_ context.Context, workspaceID string) (*driver.ResourcePolicy, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if w.Policy == nil {
		return nil, policyNotFound(workspaceID)
	}

	return m.viewPolicy(w.Policy), nil
}

// DeleteResourcePolicy detaches the workspace's resource policy. A revisionID
// that is not the current one yields a ConflictException.
func (m *Mock) DeleteResourcePolicy(ctx context.Context, workspaceID, revisionID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.Policy == nil {
			return policyNotFound(workspaceID)
		}

		if err := checkRevision(workspaceID, w.Policy, revisionID); err != nil {
			return err
		}

		w.Policy = nil

		return nil
	})
}
