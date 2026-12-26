package containers

import (
	"errors"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Held returns the ARM id of the first record of s in the resource group of
// in, or "". provider and kind are the type of the record, such as
// "Microsoft.Kusto" and "clusters", and where returns the group and the name of
// one.
func Held[T any](
	s interface{ SortedValues() []*T }, in scope.Scope, provider, kind string, where func(*T) (scope.Scope, string),
) string {
	for _, v := range s.SortedValues() {
		if at, name := where(v); at.InResourceGroup(in.Subscription, in.ResourceGroup) {
			return idgen.AzureID(in.Subscription, in.ResourceGroup, provider, kind, name)
		}
	}

	return ""
}

// HeldValue is Held for a store that keeps its records by value.
func HeldValue[T any](
	s interface{ SortedValues() []T }, in scope.Scope, provider, kind string, where func(*T) (scope.Scope, string),
) string {
	values := s.SortedValues()
	for i := range values {
		if at, name := where(&values[i]); at.InResourceGroup(in.Subscription, in.ResourceGroup) {
			return idgen.AzureID(in.Subscription, in.ResourceGroup, provider, kind, name)
		}
	}

	return ""
}

// DeleteEach deletes every item, also after one fails, and returns the errors.
// An item that is gone already is no error.
func DeleteEach[T any](items []T, del func(*T) error) error {
	var errs []error

	for i := range items {
		if err := del(&items[i]); err != nil && !cerrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}
