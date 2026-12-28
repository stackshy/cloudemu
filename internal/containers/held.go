package containers

import (
	"errors"
	"strings"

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

// HeldByCompartment returns the id of the first record of s in the OCI
// compartment of in, or "". where returns the scope and the id of one.
func HeldByCompartment[T any](s interface{ SortedValues() []T }, in scope.Scope, where func(T) (scope.Scope, string)) string {
	filter := scope.Scope{Compartment: in.Compartment}

	for _, v := range s.SortedValues() {
		if at, id := where(v); at.Matches(filter) {
			return id
		}
	}

	return ""
}

// KeyInCompartment returns the first key of s whose scope is the OCI compartment
// of in, or "".
func KeyInCompartment(s interface{ All() map[string]scope.Scope }, in scope.Scope) string {
	filter, first := scope.Scope{Compartment: in.Compartment}, ""

	for id, at := range s.All() {
		if at.Matches(filter) && (first == "" || id < first) {
			first = id
		}
	}

	return first
}

// InProject reports whether key names something in the GCP project: the project
// itself, a resource name ("projects/{project}/...") or a key that starts with
// the project and a separator.
func InProject(key, project string) bool {
	rest, ok := strings.CutPrefix(strings.TrimPrefix(key, "projects/"), project)

	return ok && project != "" && (rest == "" || strings.ContainsRune("/ \x00", rune(rest[0])))
}

// DeleteProjectKeys deletes the records of the GCP project from every store.
func DeleteProjectKeys(project string, stores ...interface {
	Keys() []string
	Delete(key string) bool
}) {
	for _, s := range stores {
		for _, key := range s.Keys() {
			if InProject(key, project) {
				s.Delete(key)
			}
		}
	}
}
