package servicequotas

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func (h *Handler) listTags(ctx context.Context, in *resourceInput) (any, error) {
	tagger, err := capability[driver.Tagger](h, "ListTagsForResource")
	if err != nil {
		return nil, err
	}

	tags, err := tagger.ListTagsForResource(ctx, in.ResourceARN)
	if err != nil {
		return nil, err
	}

	return &tagsOutput{Tags: convert(tags, func(t *driver.Tag) tag { return tag(*t) })}, nil
}

func (h *Handler) tagResource(ctx context.Context, in *tagResourceInput) (any, error) {
	tagger, err := capability[driver.Tagger](h, "TagResource")
	if err != nil {
		return nil, err
	}

	tags := convert(in.Tags, func(t *tag) driver.Tag { return driver.Tag(*t) })
	if err := tagger.TagResource(ctx, in.ResourceARN, tags); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) untagResource(ctx context.Context, in *untagResourceInput) (any, error) {
	tagger, err := capability[driver.Tagger](h, "UntagResource")
	if err != nil {
		return nil, err
	}

	if err := tagger.UntagResource(ctx, in.ResourceARN, in.TagKeys); err != nil {
		return nil, err
	}

	return empty{}, nil
}
