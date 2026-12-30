// archguard:path server/gcp/authorize.go
package gcp

import "strings"

type route struct{ Service string }

func special(r route, path string) bool {
	if r.Service == "storage" { // want
		return true
	}

	switch r.Service { // want
	case "compute":
		return true
	}

	if strings.HasPrefix(path, "/storage/v1/") { // want
		return true
	}

	return path == "Microsoft.Insights" || strings.Contains(path, "/") // want
}
