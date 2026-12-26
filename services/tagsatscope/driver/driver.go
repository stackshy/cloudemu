// Package driver defines the contract for the Azure Tags resource provider
// (Microsoft.Resources/tags/default): the tag set of a scope and the
// Merge/Replace/Delete change of a Tags API patch.
//
// Tags at a scope are Azure-only, so AWS and GCP have no counterpart.
package driver

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// tagsType is the resource type of a tag set.
const tagsType = "/providers/Microsoft.Resources/tags/"

// Op is the operation of a Tags API PATCH (TagsPatchResource.operation).
type Op string

const (
	OpMerge   Op = "Merge"
	OpReplace Op = "Replace"
	OpDelete  Op = "Delete"
)

// TagsAtScope changes the tag sets of scopes and of resources.
//
//cloudemu:primary
type TagsAtScope interface {
	// Apply changes the tag set at a scope and returns the new set.
	Apply(ctx context.Context, scope string, op Op, tags map[string]string) map[string]string
	// ApplyToResource changes the tags a resource holds itself and returns the new set.
	// Changes to one resource take turns. An error of res is returned as it is.
	ApplyToResource(
		ctx context.Context, scope string, op Op, tags map[string]string, res ResourceTags,
	) (map[string]string, error)
	// PurgeResourceGroup drops the tag sets of a resource group and of everything in it.
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// ResourceTags reads and writes the tags of one resource, in whichever
// provider holds it.
type ResourceTags interface {
	Tags(ctx context.Context) (map[string]string, error)
	SetTags(ctx context.Context, tags map[string]string) error
}

// ParseOp reads a PATCH operation in any case. An empty operation is Merge,
// as in ARM; any other unknown one is InvalidArgument.
func ParseOp(s string) (Op, error) {
	for _, op := range []Op{OpMerge, OpReplace, OpDelete} {
		if strings.EqualFold(s, string(op)) {
			return op, nil
		}
	}

	if s == "" {
		return OpMerge, nil
	}

	return "", cerrors.Newf(cerrors.InvalidArgument, "unsupported tags patch operation: %s", s)
}

// CheckScope rejects a scope that is itself a tag set: tags are not a taggable
// resource.
func CheckScope(scopeID string) error {
	if strings.Contains(strings.ToLower("/"+strings.Trim(scopeID, "/")+"/"), strings.ToLower(tagsType)) {
		return cerrors.Newf(cerrors.InvalidArgument, "the scope %q is a tags resource, which does not support tags", scopeID)
	}

	return nil
}
