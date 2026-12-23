package servicequotas

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	arnService = "servicequotas"

	reservedTagPrefix = "aws:"
)

// quotaFromARN returns the service and quota code of a quota ARN of this
// account and Region.
func (h *Handler) quotaFromARN(arn string) (service, code string, err error) {
	if err := validate(resourceARN(arn)); err != nil {
		return "", "", err
	}

	rest, ok := strings.CutPrefix(arn, idgen.AWSARN(arnService, h.region, h.accountID, ""))
	if ok {
		service, code, ok = strings.Cut(rest, "/")
	}

	if !ok {
		return "", "", cerrors.Newf(cerrors.NotFound, "no quota with ARN %s", arn)
	}

	return service, code, nil
}

func (h *Handler) listTags(in *resourceInput) (any, error) {
	service, code, err := h.quotaFromARN(in.ResourceARN)
	if err != nil {
		return nil, err
	}

	tags, err := h.reg.Tags(service, code)
	if err != nil {
		return nil, err
	}

	out := &tagsOutput{Tags: make([]tag, 0, len(tags))}
	for k, v := range tags {
		out.Tags = append(out.Tags, tag{Key: k, Value: &v})
	}

	sort.Slice(out.Tags, func(i, j int) bool { return out.Tags[i].Key < out.Tags[j].Key })

	return out, nil
}

func (h *Handler) tagResource(in *tagResourceInput) (any, error) {
	service, code, err := h.quotaFromARN(in.ResourceARN)
	if err != nil {
		return nil, err
	}

	tags, err := tagMap(in.Tags)
	if err != nil {
		return nil, err
	}

	if err := h.reg.Tag(service, code, tags); err != nil {
		return nil, as(err, cerrors.ResourceExhausted, "TooManyTagsException")
	}

	return empty{}, nil
}

// tagMap validates tags and returns them as a map.
func tagMap(tags []tag) (map[string]string, error) {
	if len(tags) == 0 {
		return nil, validate(constraint{
			field: "tags", value: "'[]'", failure: failEmpty,
		})
	}

	out := make(map[string]string, len(tags))

	for i, t := range tags {
		if err := validate(tagKey(i, t.Key), tagValue(i, t.Value)); err != nil {
			return nil, err
		}

		if strings.HasPrefix(strings.ToLower(t.Key), reservedTagPrefix) {
			return nil, &apiError{
				typ: "TagPolicyViolationException",
				msg: "The specified tag is a reserved word and cannot be used: " + t.Key,
			}
		}

		out[t.Key] = *t.Value
	}

	return out, nil
}

func tagKey(i int, key string) constraint {
	c := constraint{field: fmt.Sprintf("tags.%d.member.key", i+1), value: "'" + key + "'"}

	switch {
	case key == "":
		c.failure = failEmpty
	case utf8.RuneCountInString(key) > maxTagKeyLen:
		c.failure = fmt.Sprintf("Member must have length less than or equal to %d", maxTagKeyLen)
	}

	return c
}

func tagValue(i int, value *string) constraint {
	c := constraint{field: fmt.Sprintf("tags.%d.member.value", i+1), value: null}
	if value == nil {
		c.failure = failNull

		return c
	}

	c.value = "'" + *value + "'"

	if utf8.RuneCountInString(*value) > maxTagValueLen {
		c.failure = fmt.Sprintf("Member must have length less than or equal to %d", maxTagValueLen)
	}

	return c
}

func (h *Handler) untagResource(in *untagResourceInput) (any, error) {
	service, code, err := h.quotaFromARN(in.ResourceARN)
	if err != nil {
		return nil, err
	}

	if in.TagKeys == nil {
		return nil, validate(constraint{field: "tagKeys", value: null, failure: failNull})
	}

	if err := h.reg.Untag(service, code, in.TagKeys); err != nil {
		return nil, err
	}

	return empty{}, nil
}
