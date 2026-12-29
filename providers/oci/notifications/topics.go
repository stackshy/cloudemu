package notifications

import (
	"cmp"
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The sort keys and orders of ListTopics.
const (
	sortByTimeCreated    = "TIMECREATED"
	sortByLifecycleState = "LIFECYCLESTATE"
	sortOrderAsc         = "ASC"
	sortOrderDesc        = "DESC"
)

// CreateOCITopic implements driver.OCITopics.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateOCITopic(ctx context.Context, cfg driver.TopicConfig) (*driver.TopicInfo, error) {
	if err := ocierr.RequireCompartment(cfg.Scope.Compartment); err != nil {
		return nil, err
	}

	return m.CreateTopic(ctx, cfg)
}

// ChangeOCITopicCompartment implements driver.OCITopics.
//
//cloudemu:operation workrequest
func (m *Mock) ChangeOCITopicCompartment(ctx context.Context, id, compartmentID, ifMatch string) (*driver.TopicInfo, error) {
	if err := ocierr.RequireCompartment(compartmentID); err != nil {
		return nil, err
	}

	return m.UpdateTopicIfMatch(ctx, driver.TopicConfig{Name: id, Scope: scope.Scope{Compartment: compartmentID}}, ifMatch)
}

// FindOCITopics implements driver.OCITopics.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) FindOCITopics(_ context.Context, filter driver.OCITopicFilter) ([]driver.TopicInfo, error) {
	if err := checkTopicOrder(filter.SortBy, filter.SortOrder); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	topics := slices.DeleteFunc(m.topics.SortedValues(), func(td *topicData) bool { return !topicMatches(td, &filter) })
	sortTopics(topics, filter.SortBy, filter.SortOrder)

	out := make([]driver.TopicInfo, 0, len(topics))
	for _, td := range topics {
		out = append(out, *m.topicInfo(td))
	}

	return out, nil
}

func checkTopicOrder(by, order string) error {
	switch {
	case by != "" && by != sortByTimeCreated && by != sortByLifecycleState:
		return cerrors.New(cerrors.InvalidArgument, "sortBy must be "+sortByTimeCreated+" or "+sortByLifecycleState)
	case order != "" && order != sortOrderAsc && order != sortOrderDesc:
		return cerrors.New(cerrors.InvalidArgument, "sortOrder must be "+sortOrderAsc+" or "+sortOrderDesc)
	}

	return nil
}

func topicMatches(td *topicData, f *driver.OCITopicFilter) bool {
	return td.Scope.Matches(scope.Scope{Compartment: f.CompartmentID}) &&
		(f.ID == "" || td.ID == f.ID) &&
		(f.Name == "" || td.Name == f.Name) &&
		(f.LifecycleState == "" || td.LifecycleState == f.LifecycleState)
}

// sortTopics keeps the stored order when the caller asks for none.
func sortTopics(topics []*topicData, by, order string) {
	if by == "" && order == "" {
		return
	}

	slices.SortStableFunc(topics, func(a, b *topicData) int {
		if by == sortByLifecycleState {
			return cmp.Compare(a.LifecycleState, b.LifecycleState)
		}

		return cmp.Compare(a.TimeCreated, b.TimeCreated)
	})

	if order == sortOrderDesc {
		slices.Reverse(topics)
	}
}
