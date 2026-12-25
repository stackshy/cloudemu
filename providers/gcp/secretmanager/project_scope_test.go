package secretmanager

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func names(t *testing.T, m *Mock, ctx context.Context) []string {
	t.Helper()

	list, err := m.ListSecrets(ctx)
	if err != nil {
		t.Fatalf("ListSecrets: %v", err)
	}

	out := make([]string, 0, len(list))
	for i := range list {
		out = append(out, list[i].ResourceID)
	}

	return out
}

func TestProjectScopedSecrets(t *testing.T) {
	m := newTestMock()
	def := m.opts.ProjectID
	bg := context.Background()
	pb := projectctx.WithProject(bg, "p-b")

	if _, err := m.CreateSecret(bg, driver.SecretConfig{Name: "sec1"}, []byte("a")); err != nil {
		t.Fatalf("create default: %v", err)
	}

	if _, err := m.CreateSecret(pb, driver.SecretConfig{Name: "sec1"}, []byte("b")); err != nil {
		t.Fatalf("create p-b with the same id: %v", err)
	}

	tests := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"unstamped is the default project", bg, "a"},
		{"stamped default project", projectctx.WithProject(bg, def), "a"},
		{"other project", pb, "b"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v, err := m.GetSecretValue(tc.ctx, "sec1", "")
			if err != nil || string(v.Value) != tc.want {
				t.Fatalf("GetSecretValue = %v, %v; want %q", v, err, tc.want)
			}

			if got := names(t, m, tc.ctx); len(got) != 1 {
				t.Fatalf("ListSecrets = %v, want one secret", got)
			}
		})
	}

	if got := names(t, m, projectctx.AllProjects(bg)); len(got) != 2 {
		t.Fatalf("AllProjects ListSecrets = %v, want both", got)
	}

	if err := m.DeleteSecret(pb, "sec1"); err != nil {
		t.Fatalf("delete p-b: %v", err)
	}

	if _, err := m.GetSecret(bg, "sec1"); err != nil {
		t.Fatalf("default secret after p-b delete: %v", err)
	}
}

func TestProjectScopedSecretsConcurrent(t *testing.T) {
	m := newTestMock()

	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			ctx := projectctx.WithProject(context.Background(), fmt.Sprintf("p-%d", i%2))
			_, _ = m.CreateSecret(ctx, driver.SecretConfig{Name: fmt.Sprintf("s%d", i/2)}, []byte("v"))
			_, _ = m.ListSecrets(ctx)
		}(i)
	}

	wg.Wait()

	if got := names(t, m, projectctx.AllProjects(context.Background())); len(got) != 20 {
		t.Fatalf("got %d secrets, want 20", len(got))
	}
}
