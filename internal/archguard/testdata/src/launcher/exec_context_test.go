package launcher

import (
	"context"
	osexec "os/exec"
	"testing"
)

func TestExecContextShape(t *testing.T) {
	cmd := osexec.CommandContext(context.Background(), "/tmp/cloudemu", "serve") // want
	_ = cmd
}
