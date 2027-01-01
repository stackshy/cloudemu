package ai

import (
	"context"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

const (
	raiBlocklistColl     = "raiBlocklists"
	raiBlocklistItemColl = "raiBlocklistItems"
)

func cloneRaiBlocklist(b *driver.RaiBlocklist) *driver.RaiBlocklist {
	out := *b
	out.Tags = copyMap(b.Tags)

	return &out
}

func cloneRaiBlocklistItem(it *driver.RaiBlocklistItem) *driver.RaiBlocklistItem {
	out := *it
	out.Tags = copyMap(it.Tags)

	return &out
}

func blocklistItemKey(resourceGroup, account, blocklist, name string) string {
	return key(resourceGroup, account, raiBlocklistColl, blocklist, raiBlocklistItemColl, name)
}

func blocklistItemPrefix(resourceGroup, account, blocklist string) string {
	return key(resourceGroup, account, raiBlocklistColl, blocklist, raiBlocklistItemColl) + "/"
}

func (m *Mock) requireRaiBlocklist(resourceGroup, account, blocklist string) (*driver.RaiBlocklist, error) {
	if err := m.requireAccount(resourceGroup, account); err != nil {
		return nil, err
	}

	b, ok := m.raiBlocklists.Get(childKey(resourceGroup, account, raiBlocklistColl, blocklist))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "RAI blocklist %q not found", blocklist)
	}

	return b, nil
}

// CreateRaiBlocklist creates or updates a custom RAI blocklist under an account.
func (m *Mock) CreateRaiBlocklist(_ context.Context, cfg driver.RaiBlocklistConfig) (*driver.RaiBlocklist, error) {
	if err := m.requireAccount(cfg.ResourceGroup, cfg.Account); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "RAI blocklist name is required")
	}

	b := &driver.RaiBlocklist{
		ID:          m.subResourceID(cfg.ResourceGroup, cfg.Account, raiBlocklistColl, cfg.Name),
		Name:        cfg.Name,
		Description: cfg.Description,
		Tags:        copyMap(cfg.Tags),
		CreatedAt:   m.now(),
	}
	m.raiBlocklists.Set(childKey(cfg.ResourceGroup, cfg.Account, raiBlocklistColl, cfg.Name), b)

	return cloneRaiBlocklist(b), nil
}

// GetRaiBlocklist fetches a custom RAI blocklist by name.
func (m *Mock) GetRaiBlocklist(_ context.Context, resourceGroup, account, name string) (*driver.RaiBlocklist, error) {
	b, ok := m.raiBlocklists.Get(childKey(resourceGroup, account, raiBlocklistColl, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "RAI blocklist %q not found", name)
	}

	return cloneRaiBlocklist(b), nil
}

// DeleteRaiBlocklist removes a custom RAI blocklist and all of its items.
func (m *Mock) DeleteRaiBlocklist(ctx context.Context, resourceGroup, account, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", resourceGroup, "Microsoft.CognitiveServices/accounts/raiBlocklists", account, name)

	if !m.raiBlocklists.Delete(childKey(resourceGroup, account, raiBlocklistColl, name)) {
		return errors.Newf(errors.NotFound, "RAI blocklist %q not found", name)
	}

	prefix := blocklistItemPrefix(resourceGroup, account, name)
	for _, k := range m.raiBlocklistItems.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.raiBlocklistItems.Delete(k)
		}
	}

	return nil
}

// ListRaiBlocklists returns all custom RAI blocklists for an account, sorted by name.
func (m *Mock) ListRaiBlocklists(_ context.Context, resourceGroup, account string) ([]driver.RaiBlocklist, error) {
	if err := m.requireAccount(resourceGroup, account); err != nil {
		return nil, err
	}

	prefix := childPrefix(resourceGroup, account, raiBlocklistColl)
	out := make([]driver.RaiBlocklist, 0)

	for k, b := range m.raiBlocklists.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *cloneRaiBlocklist(b))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

