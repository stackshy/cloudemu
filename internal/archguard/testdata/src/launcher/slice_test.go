package launcher

import (
	"os/exec"
	"testing"
)

func TestSliceShape(t *testing.T) {
	args := []string{
		"serve", // want
		"--host", "127.0.0.1",
	}
	args = append(args, "--quiet")

	cmd := exec.Command("/tmp/cloudemu", args...)
	_ = cmd
}
