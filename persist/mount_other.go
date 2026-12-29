//go:build !linux

package persist

// isMount reports false: only Linux mounts single files.
func isMount(string) bool { return false }
