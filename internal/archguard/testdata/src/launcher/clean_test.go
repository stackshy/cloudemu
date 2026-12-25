package launcher

import (
	"os/exec"
	"testing"
)

// None of these start serve by hand.
func TestCleanShapes(t *testing.T) {
	t.Run("serve", func(t *testing.T) {})

	cmd := exec.Command("/tmp/cloudemu", "version")
	_ = cmd

	args := []string{"--providers", "serve"}
	_ = args

	modes := map[string]string{"serve": "binary"}
	_ = modes

	_ = exec.Command("serve")
}
