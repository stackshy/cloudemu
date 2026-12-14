package kinesis

import (
	"context"
	"sort"
	"strings"
)

// maxTagsPerResource is the documented limit of 50 tags per stream or consumer
// (AddTagsToStream / TagResource API reference).
const maxTagsPerResource = 50

// consumerARNMarker identifies a stream consumer ARN
// (arn:aws:kinesis:<region>:<acct>:stream/<name>/consumer/<name>:<ts>).
const consumerARNMarker = "/consumer/"

// AddTagsToStream adds or overwrites stream tags. The stream must be ACTIVE and
// may hold at most 50 tags.
func (m *Mock) AddTagsToStream(_ context.Context, name, arn string, tags map[string]string) error {
	sd, err := m.resolve(name, arn)
	if err != nil {
		return err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if gateErr := m.requireActive(sd); gateErr != nil {
		return gateErr
	}

	merged, err := mergeTags(sd.tags, tags)
	if err != nil {
		return err
	}

	sd.tags = merged

	return nil
}

// RemoveTagsFromStream removes stream tags by key. The stream must be ACTIVE.
func (m *Mock) RemoveTagsFromStream(_ context.Context, name, arn string, keys []string) error {
	sd, err := m.resolve(name, arn)
	if err != nil {
		return err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if err := m.requireActive(sd); err != nil {
		return err
	}

	for _, k := range keys {
		delete(sd.tags, k)
	}

	return nil
}

// mergeTags returns existing overlaid with add, rejecting a result that holds
// more than the 50 tags a resource may carry (LimitExceededException).
func mergeTags(existing, add map[string]string) (map[string]string, error) {
	merged := copyTags(existing)
	if merged == nil {
		merged = map[string]string{}
	}

	for k, v := range add {
		merged[k] = v
	}

	if len(merged) > maxTagsPerResource {
		return nil, limitExceeded("a resource can have at most %d tags, got %d", maxTagsPerResource, len(merged))
	}

	return merged, nil
}

// ListTagsForStream returns a stream's tags, paginated by tag key.
func (m *Mock) ListTagsForStream(
	_ context.Context, name, arn, exclusiveStartTagKey string, limit int32,
) (tags map[string]string, hasMore bool, err error) {
	sd, err := m.resolve(name, arn)
	if err != nil {
		return nil, false, err
	}

	sd.mu.RLock()
	defer sd.mu.RUnlock()

	keys := make([]string, 0, len(sd.tags))
	for k := range sd.tags {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	out := map[string]string{}
	started := exclusiveStartTagKey == ""
	more := false

	for _, k := range keys {
		if !started {
			if k == exclusiveStartTagKey {
				started = true
			}

			continue
		}

		if limit > 0 && len(out) == int(limit) {
			more = true
			break
		}

		out[k] = sd.tags[k]
	}

	return out, more, nil
}

// resolveTagTarget resolves a stream ARN or a stream consumer ARN to the owning
// stream and, for a consumer, the consumer name ("" for the stream itself).
func (m *Mock) resolveTagTarget(resourceARN string) (*streamData, string, error) {
	if strings.Contains(resourceARN, consumerARNMarker) {
		return m.findConsumerStream("", "", resourceARN)
	}

	sd, err := m.resolve("", resourceARN)

	return sd, "", err
}

// tagsOf returns the tag map of the stream (consumer == "") or the named
// consumer, or an error when that consumer is gone. Caller holds sd.mu.
func (sd *streamData) tagsOf(consumer string) (map[string]string, error) {
	if consumer == "" {
		return sd.tags, nil
	}

	if _, ok := sd.consumers[consumer]; !ok {
		return nil, errNotFound("consumer %q not found", consumer)
	}

	return sd.consumerTags[consumer], nil
}

// TagResource adds tags addressed by stream ARN or stream consumer ARN. A
// consumer has no status of its own, so the owning stream must be ACTIVE.
func (m *Mock) TagResource(_ context.Context, resourceARN string, tags map[string]string) error {
	sd, consumer, err := m.resolveTagTarget(resourceARN)
	if err != nil {
		return err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if gateErr := m.requireActive(sd); gateErr != nil {
		return gateErr
	}

	current, err := sd.tagsOf(consumer)
	if err != nil {
		return err
	}

	merged, err := mergeTags(current, tags)
	if err != nil {
		return err
	}

	if consumer == "" {
		sd.tags = merged

		return nil
	}

	if sd.consumerTags == nil {
		sd.consumerTags = map[string]map[string]string{}
	}

	sd.consumerTags[consumer] = merged

	return nil
}

// UntagResource removes tags addressed by stream ARN or consumer ARN.
func (m *Mock) UntagResource(_ context.Context, resourceARN string, keys []string) error {
	sd, consumer, err := m.resolveTagTarget(resourceARN)
	if err != nil {
		return err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if gateErr := m.requireActive(sd); gateErr != nil {
		return gateErr
	}

	current, err := sd.tagsOf(consumer)
	if err != nil {
		return err
	}

	for _, k := range keys {
		delete(current, k)
	}

	return nil
}

// ListTagsForResource returns tags addressed by stream ARN or consumer ARN.
func (m *Mock) ListTagsForResource(_ context.Context, resourceARN string) (map[string]string, error) {
	sd, consumer, err := m.resolveTagTarget(resourceARN)
	if err != nil {
		return nil, err
	}

	sd.mu.RLock()
	defer sd.mu.RUnlock()

	current, err := sd.tagsOf(consumer)
	if err != nil {
		return nil, err
	}

	return copyTags(current), nil
}

// EnableEnhancedMonitoring turns on shard-level metrics.
func (m *Mock) EnableEnhancedMonitoring(
	_ context.Context, name, arn string, metrics []string,
) (current, desired []string, err error) {
	return m.setEnhancedMonitoring(name, arn, metrics, true)
}

// DisableEnhancedMonitoring turns off shard-level metrics.
func (m *Mock) DisableEnhancedMonitoring(
	_ context.Context, name, arn string, metrics []string,
) (current, desired []string, err error) {
	return m.setEnhancedMonitoring(name, arn, metrics, false)
}

func (m *Mock) setEnhancedMonitoring(name, arn string, metrics []string, enable bool) (before, after []string, err error) {
	sd, err := m.resolve(name, arn)
	if err != nil {
		return nil, nil, err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	if err := m.requireActive(sd); err != nil {
		return nil, nil, err
	}

	before = append([]string(nil), sd.desc.EnhancedMonitoring...)

	set := map[string]bool{}
	for _, mm := range sd.desc.EnhancedMonitoring {
		set[mm] = true
	}

	for _, mm := range metrics {
		if mm == "ALL" {
			set = map[string]bool{"ALL": enable}
			break
		}

		set[mm] = enable
	}

	after = make([]string, 0, len(set))

	for k, on := range set {
		if on {
			after = append(after, k)
		}
	}

	sort.Strings(after)
	sd.desc.EnhancedMonitoring = after

	return before, after, nil
}
