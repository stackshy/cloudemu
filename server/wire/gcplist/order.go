package gcplist

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Order is an orderBy value a Compute Engine list accepts. The zero value is
// the list's own key order, which is by name for all but a few lists.
type Order string

// Google documents name and "creationTimestamp desc"
// (https://cloud.google.com/compute/docs/reference/rest/v1/networks/list).
// orderNameDesc is accepted on top of them.
const (
	orderName        Order = "name"
	orderNameDesc    Order = "name desc"
	orderCreatedDesc Order = "creationTimestamp desc"
)

// sortableTime is RFC 3339 in UTC with a fixed width, so that times compare as
// strings.
const sortableTime = "2006-01-02T15:04:05.000000000Z"

// ErrInvalidOrderBy reports an orderBy the list cannot sort by.
var ErrInvalidOrderBy = errors.New("must be 'name', 'name desc' or 'creationTimestamp desc'")

func parseOrder(raw string) (Order, error) {
	switch o := Order(raw); o {
	case "", orderName, orderNameDesc, orderCreatedDesc:
		return o, nil
	default:
		return "", fmt.Errorf("invalid value for field 'orderBy': '%s': %w", raw, ErrInvalidOrderBy)
	}
}

func (o Order) descending() bool {
	return o == orderNameDesc || o == orderCreatedDesc
}

// sortKey returns what o compares item by. It ends with key, the list's own
// unique key, so that equal names or times keep one order across pages.
func (o Order) sortKey(item any, key string) string {
	if o == "" {
		return key
	}

	fields := orderFields(item)

	if o == orderCreatedDesc {
		return fields.created() + "\x00" + key
	}

	return fields.Name + "\x00" + key
}

// itemFields are the fields of an item's JSON wire form that orderBy sorts by.
// An operation reports its creation as insertTime.
type itemFields struct {
	Name              string `json:"name"`
	CreationTimestamp string `json:"creationTimestamp"`
	InsertTime        string `json:"insertTime"`
}

// orderFields reads the fields from item. One that does not encode has none and
// sorts as the smallest.
func orderFields(item any) itemFields {
	var f itemFields

	raw, err := json.Marshal(item)
	if err != nil {
		return itemFields{}
	}

	if err := json.Unmarshal(raw, &f); err != nil {
		return itemFields{}
	}

	return f
}

// created returns the creation time as a sortable string, or "" when the item
// has none.
func (f itemFields) created() string {
	raw := f.CreationTimestamp
	if raw == "" {
		raw = f.InsertTime
	}

	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return ""
	}

	return t.UTC().Format(sortableTime)
}
