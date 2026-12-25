package appsync

import (
	"context"
	"strings"
)

// resolveTaggable resolves the API a tag resource ARN refers to. AppSync tags
// live on the GraphQL API, so a data-source ARN resolves to its owning API too.
func (m *Mock) resolveTaggable(resourceArn string) (*apiData, error) {
	apiID := apiIDFromARN(resourceArn)
	if apiID == "" {
		return nil, badRequest("invalid resource ARN: %q", resourceArn)
	}

	return m.getAPI(apiID)
}

// domainFromARN returns the custom domain a domainnames ARN refers to; ok is
// false when the ARN is not a domain ARN.
func (m *Mock) domainFromARN(resourceArn string) (dd *domainData, ok bool, err error) {
	idx := strings.Index(resourceArn, domainARNMarker)
	if idx < 0 {
		return nil, false, nil
	}

	dd, err = m.getDomain(resourceArn[idx+len(domainARNMarker):])

	return dd, true, err
}

// TagResource adds or overwrites tags on a resource.
func (m *Mock) TagResource(_ context.Context, resourceArn string, tags map[string]string) error {
	if dd, isDomain, err := m.domainFromARN(resourceArn); isDomain {
		if err != nil {
			return err
		}

		return m.editDomain(dd, func(dd *domainData) error {
			if dd.cfg.Tags == nil {
				dd.cfg.Tags = map[string]string{}
			}

			for k, v := range tags {
				dd.cfg.Tags[k] = v
			}

			return nil
		})
	}

	ad, err := m.resolveTaggable(resourceArn)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if ad.api.Tags == nil {
			ad.api.Tags = map[string]string{}
		}

		for k, v := range tags {
			ad.api.Tags[k] = v
		}

		return nil
	})
}

// UntagResource removes tags by key from a resource.
func (m *Mock) UntagResource(_ context.Context, resourceArn string, tagKeys []string) error {
	if dd, isDomain, err := m.domainFromARN(resourceArn); isDomain {
		if err != nil {
			return err
		}

		return m.editDomain(dd, func(dd *domainData) error {
			for _, k := range tagKeys {
				delete(dd.cfg.Tags, k)
			}

			return nil
		})
	}

	ad, err := m.resolveTaggable(resourceArn)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		for _, k := range tagKeys {
			delete(ad.api.Tags, k)
		}

		return nil
	})
}

// ListTagsForResource returns a copy of a resource's tags.
func (m *Mock) ListTagsForResource(_ context.Context, resourceArn string) (map[string]string, error) {
	if dd, isDomain, err := m.domainFromARN(resourceArn); isDomain {
		if err != nil {
			return nil, err
		}

		return copyTags(dd.cfg.Tags), nil
	}

	ad, err := m.resolveTaggable(resourceArn)
	if err != nil {
		return nil, err
	}

	return copyTags(ad.api.Tags), nil
}
