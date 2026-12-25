// Package cloudbilling is the in-memory backend for the Cloud Billing control
// plane and the Budget API: billing accounts, project billing links and
// budgets, plus a static service and SKU catalog. It owns every account,
// link, budget and the account id counter, so they are saved with the GCP
// provider. Spend figures are not modeled; real GCP exposes them through the
// BigQuery billing export, not this API.
package cloudbilling

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// AccountsPrefix starts every billing account name.
const AccountsPrefix = "billingAccounts/"

// accountSeqStart offsets generated account ids past the seeded account so a
// created account never collides with the seed.
const accountSeqStart = 100

// Mock holds the billing accounts, project links and budgets.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu sync.RWMutex
	// accounts is keyed by billing-account id (the {id} in billingAccounts/{id}).
	accounts map[string]*BillingAccount
	// projectInfo is keyed by project id; a project absent from the map has no
	// billing link yet.
	projectInfo map[string]*ProjectBillingInfo
	// budgets is keyed by "{accountID}/{budgetID}".
	budgets map[string]*Budget
	// accountSeq numbers generated billing-account ids.
	accountSeq uint64
}

// New returns a backend holding the one seeded, open billing account.
func New() *Mock {
	return &Mock{
		accounts:    map[string]*BillingAccount{SeedAccountID: seedAccount()},
		projectInfo: map[string]*ProjectBillingInfo{},
		budgets:     map[string]*Budget{},
	}
}

func accountNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "billing account not found: %s", id)
}

func budgetNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "budget not found: %s", id)
}

func budgetKey(accountID, budgetID string) string {
	return accountID + "/" + budgetID
}

// ListAccounts returns copies of every billing account, sorted by name.
func (m *Mock) ListAccounts() []*BillingAccount {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*BillingAccount, 0, len(m.accounts))

	for _, id := range slices.Sorted(maps.Keys(m.accounts)) {
		a := *m.accounts[id]
		out = append(out, &a)
	}

	return out
}

// GetAccount returns a copy of the billing account id.
func (m *Mock) GetAccount(id string) (*BillingAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.accounts[id]
	if !ok {
		return nil, accountNotFound(id)
	}

	cp := *a

	return &cp, nil
}

// CreateAccount creates an open billing account with a generated id from the
// display name, master account and currency of in.
func (m *Mock) CreateAccount(in *BillingAccount) *BillingAccount {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.accountSeq++
	n := accountSeqStart + m.accountSeq
	id := fmt.Sprintf("%06X-%06X-%06X", n, n, n)
	acct := &BillingAccount{
		Name:                 AccountsPrefix + id,
		Open:                 true,
		DisplayName:          in.DisplayName,
		MasterBillingAccount: in.MasterBillingAccount,
		CurrencyCode:         in.CurrencyCode,
	}
	m.accounts[id] = acct

	cp := *acct

	return &cp
}

// PatchAccount sets the display name of account id when displayName is set.
func (m *Mock) PatchAccount(id, displayName string) (*BillingAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.accounts[id]
	if !ok {
		return nil, accountNotFound(id)
	}

	next := *a
	if displayName != "" {
		next.DisplayName = displayName
	}

	m.accounts[id] = &next
	cp := next

	return &cp, nil
}

// LinkedProjects returns the projects linked to account id, sorted by project.
func (m *Mock) LinkedProjects(id string) ([]*ProjectBillingInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.accounts[id]; !ok {
		return nil, accountNotFound(id)
	}

	name := AccountsPrefix + id

	var linked []*ProjectBillingInfo

	for _, p := range slices.Sorted(maps.Keys(m.projectInfo)) {
		if pi := m.projectInfo[p]; pi.BillingAccountName == name {
			cp := *pi
			linked = append(linked, &cp)
		}
	}

	return linked, nil
}

