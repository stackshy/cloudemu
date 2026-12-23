package configservice

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// The resource-configuration query surface answers from the recorded items: the
// ones the configuration recorder discovered (recording.go) and the ones callers
// supplied with PutResourceConfig. Every read first records what changed since
// the last one. Read paths deep-copy items.

func copyItem(i *driver.ConfigurationItem) driver.ConfigurationItem {
	out := *i
	out.Tags = copyTags(i.Tags)
	out.SupplementaryConfig = copyTags(i.SupplementaryConfig)

	return out
}

// PutResourceConfig records a custom resource's configuration item.
//
//nolint:gocritic // item taken by value to match the driver API.
func (m *Mock) PutResourceConfig(ctx context.Context, item driver.ConfigurationItem) error {
	if item.ResourceType == "" || item.ResourceID == "" {
		return invalidParameter("ResourceType and ResourceId are required")
	}

	if item.Configuration == "" {
		return invalidParameter("Configuration is required")
	}

	key := resourceKey(item.ResourceType, item.ResourceID)
	item.Discovered = false

	if item.ConfigurationState == "" {
		item.ConfigurationState = driver.ItemStatusOK
	}

	m.recMu.Lock()

	change := itemChange{kind: changeCreate}

	if prev, ok := m.resources.Get(key); ok {
		p := copyItem(prev)
		change = itemChange{kind: changeUpdate, prev: &p}
	}

	m.storeItem(key, &item)
	m.recMu.Unlock()

	change.item = copyItem(&item)
	m.publishItemChanges(ctx, []itemChange{change})

	return nil
}

func (m *Mock) allItems() []driver.ConfigurationItem {
	keys := sortedKeys(m.resources.Keys())
	out := make([]driver.ConfigurationItem, 0, len(keys))

	for _, k := range keys {
		it, ok := m.resources.Get(k)
		if !ok {
			continue
		}

		out = append(out, copyItem(it))
	}

	return out
}

func (m *Mock) matchingResources(resourceType, resourceID string) []driver.ConfigurationItem {
	all := m.allItems()
	out := make([]driver.ConfigurationItem, 0, len(all))

	for i := range all {
		if resourceType != "" && all[i].ResourceType != resourceType {
			continue
		}

		if resourceID != "" && all[i].ResourceID != resourceID {
			continue
		}

		out = append(out, all[i])
	}

	return out
}

// GetResourceConfigHistory returns the items recorded for a resource, newest
// first unless the window asks for the forward order. A deleted resource keeps
// its history.
func (m *Mock) GetResourceConfigHistory(
	ctx context.Context, resourceType, resourceID string, page driver.Page, window ...driver.HistoryWindow,
) ([]driver.ConfigurationItem, string, error) {
	if resourceType == "" || resourceID == "" {
		return nil, "", invalidParameter("resourceType and resourceId are required")
	}

	m.syncResources(ctx)

	past := m.historyOf(resourceKey(resourceType, resourceID))
	if len(past) == 0 {
		return nil, "", tagged(driver.ExResourceNotDiscovered, notFoundCode,
			"resource %s/%s has not been discovered", resourceType, resourceID)
	}

	var w driver.HistoryWindow
	if len(window) > 0 {
		w = window[0]
	}

	return paginate(windowItems(past, w), page)
}

// windowItems copies the items inside w in the order it asks for. past is
// oldest first.
func windowItems(past []driver.ConfigurationItem, w driver.HistoryWindow) []driver.ConfigurationItem {
	out := make([]driver.ConfigurationItem, 0, len(past))

	for i := range past {
		at := past[i].CaptureTime
		if (!w.Earlier.IsZero() && at.Before(w.Earlier)) || (!w.Later.IsZero() && at.After(w.Later)) {
			continue
		}

		out = append(out, copyItem(&past[i]))
	}

	if !w.Forward {
		slices.Reverse(out)
	}

	return out
}

// DeleteResourceConfig records that a custom resource was deleted. Its history
// keeps a ResourceDeleted item.
func (m *Mock) DeleteResourceConfig(ctx context.Context, resourceType, resourceID string) error {
	if resourceType == "" || resourceID == "" {
		return invalidParameter("ResourceType and ResourceId are required")
	}

	key := resourceKey(resourceType, resourceID)

	m.recMu.Lock()

	prev, ok := m.resources.Get(key)
	if !ok {
		m.recMu.Unlock()

		return nil
	}

	change := m.deleteItem(key, prev, driver.ItemStatusDeleted)
	m.recMu.Unlock()

	m.publishItemChanges(ctx, []itemChange{change})
	m.dropDeletedEvaluations([]itemChange{change})

	return nil
}

func (m *Mock) batchGet(
	keys []driver.ResourceKey,
) (found []driver.ConfigurationItem, unprocessed []driver.ResourceKey, err error) {
	for _, k := range keys {
		it, ok := m.resources.Get(resourceKey(k.ResourceType, k.ResourceID))
		if ok {
			found = append(found, copyItem(it))
		} else {
			unprocessed = append(unprocessed, k)
		}
	}

	return found, unprocessed, nil
}

// BatchGetResourceConfig returns recorded items for the requested keys.
func (m *Mock) BatchGetResourceConfig(
	ctx context.Context, keys []driver.ResourceKey,
) (found []driver.ConfigurationItem, unprocessed []driver.ResourceKey, err error) {
	if len(keys) == 0 {
		return nil, nil, invalidParameter("resourceKeys must not be empty")
	}

	m.syncResources(ctx)

	return m.batchGet(keys)
}

