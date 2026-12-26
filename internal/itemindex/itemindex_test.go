package itemindex

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func testConfig() *driver.TableConfig {
	return &driver.TableConfig{
		Name: "t", PartitionKey: "pk", SortKey: "sk",
		GSIs: []driver.GSIConfig{{Name: "by-grp", PartitionKey: "grp", SortKey: "rank"}},
		LSIs: []driver.LSIConfig{{Name: "by-rank", SortKey: "rank"}},
	}
}

func keyOf(it map[string]any) string { return fmt.Sprintf("%v:%v", it["pk"], it["sk"]) }

// testItems holds items of two partitions. d has no sort order of its own:
// its partition key is missing.
func testItems() *memstore.Store[map[string]any] {
	s := NewItems[map[string]any](Views(testConfig()))

	for _, it := range []map[string]any{
		{"id": "a", "pk": "p", "sk": 2, "grp": "g", "rank": 1},
		{"id": "b", "pk": "p", "sk": 10, "grp": "g", "rank": 1},
		{"id": "c", "pk": 7, "sk": 1, "grp": "g", "rank": 0},
		{"id": "d", "sk": 1},
		{"id": "e", "pk": "p", "sk": "x", "rank": 0},
	} {
		s.Set(keyOf(it), it)
	}

	return s
}

func ids(items []map[string]any) string {
	out := ""
	for _, it := range items {
		out += fmt.Sprint(it["id"])
	}

	return out
}

func TestReadOrders(t *testing.T) {
	tests := []struct {
		name, view string
		partition  any
		desc       bool
		want       string
	}{
		{"table", "", nil, false, "cabed"},
		{"partition", "", "p", false, "abe"},
		{"partition backward", "", "p", true, "eba"},
		{"global index leaves out items without its key", "by-grp", "g", false, "cab"},
		{"local index", "by-rank", "p", false, "eab"},
	}

	for _, tt := range tests {
		for limit := range 6 {
			t.Run(fmt.Sprintf("%s/%d", tt.name, limit), func(t *testing.T) {
				view, ok := Named(testConfig(), tt.view)
				require.True(t, ok)

				p := Page{
					View: view, Desc: tt.desc, Limit: limit, KeyFields: view.Fields, ItemKey: keyOf,
					Keep: func(map[string]any) bool { return true },
				}
				if tt.partition != nil {
					p.Prefix = Key(tt.partition)
				}

				s, got, gotByKey := testItems(), "", ""

				for range 6 {
					res, err := Read(s, &p)
					require.NoError(t, err)
					require.Len(t, res.Items, res.Count)

					got += ids(res.Items)
					if p.Token = res.NextPageToken; p.Token == "" {
						require.Nil(t, res.LastEvaluatedKey)
						break
					}
				}

				for range 6 {
					res, err := Read(s, &p)
					require.NoError(t, err)

					gotByKey += ids(res.Items)
					if p.StartKey = res.LastEvaluatedKey; p.StartKey == nil {
						break
					}

				}

				assert.Equal(t, tt.want, got, "by token")
				assert.Equal(t, tt.want, gotByKey, "by key")
			})
		}
	}
}

func TestReadReturnsCopies(t *testing.T) {
	s := testItems()

	res, err := Read(s, &Page{View: Table(testConfig()), Keep: func(map[string]any) bool { return true }})
	require.NoError(t, err)

	res.Items[0]["id"] = "changed"

	it, _ := s.Get("7:1")
	assert.Equal(t, "c", it["id"])
}

// TestReadStart covers the start keys a caller may send: one of an item that
// is gone, one with the table keys alone, and the ones no page returned.
func TestReadStart(t *testing.T) {
	grp, _ := Named(testConfig(), "by-grp")
	table := Table(testConfig())

	tests := []struct {
		name    string
		view    View
		prefix  string
		key     map[string]any
		token   string
		want    string
		invalid bool
	}{
		{name: "gone item", view: table, prefix: Key("p"), key: map[string]any{"pk": "p", "sk": 3}, want: "be"},
		{name: "table keys on an index", view: grp, prefix: Key("g"), key: map[string]any{"pk": "p", "sk": 2}, want: "b"},
		{name: "table keys of no item", view: grp, prefix: Key("g"), key: map[string]any{"pk": "p", "sk": 3}, invalid: true},
		{name: "item outside the index", view: grp, prefix: Key("g"), key: map[string]any{"pk": "p", "sk": "x"}, invalid: true},
		{name: "other partition", view: table, prefix: Key("p"), key: map[string]any{"pk": "q", "sk": 1}, invalid: true},
		{name: "garbage token", view: table, token: "zzz", invalid: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := Read(testItems(), &Page{
				View: tt.view, Prefix: tt.prefix, StartKey: tt.key, Token: tt.token, KeyFields: tt.view.Fields, ItemKey: keyOf,
				Keep: func(map[string]any) bool { return true },
			})
			if tt.invalid {
				assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, ids(res.Items))
		})
	}

	// A token names its view.
	first, err := Read(testItems(), &Page{View: grp, Prefix: Key("g"), Limit: 1, Keep: func(map[string]any) bool { return true }})
	require.NoError(t, err)

	_, err = Read(testItems(), &Page{View: table, Token: first.NextPageToken, Keep: func(map[string]any) bool { return true }})
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
}

func TestNamedUnknown(t *testing.T) {
	_, ok := Named(testConfig(), "nope")
	assert.False(t, ok)
}
