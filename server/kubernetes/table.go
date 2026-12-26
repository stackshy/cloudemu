package kubernetes

import (
	"encoding/json"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/duration"
)

// tableProjector renders one kind into `kubectl get` columns.
type tableProjector struct {
	columns []metav1.TableColumnDefinition
	// cells returns the row values for one object, in column order. age is the
	// object's creationTimestamp-relative age, precomputed from the cluster clock
	// so it is deterministic under a FakeClock.
	cells func(u *unstructured.Unstructured, age string) []any
	// cellsAt is an optional clock-aware variant used by kinds whose columns are
	// relative to a timestamp other than creationTimestamp (Events render "Last
	// Seen"/"First Seen" from lastTimestamp/firstTimestamp). When set it takes
	// precedence over cells. nowUnixNano is the cluster clock, so output stays
	// deterministic under a FakeClock.
	cellsAt func(u *unstructured.Unstructured, nowUnixNano int64) []any
}

const (
	tableGroup      = "meta.k8s.io"
	tableAPIVersion = tableGroup + "/v1"
	kindTable       = "Table"
	// listSuffix ends the kind of a list of objects.
	listSuffix = "List"
	// includeObject modes for a Table response (metav1.TableOptions.IncludeObject).
	includeObjectMetadata = "Metadata"
	includeObjectNone     = "None"
)

// listTable renders a list as a Table. A list it cannot convert stays a
// plain list: never 500 a `kubectl get`.
func listTable(list any, view *tableView, at time.Time) any {
	ul, err := asUnstructuredList(list)
	if err != nil {
		return list
	}

	kind := strings.TrimSuffix(ul.GetKind(), listSuffix)
	table := &metav1.Table{
		TypeMeta: metav1.TypeMeta{Kind: kindTable, APIVersion: tableAPIVersion},
		ListMeta: metav1.ListMeta{
			ResourceVersion: ul.GetResourceVersion(),
			Continue:        ul.GetContinue(),
		},
		ColumnDefinitions: view.proj.columns,
	}

	for i := range ul.Items {
		item := &ul.Items[i]
		item.SetAPIVersion(ul.GetAPIVersion())
		item.SetKind(kind)
		table.Rows = append(table.Rows, view.row(item, at))
	}

	return table
}

// objectTable renders one object as a one-row Table.
func objectTable(obj any, view *tableView, at time.Time) any {
	u, err := asUnstructured(obj)
	if err != nil {
		return obj
	}

	return &metav1.Table{
		TypeMeta:          metav1.TypeMeta{Kind: kindTable, APIVersion: tableAPIVersion},
		ListMeta:          metav1.ListMeta{ResourceVersion: u.GetResourceVersion()},
		ColumnDefinitions: view.proj.columns,
		Rows:              []metav1.TableRow{view.row(u, at)},
	}
}

// tableView is how a client asked to see the objects of one kind: its columns
// and what each row embeds.
type tableView struct {
	proj *tableProjector
	mode string
}

// row builds one Table row: the projected cells plus the embedded object
// (full object, PartialObjectMetadata, or nothing) per the includeObject mode.
// at is the cluster's time, so ages are deterministic under a FakeClock.
func (v *tableView) row(u *unstructured.Unstructured, at time.Time) metav1.TableRow {
	now := at.UnixNano()

	var cells []any
	if v.proj.cellsAt != nil {
		cells = v.proj.cellsAt(u, now)
	} else {
		cells = v.proj.cells(u, ageOf(u, now))
	}

	row := metav1.TableRow{Cells: cells}

	switch v.mode {
	case includeObjectNone:
		// no object embedded
	case includeObjectMetadata:
		row.Object = runtime.RawExtension{Object: partialObjectMetadata(u)}
	default:
		row.Object = runtime.RawExtension{Object: u}
	}

	return row
}

// partialObjectMetadata projects an object down to the meta.k8s.io
// PartialObjectMetadata shape a Table row carries when includeObject=Metadata.
func partialObjectMetadata(u *unstructured.Unstructured) *metav1.PartialObjectMetadata {
	pom := &metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{Kind: "PartialObjectMetadata", APIVersion: tableAPIVersion},
	}

	if meta, ok := u.Object[keyMetadata]; ok {
		if b, err := json.Marshal(map[string]any{keyMetadata: meta}); err == nil {
			_ = json.Unmarshal(b, pom)
		}
	}

	return pom
}

// asUnstructuredList coerces a typed *…List or an *unstructured.UnstructuredList
// into an UnstructuredList so the Table projector can read items uniformly.
func asUnstructuredList(list any) (*unstructured.UnstructuredList, error) {
	if ul, ok := list.(*unstructured.UnstructuredList); ok {
		return ul, nil
	}

	b, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}

	ul := &unstructured.UnstructuredList{}
	if err := ul.UnmarshalJSON(b); err != nil {
		return nil, err
	}

	return ul, nil
}

// asUnstructured coerces a single typed or unstructured object into an
// *unstructured.Unstructured.
func asUnstructured(obj any) (*unstructured.Unstructured, error) {
	switch u := obj.(type) {
	case *unstructured.Unstructured:
		return u, nil
	case unstructured.Unstructured:
		// A value's MarshalJSON (pointer receiver) would not run below.
		return &u, nil
	}

	b, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}

	u := &unstructured.Unstructured{}
	if err := u.UnmarshalJSON(b); err != nil {
		return nil, err
	}

	return u, nil
}

// ageOf renders an object's creationTimestamp-relative age (kubectl's AGE
// column). nowUnixNano is the cluster clock's current time so the value is
// deterministic under a FakeClock.
func ageOf(u *unstructured.Unstructured, nowUnixNano int64) string {
	ct := u.GetCreationTimestamp()
	if ct.IsZero() {
		return cellUnknown
	}

	d := nowUnixNano - ct.UnixNano()
	if d < 0 {
		d = 0
	}

	return duration.HumanDuration(time.Duration(d))
}

// ageSince renders the human-readable age between an RFC3339 timestamp string
// and now. Used by the Event projector's Last Seen / First Seen columns, which
// are relative to lastTimestamp / firstTimestamp rather than creationTimestamp.
func ageSince(tsStr string, nowUnixNano int64) string {
	if tsStr == "" {
		return cellUnknown
	}

	t, err := time.Parse(time.RFC3339, tsStr)
	if err != nil {
		return cellUnknown
	}

	d := nowUnixNano - t.UnixNano()
	if d < 0 {
		d = 0
	}

	return duration.HumanDuration(time.Duration(d))
}