func (m *Mock) putBlocklistItem(cfg *driver.RaiBlocklistItemConfig) *driver.RaiBlocklistItem {
	it := &driver.RaiBlocklistItem{
		ID:        m.subResourceID(cfg.ResourceGroup, cfg.Account, raiBlocklistColl, cfg.Blocklist) + "/" + raiBlocklistItemColl + "/" + cfg.Name,
		Name:      cfg.Name,
		Pattern:   cfg.Pattern,
		IsRegex:   cfg.IsRegex,
		Tags:      copyMap(cfg.Tags),
		CreatedAt: m.now(),
	}
	m.raiBlocklistItems.Set(blocklistItemKey(cfg.ResourceGroup, cfg.Account, cfg.Blocklist, cfg.Name), it)

	return it
}

// CreateRaiBlocklistItem creates or updates a single item inside a custom blocklist.
//
//nolint:gocritic // cfg matches the driver signature; copied once on entry.
func (m *Mock) CreateRaiBlocklistItem(_ context.Context, cfg driver.RaiBlocklistItemConfig) (*driver.RaiBlocklistItem, error) {
	if _, err := m.requireRaiBlocklist(cfg.ResourceGroup, cfg.Account, cfg.Blocklist); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "RAI blocklist item name is required")
	}

	return cloneRaiBlocklistItem(m.putBlocklistItem(&cfg)), nil
}

// GetRaiBlocklistItem fetches a single item inside a custom blocklist.
func (m *Mock) GetRaiBlocklistItem(
	_ context.Context, resourceGroup, account, blocklist, name string,
) (*driver.RaiBlocklistItem, error) {
	it, ok := m.raiBlocklistItems.Get(blocklistItemKey(resourceGroup, account, blocklist, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "RAI blocklist item %q not found", name)
	}

	return cloneRaiBlocklistItem(it), nil
}

// DeleteRaiBlocklistItem removes a single item from a custom blocklist.
func (m *Mock) DeleteRaiBlocklistItem(
	ctx context.Context, resourceGroup, account, blocklist, name string,
) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", resourceGroup,
		"Microsoft.CognitiveServices/accounts/raiBlocklists/raiBlocklistItems", account, blocklist, name)

	if !m.raiBlocklistItems.Delete(blocklistItemKey(resourceGroup, account, blocklist, name)) {
		return errors.Newf(errors.NotFound, "RAI blocklist item %q not found", name)
	}

	return nil
}

// ListRaiBlocklistItems returns all items inside a custom blocklist, sorted by name.
func (m *Mock) ListRaiBlocklistItems(
	_ context.Context, resourceGroup, account, blocklist string,
) ([]driver.RaiBlocklistItem, error) {
	if _, err := m.requireRaiBlocklist(resourceGroup, account, blocklist); err != nil {
		return nil, err
	}

	prefix := blocklistItemPrefix(resourceGroup, account, blocklist)
	out := make([]driver.RaiBlocklistItem, 0)

	for k, it := range m.raiBlocklistItems.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *cloneRaiBlocklistItem(it))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// BatchAddRaiBlocklistItems validates and upserts a batch of items into a blocklist.
func (m *Mock) BatchAddRaiBlocklistItems(
	_ context.Context, resourceGroup, account, blocklist string, items []driver.RaiBlocklistItemConfig,
) (*driver.RaiBlocklist, error) {
	bl, err := m.requireRaiBlocklist(resourceGroup, account, blocklist)
	if err != nil {
		return nil, err
	}

	for i := range items {
		if items[i].Name == "" {
			return nil, errors.New(errors.InvalidArgument, "RAI blocklist item name is required")
		}
	}

	for i := range items {
		cfg := items[i]
		cfg.ResourceGroup = resourceGroup
		cfg.Account = account
		cfg.Blocklist = blocklist
		m.putBlocklistItem(&cfg)
	}

	return cloneRaiBlocklist(bl), nil
}

// BatchDeleteRaiBlocklistItems deletes the named items from a blocklist.
func (m *Mock) BatchDeleteRaiBlocklistItems(
	_ context.Context, resourceGroup, account, blocklist string, names []string,
) error {
	if _, err := m.requireRaiBlocklist(resourceGroup, account, blocklist); err != nil {
		return err
	}

	for _, name := range names {
		m.raiBlocklistItems.Delete(blocklistItemKey(resourceGroup, account, blocklist, name))
	}

	return nil
}
