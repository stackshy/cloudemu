// archguard:path server/gcp/public_paths.go
package gcp

type other struct{ Service string }

func outside(r other, path string) bool { return r.Service == "storage" || path == "/token" }
