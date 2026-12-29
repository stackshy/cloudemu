package launcher

import (
	"os/exec"
	"testing"
)

func TestExecShape(t *testing.T) {
	cmd := exec.Command("/tmp/cloudemu", "serve", "--aws-port", "4566") // want
	_ = cmd
}
