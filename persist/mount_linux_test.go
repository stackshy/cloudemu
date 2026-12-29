package persist

import (
	"strings"
	"testing"
)

// TestMountedAt: a file mounted from the file system of its directory has the
// same device (8:1 here), so only its mount point shows it.
func TestMountedAt(t *testing.T) {
	const info = `22 1 8:1 / / rw,relatime - ext4 /dev/sda1 rw
40 22 8:1 /vol/_data /data rw,relatime master:1 - ext4 /dev/sda1 rw
41 40 8:1 /home/me/s.json /data/state.json rw,relatime - ext4 /dev/sda1 rw
42 40 8:1 /home/me/s.json /data/my\040state\134.json rw,relatime - ext4 /dev/sda1 rw
`

	for file, want := range map[string]bool{
		"/data/state.json":      true,
		`/data/my state\.json`:  true,
		"/data/other.json":      false,
		"/data/state.json.d":    false,
		"/home/me/s.json":       false,
		"/data/my\\040state.js": false,
	} {
		if got := mountedAt(strings.NewReader(info), file); got != want {
			t.Errorf("mountedAt(%q) = %v, want %v", file, got, want)
		}
	}

	if !isMount("/proc") {
		t.Error("isMount(/proc) = false, want true")
	}

	if isMount(t.TempDir()) {
		t.Error("isMount of a new directory = true, want false")
	}
}
