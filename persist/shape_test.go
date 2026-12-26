package persist_test

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/persist"
)

const freshVPCs = `{"vpcs":{"vpc-1":{"cidr":"172.31.0.0/16","default":true,"tags":{"Name":"a"}}},"azs":["a","b"]}`

func shape(s string) string { return persist.Shape(json.RawMessage(s)) }

func TestShapeCountsElements(t *testing.T) {
	for name, changed := range map[string]string{
		"a resource more":   `{"vpcs":{"vpc-1":{"cidr":"172.31.0.0/16","default":true,"tags":{"Name":"a"}},"vpc-2":{}},"azs":["a","b"]}`,
		"a tag more":        `{"vpcs":{"vpc-1":{"cidr":"172.31.0.0/16","default":true,"tags":{"Name":"a","x":"y"}}},"azs":["a","b"]}`,
		"a list entry less": `{"vpcs":{"vpc-1":{"cidr":"172.31.0.0/16","default":true,"tags":{"Name":"a"}}},"azs":["a"]}`,
		"another type":      `{"vpcs":{"vpc-1":{"cidr":null,"default":true,"tags":{"Name":"a"}}},"azs":["a","b"]}`,
		"no JSON":           `{`,
	} {
		if shape(changed) == shape(freshVPCs) {
			t.Errorf("%s: the shape did not change: %s", name, shape(changed))
		}
	}
}

// TestShapeIgnoresLeafValues: ids, times and other values differ between two
// fresh providers, so they do not count. The price is the known limit in
// docs/persistence.md: a renamed tag value in a default resource is not seen.
func TestShapeIgnoresLeafValues(t *testing.T) {
	const other = `{"azs":["b","c"],"vpcs":{"vpc-9":{"cidr":"10.0.0.0/8","default":false,"tags":{"Name":"renamed"}}}}`

	if got, want := shape(other), shape(freshVPCs); got != want {
		t.Fatalf("shape = %s, want %s", got, want)
	}
}
