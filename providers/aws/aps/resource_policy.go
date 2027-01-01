package aps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// opResourcePolicy scopes a PutResourcePolicy client token.
const opResourcePolicy = "resource-policy"

const fieldPolicyDocument = "policyDocument"

var errPolicyElement = errors.New("invalid policy element")

// policyStatement is the part of a policy statement that is validated.
type policyStatement struct {
	Effect       string      `json:"Effect"`
	Principal    *principals `json:"Principal"`
	NotPrincipal *principals `json:"NotPrincipal"`
	Action       stringList  `json:"Action"`
	NotAction    stringList  `json:"NotAction"`
	Resource     stringList  `json:"Resource"`
	NotResource  stringList  `json:"NotResource"`
}

// stringList is a policy element that is a string or a list of them.
type stringList []string

// UnmarshalJSON reads both forms. Neither the list nor a string may be empty.
func (l *stringList) UnmarshalJSON(raw []byte) error {
	if bytes.HasPrefix(raw, []byte(`"`)) {
		raw = slices.Concat([]byte("["), raw, []byte("]"))
	}

	var items []string
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}

	if len(items) == 0 || slices.Contains(items, "") {
		return errPolicyElement
	}

	*l = items

	return nil
}

// principals is a Principal element: "*", or the principals by type.
type principals struct{}

// UnmarshalJSON checks the element; nothing in it is used.
func (*principals) UnmarshalJSON(raw []byte) error {
	if string(raw) == `"*"` {
		return nil
	}

	var byType map[string]stringList
	if err := json.Unmarshal(raw, &byType); err != nil {
		return err
	}

	if len(byType) == 0 {
		return errPolicyElement
	}

	for kind := range byType {
		if !slices.Contains([]string{"AWS", "Service", "Federated", "CanonicalUser"}, kind) {
			return errPolicyElement
		}
	}

	return nil
}

func (s *policyStatement) complete() bool {
	return (s.Effect == "Allow" || s.Effect == "Deny") &&
		(s.Principal == nil) != (s.NotPrincipal == nil) && (s.Action == nil) != (s.NotAction == nil) &&
		(s.Resource == nil || s.NotResource == nil)
}

func policyNotFound(workspaceID string) error {
	return notFound(kindWorkspace, workspaceID, "resource policy not found in workspace %s", workspaceID)
}

func (m *Mock) viewPolicy(p *driver.ResourcePolicy) *driver.ResourcePolicy {
	out := clone(p)
	out.Status = m.observe(p.Status, p.Updated, p.ModifiedAt)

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
	if err := json.Unmarshal(raw, &statements); len(raw) > 0 && err != nil {
		return validation(fieldPolicyDocument, "policyDocument has an invalid statement: %v", err)
	}

	if len(statements) == 0 {
		return validation(fieldPolicyDocument, "policyDocument must have at least one statement")
	}

	for i := range statements {
		if !statements[i].complete() {
			return validation(fieldPolicyDocument, "statement %d of policyDocument must have an Effect of Allow or Deny, "+
				"one of Principal and NotPrincipal, one of Action and NotAction, and not both Resource and NotResource", i+1)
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
// it created, for as long as that is still the current one; once another put has
// replaced it, the retry yields a ConflictException.
func (m *Mock) PutResourcePolicy(ctx context.Context, in *driver.PutResourcePolicyInput) (*driver.ResourcePolicy, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkPolicyDocument(in.Document); err != nil {
		return nil, err
	}

	token := idempotency.Scoped(in.ClientToken, opResourcePolicy, in.WorkspaceID)

	put := *in

	return idempotency.Do(ctx, m.rgTokens, token, m.now(),
		func(ctx context.Context, revision string) (*driver.ResourcePolicy, error) {
			p, err := m.DescribeResourcePolicy(ctx, in.WorkspaceID)
			if err == nil && p.RevisionID != revision {
				// Writing again would undo the newer policy.
				return nil, conflict(kindWorkspace, in.WorkspaceID,
					"the resource policy of workspace %s has changed since the request with this client token", in.WorkspaceID)
			}

			// The policy is gone, so the retry may write it again, but not over one
			// that is put in the meantime.
			if err != nil && put.RevisionID == "" {
				put.RevisionID = driver.NoPolicyRevision
			}

			return p, err
		},
		func() (*driver.ResourcePolicy, error) { return m.putPolicy(&put) },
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
			policy.CreatedAt, policy.Updated = w.Policy.CreatedAt, true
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
