package azure

import (
	"context"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestTableSASKeyRangeWithSelect: the key range of a table SAS holds for a
// query that selects neither key, on every page of it.
func TestTableSASKeyRangeWithSelect(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})

	table := storagedriver.AzureContainerKey(storageTestAccount, "mine")
	if err := e.cloud.TableStorage.CreateTable(ctx, table); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"a1", "m1", "m2", "m3", "z1"} {
		if _, err := e.cloud.TableStorage.InsertEntity(ctx, table, key[:1], key[1:], map[string]any{
			"PartitionKey": key[:1], "RowKey": key[1:], "Secret": "S-" + key,
		}); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name string
		keys []string
		top  int32
		want string
	}{
		{"an end only", []string{"epk", "m"}, 0, "S-a1 S-m1 S-m2 S-m3"},
		{"one partition", []string{"spk", "m", "epk", "m"}, 0, "S-m1 S-m2 S-m3"},
		{"one partition in pages", []string{"spk", "m", "epk", "m"}, 1, "S-m1 S-m2 S-m3"},
		{"some rows in pages", []string{"spk", "m", "srk", "2", "epk", "m", "erk", "3"}, 1, "S-m2 S-m3"},
		{"no range", nil, 2, "S-a1 S-m1 S-m2 S-m3 S-z1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token := e.signedQuery(append([]string{"tn", "mine", "sp", "r"}, tt.keys...)...)

			c, err := aztables.NewClientWithNoCredential(e.url()+"mine?"+token,
				&aztables.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions})
			if err != nil {
				t.Fatal(err)
			}

			sel := "Secret"
			opts := &aztables.ListEntitiesOptions{Select: &sel}

			if tt.top > 0 {
				opts.Top = &tt.top
			}

			var got []string

			for pager := c.NewListEntitiesPager(opts); pager.More(); {
				page, err := pager.NextPage(ctx)
				if err != nil {
					t.Fatal(err)
				}

				if tt.top > 0 && (len(page.Entities) == 0 || len(page.Entities) > int(tt.top)) {
					t.Errorf("a page holds %d entities, want 1 to %d", len(page.Entities), tt.top)
				}

				for _, ent := range page.Entities {
					_, after, _ := strings.Cut(string(ent), `"Secret":"`)
					secret, _, _ := strings.Cut(after, `"`)
					got = append(got, secret)
				}
			}

			if s := strings.Join(got, " "); s != tt.want {
				t.Errorf("the query returned %q, want %q", s, tt.want)
			}
		})
	}
}
