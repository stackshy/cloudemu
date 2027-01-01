package resourceexplorer2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

// The operations below have a form with every member of the API in an optional
// interface of the driver. A driver without it answers with the method of
// driver.ResourceExplorer, a list on one page, and a request with a member that
// method has no place for is refused, not answered as if it asked for less.

// newIndex passes on a client token only to a driver that takes one. It cannot
// refuse the others: the AWS SDKs send a token with every CreateIndex, and it
// changes only the answer to a retry.
func (h *Handler) newIndex(ctx context.Context, in driver.CreateIndexInput) (*driver.Index, error) {
	if c, ok := h.rx.(driver.IndexCreator); ok {
		return c.CreateIndexWithOptions(ctx, in)
	}

	return h.rx.CreateIndex(ctx, in.Tags)
}

func (h *Handler) indexesPage(ctx context.Context, in driver.ListIndexesInput) (indexes []driver.Index, next string, err error) {
	if p, ok := h.rx.(driver.IndexPager); ok {
		return p.ListIndexesPage(ctx, in)
	}

	switch {
	case len(in.Regions) > 0:
		return nil, "", unsupported("Regions")
	case in.Type != "":
		return nil, "", unsupported("Type")
	case paged(in.Page):
		return nil, "", unsupported("MaxResults and NextToken")
	}

	indexes, err = h.rx.ListIndexes(ctx)

	return indexes, "", err
}

func (h *Handler) viewsPage(ctx context.Context, page driver.Page) (arns []string, next string, err error) {
	if p, ok := h.rx.(driver.ViewPager); ok {
		return p.ListViewsPage(ctx, page)
	}

	if paged(page) {
		return nil, "", unsupported("MaxResults and NextToken")
	}

	arns, err = h.rx.ListViews(ctx)

	return arns, "", err
}

func paged(p driver.Page) bool { return p.MaxResults != nil || p.NextToken != "" }

func unsupported(what string) error {
	return cerrors.Newf(cerrors.Unimplemented, "this driver does not support %s", what)
}
