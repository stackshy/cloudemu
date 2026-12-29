package servicequotas

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func (h *Handler) listTags(ctx context.Context, in *resourceInput) (any, error) {
	tags, err := h.sq.ListTagsForResource(ctx, in.ResourceARN)
	if err != nil {
		return nil, err
	}

	return &tagsOutput{Tags: convert(tags, func(t *driver.Tag) tag { return tag(*t) })}, nil
}

func (h *Handler) tagResource(ctx context.Context, in *tagResourceInput) (any, error) {
	tags := convert(in.Tags, func(t *tag) driver.Tag { return driver.Tag(*t) })
	if err := h.sq.TagResource(ctx, in.ResourceARN, tags); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) untagResource(ctx context.Context, in *untagResourceInput) (any, error) {
	if err := h.sq.UntagResource(ctx, in.ResourceARN, in.TagKeys); err != nil {
		return nil, err
	}

	return empty{}, nil
}