// GetBillingInfo returns the billing link of project. A project with no link
// yet reports a well-formed, billing-disabled record, as real GCP does.
func (m *Mock) GetBillingInfo(project string) *ProjectBillingInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if pi, ok := m.projectInfo[project]; ok {
		cp := *pi
		return &cp
	}

	return &ProjectBillingInfo{Name: billingInfoName(project), ProjectID: project}
}

// UpdateBillingInfo links project to accountName, or unlinks it when
// accountName is empty. billingEnabled follows the target account being open.
func (m *Mock) UpdateBillingInfo(project, accountName string) (*ProjectBillingInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	enabled := false

	if accountName != "" {
		acct, ok := m.accounts[strings.TrimPrefix(accountName, AccountsPrefix)]
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "billing account not found: %s", accountName)
		}

		enabled = acct.Open
	}

	pi := &ProjectBillingInfo{
		Name:               billingInfoName(project),
		ProjectID:          project,
		BillingAccountName: accountName,
		BillingEnabled:     enabled,
	}
	m.projectInfo[project] = pi
	cp := *pi

	return &cp, nil
}

func billingInfoName(project string) string { return "projects/" + project + "/billingInfo" }

// CreateBudget stores in as a new budget of account id, with a generated id
// and etag.
func (m *Mock) CreateBudget(accountID string, in *Budget) (*Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.accounts[accountID]; !ok {
		return nil, accountNotFound(accountID)
	}

	b := in.clone()
	budgetID := idgen.UUID()
	b.Name = AccountsPrefix + accountID + "/budgets/" + budgetID
	b.Etag = idgen.UUID()
	m.budgets[budgetKey(accountID, budgetID)] = b

	return b.clone(), nil
}

// ListBudgets returns copies of the budgets of account id, sorted by name.
func (m *Mock) ListBudgets(accountID string) ([]*Budget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.accounts[accountID]; !ok {
		return nil, accountNotFound(accountID)
	}

	prefix := accountID + "/"

	var all []*Budget

	for _, key := range slices.Sorted(maps.Keys(m.budgets)) {
		if strings.HasPrefix(key, prefix) {
			all = append(all, m.budgets[key].clone())
		}
	}

	return all, nil
}

// GetBudget returns a copy of one budget.
func (m *Mock) GetBudget(accountID, budgetID string) (*Budget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	b, ok := m.budgets[budgetKey(accountID, budgetID)]
	if !ok {
		return nil, budgetNotFound(budgetID)
	}

	return b.clone(), nil
}

// PatchBudget overlays the set fields of in onto the budget and gives it a new
// etag. The name and etag are server-owned and never taken from in.
func (m *Mock) PatchBudget(accountID, budgetID string, in *Budget) (*Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := budgetKey(accountID, budgetID)

	b, ok := m.budgets[key]
	if !ok {
		return nil, budgetNotFound(budgetID)
	}

	next := b.clone()
	applyBudgetPatch(next, in.clone())
	next.Etag = idgen.UUID()
	m.budgets[key] = next

	return next.clone(), nil
}

func applyBudgetPatch(b, in *Budget) {
	if in.DisplayName != "" {
		b.DisplayName = in.DisplayName
	}

	if in.Amount != nil {
		b.Amount = in.Amount
	}

	if in.BudgetFilter != nil {
		b.BudgetFilter = in.BudgetFilter
	}

	if in.ThresholdRules != nil {
		b.ThresholdRules = in.ThresholdRules
	}

	if in.NotificationsRule != nil {
		b.NotificationsRule = in.NotificationsRule
	}

	if in.OwnershipScope != "" {
		b.OwnershipScope = in.OwnershipScope
	}
}

// DeleteBudget removes one budget.
func (m *Mock) DeleteBudget(accountID, budgetID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := budgetKey(accountID, budgetID)
	if _, ok := m.budgets[key]; !ok {
		return budgetNotFound(budgetID)
	}

	delete(m.budgets, key)

	return nil
}
