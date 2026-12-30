package driver

import "context"

// GCSRewriter is objects.rewrite and objects.copy.
type GCSRewriter interface {
	RewriteObjectGCS(ctx context.Context, req *GCSRewriteRequest) (*GCSRewriteResult, error)
}
