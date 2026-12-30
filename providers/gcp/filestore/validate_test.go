package filestore

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

func TestRefusals(t *testing.T) {
	const parent = "projects/demo/locations/us-central1/instances/"

	m := New(config.NewOptions())
	create := func(cfg *driver.InstanceConfig) func() error {
		return func() error {
			_, err := m.CreateInstance(t.Context(), cfg)

			return err
		}
	}
	shares := func(o driver.NFSExport) []driver.FileShare {
		return []driver.FileShare{{NFSExportOptions: []driver.NFSExport{o}}}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "no id", Call: create(&driver.InstanceConfig{Name: parent}), Message: "instanceId query parameter is required"},
		{
			Name: "access mode", Message: "invalid accessMode",
			Call: create(&driver.InstanceConfig{Name: parent + "i", FileShares: shares(driver.NFSExport{AccessMode: "BAD"})}),
		},
		{
			Name: "squash mode", Message: "invalid squashMode",
			Call: create(&driver.InstanceConfig{Name: parent + "i", FileShares: shares(driver.NFSExport{SquashMode: "BAD"})}),
		},
		{
			Name: "network mode", Message: "invalid network mode",
			Call: create(&driver.InstanceConfig{Name: parent + "i", Networks: []driver.Network{{Modes: []string{"BAD"}}}}),
		},
		{
			Name: "connect mode", Message: "invalid connectMode",
			Call: create(&driver.InstanceConfig{Name: parent + "i", Networks: []driver.Network{{ConnectMode: "BAD"}}}),
		},
		{
			Name: "access mode in a patch", Message: "invalid accessMode",
			Call: func() error {
				_, err := m.UpdateInstance(t.Context(), parent+"i", &driver.InstancePatch{
					SetFileShares: true, FileShares: shares(driver.NFSExport{AccessMode: "BAD"}),
				})

				return err
			},
		},
	})
}
