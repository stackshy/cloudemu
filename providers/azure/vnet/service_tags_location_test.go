package vnet

import (
	"context"
	"reflect"
	"testing"
)

func TestServiceTagsDoNotDependOnTheLocation(t *testing.T) {
	var m Mock

	east, err := m.ListServiceTags(context.Background(), "eastus")
	if err != nil {
		t.Fatalf("eastus: %v", err)
	}

	west, err := m.ListServiceTags(context.Background(), "westus")
	if err != nil {
		t.Fatalf("westus: %v", err)
	}

	if !reflect.DeepEqual(east, west) {
		t.Errorf("the location filters the tags: %v and %v", east, west)
	}
}
