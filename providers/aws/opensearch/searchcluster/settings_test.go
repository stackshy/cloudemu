package searchcluster

import (
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

func TestNullSettings(t *testing.T) {
	c, _ := newTestCluster(t)
	mustIndex(t, c, "i", `{"settings":{"number_of_shards":null,"index":{"number_of_replicas":null,"refresh_interval":null,"sort.field":null}}}`)

	desc, err := c.GetIndex("i", IndexParts{Settings: true}, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(desc)
	got := string(raw)

	if !strings.Contains(got, `"number_of_shards":"5"`) || !strings.Contains(got, `"number_of_replicas":"1"`) || strings.Contains(got, "refresh") {
		t.Fatalf("settings = %s, want the defaults", got)
	}

	if err := c.PutSettings("i", []byte(`{"index.blocks.read_only_allow_delete":null}`), ResolveOptions{}); err != nil {
		t.Fatalf("resetting a setting that is never set: %v", err)
	}

	err = c.PutSettings("i", []byte(`{"index.blocks.read_only":true}`), ResolveOptions{})
	wantError(t, err, cerrors.Unimplemented, driver.TypeUnsupported)
	wantError(t, c.CreateIndex("j", []byte(`{"settings":{"index.uuid":null}}`)), cerrors.InvalidArgument, driver.TypeIllegalArgument)
}
