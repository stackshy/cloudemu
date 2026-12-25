//go:build unix

package main

import (
	"maps"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestDockerDocumentedCommands runs every docker run command the docs show for
// the cloudemu image (testdata/docker_commands.txt, which
// TestGuardDocumentedDockerCommands keeps complete) on the plain image and the
// engines image, with every listener port published, and checks from the host
// that each listener the command selects answers: AWS, GCP and OCI over HTTP,
// Azure and Kubernetes over HTTPS. Before #2027 the engines image took "serve"
// as an argument and ignored every flag after it, so it listened on 127.0.0.1
// inside the container and without OCI.
func TestDockerDocumentedCommands(t *testing.T) {
	cmds, err := servetest.DockerCommands()
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range cmds {
		for _, kind := range c.ImageKinds() {
			t.Run(kind+"/"+c.Name(), func(t *testing.T) {
				ctr := servetest.StartDockerCommand(t, servetest.LegOther, kind, c)
				if len(ctr.URL) == 0 {
					t.Fatalf("%q selects no listener", c.Line())
				}

				errs := ctr.Answers(t.Context())
				for _, cloud := range slices.Sorted(maps.Keys(errs)) {
					t.Errorf("%s listener %s: %v", cloud, ctr.URL[cloud], errs[cloud])
				}
			})
		}
	}
}
