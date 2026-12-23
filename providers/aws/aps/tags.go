package aps

import (
	"context"
	"maps"
	"regexp"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// arnPattern matches the ARN of a taggable APS resource: a workspace or scraper
// (one id), or a rule-groups namespace or anomaly detector (workspace id and
// name).
var arnPattern = regexp.MustCompile(
	`^arn:aws[-a-z]*:aps:[-a-z0-9]+:[0-9]*:(?:(workspace|scraper)/([^/]+)|(rulegroupsnamespace|anomalydetector)/([^/]+)/(.+))$`)

// arnResource holds the parsed pieces of an APS resource ARN. parent is the
// workspace id of a child resource.
type arnResource struct {
	kind   string
	parent string
	id     string
}

// parseARN extracts the resource kind and identifiers from an APS resource ARN.
func parseARN(arn string) (arnResource, error) {
	parts := arnPattern.FindStringSubmatch(arn)
	if parts == nil {
		return arnResource{}, validation("resourceArn", "invalid resource ARN: %q", arn)
	}

	kind, id, childKind, parent, name := parts[1], parts[2], parts[3], parts[4], parts[5]
	if kind != "" {
		return arnResource{kind: kind, id: id}, nil
	}

	return arnResource{kind: childKind, parent: parent, id: name}, nil
}

// TagResource adds or overwrites tags on a workspace, rule-groups namespace,
// anomaly detector or scraper.
func (m *Mock) TagResource(_ context.Context, resourceArn string, tags map[string]string) error {
	return m.mutateTags(resourceArn, func(t map[string]string) map[string]string {
		if t == nil {
			t = map[string]string{}
		}

		maps.Copy(t, tags)

		return t
	})
}

// UntagResource removes tags by key from a tagged resource.
func (m *Mock) UntagResource(_ context.Context, resourceArn string, tagKeys []string) error {
	return m.mutateTags(resourceArn, func(t map[string]string) map[string]string {
		for _, k := range tagKeys {
			delete(t, k)
		}

		return t
	})
}

// ListTagsForResource returns a copy of a resource's tags.
func (m *Mock) ListTagsForResource(_ context.Context, resourceArn string) (map[string]string, error) {
	res, err := parseARN(resourceArn)
	if err != nil {
		return nil, err
	}

	if res.kind == kindScraper {
		s, scraperErr := m.getScraper(res.id)

		return maps.Clone(s.Tags), scraperErr
	}

	workspaceID := res.parent
	if res.kind == kindWorkspace {
		workspaceID = res.id
	}

	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	switch res.kind {
	case kindRuleGroupsNamespace:
		ns, ok := w.RuleGroups[res.id]
		if !ok {
			return nil, namespaceNotFound(res.parent, res.id)
		}

		return maps.Clone(ns.Tags), nil
	case kindAnomalyDetector:
		d, ok := w.AnomalyDetectors[res.id]
		if !ok {
			return nil, detectorNotFound(res.parent, res.id)
		}

		return maps.Clone(d.Tags), nil
	default:
		return maps.Clone(w.Tags), nil
	}
}

// mutateTags applies mutate to the tags of the resource named by resourceArn.
// mutate owns the map it is given.
func (m *Mock) mutateTags(resourceArn string, mutate func(map[string]string) map[string]string) error {
	res, err := parseARN(resourceArn)
	if err != nil {
		return err
	}

	switch res.kind {
	case kindScraper:
		return m.updateScraper(res.id, func(s *driver.Scraper) error {
			s.Tags = mutate(s.Tags)

			return nil
		})
	case kindRuleGroupsNamespace:
		return m.updateWorkspace(res.parent, func(w *driver.Workspace) error {
			ns, ok := w.RuleGroups[res.id]
			if !ok {
				return namespaceNotFound(res.parent, res.id)
			}

			ns.Tags = mutate(ns.Tags)
			w.RuleGroups[res.id] = ns

			return nil
		})
	case kindAnomalyDetector:
		return m.updateWorkspace(res.parent, func(w *driver.Workspace) error {
			d, ok := w.AnomalyDetectors[res.id]
			if !ok {
				return detectorNotFound(res.parent, res.id)
			}

			d.Tags = mutate(d.Tags)
			w.AnomalyDetectors[res.id] = d

			return nil
		})
	default:
		return m.updateWorkspace(res.id, func(w *driver.Workspace) error {
			w.Tags = mutate(w.Tags)

			return nil
		})
	}
}
