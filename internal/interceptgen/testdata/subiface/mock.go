// Package subiface returns sessions of another package's interface type.
package subiface

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/interceptgen/testdata/subiface/client"
)

type Mock struct{}

func (m *Mock) Sessions(ctx context.Context) ([]client.Session, error) { return nil, nil }
