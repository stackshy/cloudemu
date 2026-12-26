package cloudrun

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// The API runs every task to the end, so only the finished states show up
// through a client; this covers the spelling of the others.
func TestRunningState(t *testing.T) {
	for state, want := range map[string]string{
		"Pending": "Pending", "Running": "Running", "Succeeded": "Succeeded", "Failed": "Failed", "Canceled": "Cancelled",
	} {
		if got := runningState(&driver.Task{State: state}); got != want {
			t.Errorf("runningState(%s) = %q, want %q", state, got, want)
		}
	}
}

func TestMatchesSelector(t *testing.T) {
	labels := map[string]string{"app": "web", "tier": "front"}

	for selector, want := range map[string]bool{
		"":                                true,
		" , ":                             true,
		"app=web":                         true,
		"app == web , tier = front":       true,
		"app=web,tier=back":               false,
		"app!=web":                        false,
		"missing!=x":                      true,
		"app":                             true,
		"missing":                         false,
		"app in (api, web)":               true,
		"app in (api)":                    false,
		"missing in (web)":                false,
		"app notin (api,db)":              true,
		"app notin (api,web)":             false,
		"missing notin (web)":             true,
		"app in (api,web),tier=back":      false,
		"tier in (front),app notin (web)": false,
	} {
		if got := matchesSelector(labels, selector); got != want {
			t.Errorf("matchesSelector(%q) = %v, want %v", selector, got, want)
		}
	}
}
