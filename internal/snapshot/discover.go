package snapshot

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Services is a provider's snapshottable services by snapshot key.
type Services map[string]Snapshottable

const (
	// tagName is the struct tag that names a service's snapshot key.
	tagName = "snapshot"
	// globalOption marks a service shared by every region of a provider.
	globalOption = "global"
)

// errDiscover prefixes every error Discover returns.
var errDiscover = errors.New("snapshot discover")

// Discover returns p's fields tagged `snapshot:"<key>[,global]"`. The key
// comes from the tag, not the field name, so renaming a field keeps older
// snapshots restoring. Errors: a Snapshottable field without a tag; a tagged
// field that is nil or whose runtime value is not Snapshottable; two fields
// with one key.
func Discover(p any) (global, regional Services, err error) {
	v, err := providerStruct(p)
	if err != nil {
		return nil, nil, err
	}

	global, regional = Services{}, Services{}
	owner := map[string]string{}
	t := v.Type()

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}

		where := t.String() + "." + f.Name

		key, isGlobal, svc, err := field(&f, v.Field(i), where)
		if err != nil {
			return nil, nil, err
		}

		if svc == nil {
			continue
		}

		if prev, dup := owner[key]; dup {
			return nil, nil, fmt.Errorf("%w: %s and %s share the key %q", errDiscover, prev, where, key)
		}

		owner[key] = where

		if isGlobal {
			global[key] = svc
		} else {
			regional[key] = svc
		}
	}

	return global, regional, nil
}

// providerStruct dereferences p to the provider struct.
func providerStruct(p any) (reflect.Value, error) {
	v := reflect.ValueOf(p)
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}, fmt.Errorf("%w: nil provider %T", errDiscover, p)
		}

		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		return reflect.Value{}, fmt.Errorf("%w: %T is not a provider struct", errDiscover, p)
	}

	return v, nil
}

// field returns the key and service of one exported field. A nil service and
// no error means the field is not a service.
func field(f *reflect.StructField, fv reflect.Value, where string) (key string, isGlobal bool, svc Snapshottable, err error) {
	svc = service(fv)

	tag, tagged := f.Tag.Lookup(tagName)
	if !tagged {
		if svc != nil || f.Type.Implements(snapshottableType) {
			return "", false, nil, fmt.Errorf("%w: %s is Snapshottable but has no %s tag", errDiscover, where, tagName)
		}

		return "", false, nil, nil
	}

	key, opt, _ := strings.Cut(tag, ",")

	switch {
	case key == "":
		return "", false, nil, fmt.Errorf("%w: %s has an empty %s key", errDiscover, where, tagName)
	case opt != "" && opt != globalOption:
		return "", false, nil, fmt.Errorf("%w: %s has an unknown %s option %q", errDiscover, where, tagName, opt)
	case svc == nil:
		return "", false, nil, fmt.Errorf("%w: %s is tagged %q but is nil or not Snapshottable", errDiscover, where, key)
	}

	return key, opt == globalOption, svc, nil
}

//nolint:gochecknoglobals // the interface type, computed once.
var snapshottableType = reflect.TypeFor[Snapshottable]()

// service returns the Snapshottable behind a field, or nil when the field is
// nil (including a nil pointer inside an interface) or not Snapshottable.
func service(fv reflect.Value) Snapshottable {
	for fv.Kind() == reflect.Interface {
		if fv.IsNil() {
			return nil
		}

		fv = fv.Elem()
	}

	if fv.Kind() == reflect.Pointer && fv.IsNil() {
		return nil
	}

	s, _ := fv.Interface().(Snapshottable)

	return s
}
