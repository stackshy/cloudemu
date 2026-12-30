// Package opfixture is a provider package in small, for the tests of the
// operation stage: a Mock with one long-running method, and one method that
// returns its operation itself.
package opfixture

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

//go:generate go run ../../../../internal/interceptgen -dir .

// Service is the service the fixture's operations belong to.
const Service = "widgets"

// WidgetConfig describes a widget to create.
type WidgetConfig struct {
	// Name is required.
	Name string
	// Operation names the operation. The registry refuses a record without a
	// name, so an empty one stands for a provider that describes it wrongly.
	Operation string
	// Small widgets are created at once, without an operation.
	Small bool
	// Kind is the kind the provider gives the operation, empty to leave it to
	// the marker.
	Kind string
}

// Widget is a created widget.
type Widget struct {
	Name string `json:"name"`
}

// Mock is the fixture's provider.
type Mock struct {
	rec       opdriver.Recorder
	described func()
}

// New returns a Mock. rec keeps the operations ImportWidget returns, and
// described is called each time the chain asks which operation a CreateWidget
// call started.
func New(rec opdriver.Recorder, described func()) *Mock {
	return &Mock{rec: rec, described: described}
}

// CreateWidget creates a widget.
//
//cloudemu:operation lro
func (*Mock) CreateWidget(_ context.Context, cfg WidgetConfig) (*Widget, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "widget name is required")
	}

	return &Widget{Name: cfg.Name}, nil
}

// createWidgetOperation describes the operation of a successful CreateWidget.
// A small widget has none.
func (m *Mock) createWidgetOperation(_ context.Context, cfg WidgetConfig, out *Widget) (opdriver.Start, bool) {
	m.described()

	if cfg.Small {
		return opdriver.Start{}, false
	}

	result, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	return opdriver.Start{
		Name: cfg.Operation, Kind: cfg.Kind, Service: Service, Type: "create", Target: out.Name, Result: result,
	}, true
}

// ImportWidget returns its operation, so it records it itself and carries no
// marker.
func (m *Mock) ImportWidget(_ context.Context, cfg WidgetConfig) (*opdriver.Operation, error) {
	op, err := m.rec.Record(opdriver.Start{
		Name: cfg.Operation, Kind: opdriver.KindLRO, Service: Service, Type: "import", Target: cfg.Name,
	})
	if err != nil {
		return nil, err
	}

	return &op, nil
}
