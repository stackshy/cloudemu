package driver

import "context"

// GCPRepositoryUpdater replaces the labels of a repository.
type GCPRepositoryUpdater interface {
	UpdateRepository(ctx context.Context, name string, tags map[string]string) (*Repository, error)
}

// GCPTagCreator is packages.tags.create, which refuses a tag that exists.
type GCPTagCreator interface {
	CreateTag(ctx context.Context, repository, digest, tag string) error
}

// GCPTagPatcher is packages.tags.patch. An immutable tag does not move.
type GCPTagPatcher interface {
	PatchTag(ctx context.Context, repository, digest, tag string) error
}

// GCPTagRemover is packages.tags.delete, which keeps the version of the tag.
type GCPTagRemover interface {
	UntagImage(ctx context.Context, repository, digest, tag string) error
}
