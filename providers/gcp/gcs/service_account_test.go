package gcs

import (
	"context"
	"testing"
)

func TestServiceAccountEmail(t *testing.T) {
	got, err := newTestMock().ServiceAccountEmailGCS(context.Background(), "demo")
	if want := "service-123456789012@gs-project-accounts.iam.gserviceaccount.com"; err != nil || got != want {
		t.Errorf("service account = %q, %v, want %q", got, err, want)
	}
}