func (m *Mock) listResourceKeys(
	resourceType string, ids []string, page driver.Page,
) (keys []driver.ResourceKey, nextToken string, err error) {
	idSet := map[string]bool{}
	for _, id := range ids {
		idSet[id] = true
	}

	all := m.allItems()
	out := make([]driver.ResourceKey, 0, len(all))

	for i := range all {
		if resourceType != "" && all[i].ResourceType != resourceType {
			continue
		}

		if len(idSet) > 0 && !idSet[all[i].ResourceID] {
			continue
		}

		out = append(out, driver.ResourceKey{
			ResourceType: all[i].ResourceType, ResourceID: all[i].ResourceID, ResourceName: all[i].ResourceName,
		})
	}

	return paginate(out, page)
}

// ListDiscoveredResources lists the keys of the discovered resources of a type,
// deleted ones only when the filter asks for them.
func (m *Mock) ListDiscoveredResources(
	ctx context.Context, resourceType string, ids []string, page driver.Page, filter ...driver.DiscoveredFilter,
) ([]driver.ResourceKey, string, error) {
	var f driver.DiscoveredFilter
	if len(filter) > 0 {
		f = filter[0]
	}

	if len(ids) > 0 && f.ResourceName != "" {
		return nil, "", validation("specify either resourceIds or resourceName, not both")
	}

	m.syncResources(ctx)

	items := m.matchingResources(resourceType, "")
	if f.IncludeDeleted {
		items = append(items, m.deletedItems(resourceType)...)
	}

	slices.SortFunc(items, func(a, b driver.ConfigurationItem) int {
		return strings.Compare(resourceKey(a.ResourceType, a.ResourceID), resourceKey(b.ResourceType, b.ResourceID))
	})

	out := make([]driver.ResourceKey, 0, len(items))

	for i := range items {
		it := &items[i]
		if !matches(ids, it.ResourceID) || (f.ResourceName != "" && f.ResourceName != it.ResourceName) {
			continue
		}

		key := driver.ResourceKey{ResourceType: it.ResourceType, ResourceID: it.ResourceID, ResourceName: it.ResourceName}
		if isDeleted(it) {
			key.DeletionTime = it.CaptureTime
		}

		out = append(out, key)
	}

	return paginate(out, page)
}

func isDeleted(i *driver.ConfigurationItem) bool {
	return i.ConfigurationState == driver.ItemStatusDeleted || i.ConfigurationState == driver.ItemStatusDeletedNotRecorded
}

// deletedItems returns the last item of every resource of a type (any when
// empty) that was deleted and not recorded again.
func (m *Mock) deletedItems(resourceType string) []driver.ConfigurationItem {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	var out []driver.ConfigurationItem

	for _, key := range m.history.Keys() {
		past, ok := m.history.Get(key)
		if !ok || len(past) == 0 || m.resources.Has(key) {
			continue
		}

		last := &past[len(past)-1]
		if isDeleted(last) && (resourceType == "" || last.ResourceType == resourceType) {
			out = append(out, copyItem(last))
		}
	}

	return out
}

func (m *Mock) discoveredCounts(
	resourceTypes []string, page driver.Page,
) (total int64, counts []driver.ResourceCount, next string, err error) {
	want := map[string]bool{}
	for _, t := range resourceTypes {
		want[t] = true
	}

	byType := map[string]int64{}
	all := m.allItems()

	for i := range all {
		if len(want) > 0 && !want[all[i].ResourceType] {
			continue
		}

		byType[all[i].ResourceType]++
		total++
	}

	keys := make([]string, 0, len(byType))
	for t := range byType {
		keys = append(keys, t)
	}

	rows := make([]driver.ResourceCount, 0, len(keys))
	for _, t := range sortedKeys(keys) {
		rows = append(rows, driver.ResourceCount{ResourceType: t, Count: byType[t]})
	}

	// Counts are not further limited beyond the page window default.
	page.Limit = 0

	paged, next, perr := paginate(rows, page)
	if perr != nil {
		return 0, nil, "", perr
	}

	return total, paged, next, nil
}

// GetDiscoveredResourceCounts returns per-type counts of recorded resources.
func (m *Mock) GetDiscoveredResourceCounts(
	ctx context.Context, resourceTypes []string, page driver.Page,
) (total int64, counts []driver.ResourceCount, next string, err error) {
	m.syncResources(ctx)

	return m.discoveredCounts(resourceTypes, page)
}

// selectResultsFiltered applies a parsed SELECT query (WHERE resourceType filter
// + projection) to the recorded items and returns the projected rows.
func (m *Mock) selectResultsFiltered(q selectQuery, page driver.Page) (rows []string, nextToken string, err error) {
	items := m.allItems()

	out := make([]string, 0, len(items))

	for i := range items {
		if q.hasResFilter && items[i].ResourceType != q.resourceType {
			continue
		}

		row, perr := q.projectItem(&items[i])
		if perr != nil {
			return nil, "", perr
		}

		out = append(out, row)
	}

	return paginate(out, page)
}

// SelectResourceConfig runs the supported subset of the Config SQL SELECT
// grammar (projection + WHERE resourceType=...) against the recorded items.
// Unsupported syntax is a typed InvalidExpressionException.
func (m *Mock) SelectResourceConfig(
	ctx context.Context, expression string, page driver.Page,
) (rows []string, nextToken string, err error) {
	if expression == "" {
		return nil, "", invalidParameter("Expression is required")
	}

	q, perr := parseSelect(expression)
	if perr != nil {
		return nil, "", perr
	}

	m.syncResources(ctx)

	return m.selectResultsFiltered(q, page)
}
