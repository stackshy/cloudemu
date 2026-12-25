package apigatewayv2

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// Resource path shapes inside an apigatewayv2 ARN
// (arn:aws:apigateway:{region}::{path}).
const (
	arnPathAPIs        = "apis"
	arnPathStages      = "stages"
	arnPathDomainNames = "domainnames"
	arnPathVpcLinks    = "vpclinks"
)

// Segment counts of the taggable resource paths.
const (
	segsTagAPI   = 2 // apis/{apiId}
	segsTagStage = 4 // apis/{apiId}/stages/{stageName}
	segsTagOther = 2 // domainnames/{name} or vpclinks/{id}
)

// arnParts is the number of colon-separated fields in an ARN.
const arnParts = 6

// tagHolder is the API, stage, VPC link or domain name whose tags a tagging
// call reads or replaces. It is only valid inside withTags.
type tagHolder struct {
	api    *driver.API
	stage  *driver.Stage
	vpc    *vpcLinkRecord
	domain *domainRecord
}

func (h tagHolder) get() map[string]string {
	switch {
	case h.stage != nil:
		return h.stage.Tags
	case h.vpc != nil:
		return h.vpc.Link.Tags
	case h.domain != nil:
		return h.domain.Domain.Tags
	}

	return h.api.Tags
}

func (h tagHolder) set(tags map[string]string) {
	switch {
	case h.stage != nil:
		h.stage.Tags = tags
	case h.vpc != nil:
		h.vpc.Link.Tags = tags
	case h.domain != nil:
		h.domain.Domain.Tags = tags
	default:
		h.api.Tags = tags
	}
}

// accountTags runs fn under acctMu with the VPC link or domain a tagging ARN
// names.
func (m *Mock) accountTags(kind, id string, fn func(tagHolder) error) error {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	if kind == arnPathVpcLinks {
		m.reapVpcLinks()

		if vpc := m.vpcLinks[id]; vpc != nil {
			return fn(tagHolder{vpc: vpc})
		}

		return cerrors.Newf(cerrors.NotFound, "Invalid VpcLink identifier specified %s", id)
	}

	if domain := m.domains[id]; domain != nil {
		return fn(tagHolder{domain: domain})
	}

	return cerrors.Newf(cerrors.NotFound, "Invalid domain name identifier specified %s", id)
}

// withTags runs fn with the resource an ARN names: inside an edit of the API
// for an API or stage, under acctMu for a domain name or VPC link.
func (m *Mock) withTags(resourceARN string, fn func(tagHolder) error) error {
	path, err := m.parseARN(resourceARN)
	if err != nil {
		return err
	}

	segs := strings.Split(strings.Trim(path, "/"), "/")

	switch {
	case segs[0] == arnPathAPIs && (len(segs) == segsTagAPI || (len(segs) == segsTagStage && segs[2] == arnPathStages)):
		return m.apiOrStageTags(segs, fn)
	case (segs[0] == arnPathDomainNames || segs[0] == arnPathVpcLinks) && len(segs) == segsTagOther:
		return m.accountTags(segs[0], segs[1], fn)
	default:
		return badRequest("Invalid resource ARN specified %s", resourceARN)
	}
}

// apiOrStageTags runs fn with the API or stage named by segs, inside an edit
// of the API.
func (m *Mock) apiOrStageTags(segs []string, fn func(tagHolder) error) error {
	ad, err := m.getAPI(segs[1])
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if len(segs) == segsTagAPI {
			return fn(tagHolder{api: &ad.api})
		}

		st, ok := ad.stages[segs[3]]
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid stage name specified %s", segs[3])
		}

		return fn(tagHolder{stage: st})
	})
}

// parseARN checks an apigateway ARN in this region and returns its resource
// path.
func (m *Mock) parseARN(resourceARN string) (string, error) {
	parts := strings.SplitN(resourceARN, ":", arnParts)
	if len(parts) != arnParts || parts[0] != "arn" || parts[2] != "apigateway" || !strings.HasPrefix(parts[5], "/") {
		return "", badRequest("Invalid resource ARN specified %s", resourceARN)
	}

	if parts[3] != m.region {
		return "", cerrors.Newf(cerrors.NotFound, "Invalid resource ARN specified %s", resourceARN)
	}

	return parts[5], nil
}

// TagResource adds or overwrites tags on an API, stage, domain name or VPC link.
func (m *Mock) TagResource(_ context.Context, resourceARN string, tags map[string]string) error {
	if err := validateTags(tags); err != nil {
		return err
	}

	return m.withTags(resourceARN, func(h tagHolder) error {
		merged := copyStrMap(h.get())
		if merged == nil {
			merged = make(map[string]string, len(tags))
		}

		for k, v := range tags {
			merged[k] = v
		}

		if err := validateTags(merged); err != nil {
			return err
		}

		h.set(merged)

		return nil
	})
}

// UntagResource removes tag keys from a resource. Unknown keys are ignored.
func (m *Mock) UntagResource(_ context.Context, resourceARN string, tagKeys []string) error {
	if len(tagKeys) == 0 {
		return badRequest("TagKeys is required")
	}

	return m.withTags(resourceARN, func(h tagHolder) error {
		tags := h.get()
		for _, k := range tagKeys {
			delete(tags, k)
		}

		return nil
	})
}

// GetTags returns a resource's tags (an empty map when it has none).
func (m *Mock) GetTags(_ context.Context, resourceARN string) (map[string]string, error) {
	out := map[string]string{}

	err := m.withTags(resourceARN, func(h tagHolder) error {
		if tags := copyStrMap(h.get()); tags != nil {
			out = tags
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}
