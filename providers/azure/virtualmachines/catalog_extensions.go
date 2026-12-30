package virtualmachines

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureVMExtensionImages = (*Mock)(nil)

// extensionImage is one extension type of a publisher with its published
// versions, oldest first.
type extensionImage struct {
	typ      driver.AzureExtensionImage
	versions []string
}

// Extension publishers cloudemu models.
const (
	extPublisherAzure       = "Microsoft.Azure.Extensions"
	extPublisherCompute     = "Microsoft.Compute"
	extPublisherMonitor     = "Microsoft.Azure.Monitor"
	extPublisherDependency  = "Microsoft.Azure.Monitoring.DependencyAgent"
	extPublisherDiagnostics = "Microsoft.Azure.Diagnostics"
	extPublisherOSTC        = "Microsoft.OSTCExtensions"
	extPublisherCPlat       = "Microsoft.CPlat.Core"
	extPublisherGuestConfig = "Microsoft.GuestConfiguration"
	extPublisherPowershell  = "Microsoft.Powershell"
	extRoleIaaS             = "IaaS"
)

// extensionCatalog is the static VM extension image catalog: the common
// publishers and types the az CLI and Terraform resolve when no extension
// version is pinned.
//
//nolint:gochecknoglobals,goconst // static lookup table; version numbers repeat across extension types
var extensionCatalog = []extensionImage{
	{driver.AzureExtensionImage{Publisher: extPublisherAzure, Type: "CustomScript", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"2.0.0", "2.0.1", "2.0.2", "2.0.3", "2.0.4", "2.0.5", "2.0.6", "2.0.7",
			"2.1.0", "2.1.1", "2.1.2", "2.1.3", "2.1.4", "2.1.5", "2.1.6", "2.1.7", "2.1.8", "2.1.9", "2.1.10"}},
	{driver.AzureExtensionImage{Publisher: extPublisherCompute, Type: "CustomScriptExtension", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: true},
		[]string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5", "1.6", "1.7", "1.8", "1.9", "1.10", "1.10.1", "1.10.2",
			"1.10.3", "1.10.4", "1.10.5", "1.10.6", "1.10.7", "1.10.8", "1.10.9", "1.10.10", "1.10.11", "1.10.12",
			"1.10.13", "1.10.14", "1.10.15"}},
	{driver.AzureExtensionImage{Publisher: extPublisherCompute, Type: "VMAccessAgent", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"2.0", "2.4.0", "2.4.1", "2.4.2", "2.4.3", "2.4.4", "2.4.5", "2.4.6", "2.4.7", "2.5.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherCompute, Type: "BGInfo", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"2.1", "2.2", "2.2.1", "2.2.2", "2.2.3", "2.2.4"}},
	{driver.AzureExtensionImage{Publisher: extPublisherOSTC, Type: "VMAccessForLinux", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"1.0", "1.4.0.0", "1.4.0.1", "1.4.0.2", "1.4.0.3", "1.4.0.4", "1.4.0.5", "1.5.0.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherOSTC, Type: "LinuxDiagnostic", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"2.3.9021", "2.3.9023", "2.3.9025", "2.3.9027", "2.3.9029",
			"3.0.113", "3.0.114", "3.0.115", "3.0.116", "3.0.117", "3.0.118", "3.0.119", "3.0.120", "3.0.121", "3.0.122"}},
	{driver.AzureExtensionImage{Publisher: extPublisherOSTC, Type: "CustomScriptForLinux", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"1.4.0.0", "1.4.0.1", "1.5.0.0", "1.5.1.0", "1.5.2.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherDiagnostics, Type: "IaaSDiagnostics", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"1.5.5.0", "1.5.6.0", "1.5.7.0", "1.5.8.0", "1.5.9.0", "1.5.10.0", "1.5.11.0", "1.5.12.0",
			"1.5.13.0", "1.5.14.0", "1.5.15.0", "1.5.16.0", "1.5.17.0", "1.5.18.0", "1.5.19.0", "1.5.20.0",
			"1.5.21.0", "1.5.22.0", "1.5.23.0", "1.5.24.0", "1.5.25.0", "1.5.26.0", "1.5.27.0", "1.5.28.0",
			"1.5.29.0", "1.5.30.0", "1.5.31.0", "1.5.32.0", "1.5.33.0", "1.5.34.0", "1.5.35.0", "1.5.36.0",
			"1.5.37.0", "1.5.38.0", "1.5.39.0", "1.5.40.0", "1.5.41.0", "1.5.42.0", "1.5.43.0", "1.5.44.0",
			"1.5.45.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherMonitor, Type: "AzureMonitorLinuxAgent", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: true},
		[]string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5", "1.6", "1.7", "1.8", "1.9", "1.10", "1.11", "1.12",
			"1.13", "1.14", "1.15", "1.16", "1.17", "1.18", "1.19", "1.20", "1.21", "1.22", "1.23", "1.24",
			"1.25", "1.26", "1.27", "1.28", "1.29", "1.30", "1.31", "1.32", "1.33", "1.34"}},
	{driver.AzureExtensionImage{Publisher: extPublisherMonitor, Type: "AzureMonitorWindowsAgent", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: true},
		[]string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5", "1.6", "1.7", "1.8", "1.9", "1.10", "1.11", "1.12",
			"1.13", "1.14", "1.15", "1.16", "1.17", "1.18", "1.19", "1.20", "1.21", "1.22", "1.23", "1.24",
			"1.25", "1.26", "1.27"}},
	{driver.AzureExtensionImage{Publisher: extPublisherDependency, Type: "DependencyAgentLinux", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"5.1.0.0", "5.1.1.0", "5.2.0.0", "5.2.1.0", "5.3.0.0", "5.4.0.0", "5.5.0.0", "5.6.0.0",
			"5.7.0.0", "5.8.0.0", "5.9.0.0", "5.10.0.0", "5.11.0.0", "5.12.0.0", "5.13.0.0", "5.14.0.0",
			"5.15.0.0", "5.16.0.0", "5.17.0.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherDependency, Type: "DependencyAgentWindows", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"5.1.0.0", "5.1.1.0", "5.2.0.0", "5.2.1.0", "5.3.0.0", "5.4.0.0", "5.5.0.0", "5.6.0.0",
			"5.7.0.0", "5.8.0.0", "5.9.0.0", "5.10.0.0", "5.11.0.0", "5.12.0.0", "5.13.0.0", "5.14.0.0",
			"5.15.0.0", "5.16.0.0", "5.17.0.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherCPlat, Type: "RunCommandLinux", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: true},
		[]string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0", "1.7.0", "1.8.0", "1.9.0",
			"1.10.0", "1.11.0", "1.12.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherCPlat, Type: "RunCommandWindows", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: true},
		[]string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0", "1.7.0", "1.8.0", "1.9.0",
			"1.10.0", "1.11.0", "1.12.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherGuestConfig, Type: "ConfigurationforLinux", OSType: osLinux, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"1.0.0.0", "1.0.1.0", "1.0.2.0", "1.0.3.0", "1.0.4.0", "1.0.5.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherGuestConfig, Type: "ConfigurationforWindows", OSType: osWindows,
		ComputeRole: extRoleIaaS, VMScaleSetEnabled: true, SupportsMultipleExtensions: false},
		[]string{"1.0.0.0", "1.0.1.0", "1.0.2.0", "1.0.3.0", "1.0.4.0", "1.0.5.0"}},
	{driver.AzureExtensionImage{Publisher: extPublisherPowershell, Type: "DSC", OSType: osWindows, ComputeRole: extRoleIaaS,
		VMScaleSetEnabled: true, SupportsMultipleExtensions: true},
		[]string{"2.19", "2.70", "2.71", "2.72", "2.73", "2.75", "2.76", "2.77", "2.78", "2.80", "2.83"}},
}

// extensionImageNotFound is the answer for an unknown extension catalog entry,
// naming the missing part.
func extensionImageNotFound(what, name string) error {
	return cerrors.Newf(cerrors.NotFound, "The VM extension image %s '%s' was not found.", what, name)
}

// extensionImageOf returns a copy of the catalog entry e. HandlerSchema stays
// empty: Azure serves the schema from its own gallery, which cloudemu does not
// model.
func extensionImageOf(e *extensionImage) driver.AzureExtensionImage {
	return e.typ
}

// ListExtensionImageTypes implements driver.AzureVMExtensionImages.
func (*Mock) ListExtensionImageTypes(_ context.Context, publisher string) ([]driver.AzureExtensionImage, error) {
	var out []driver.AzureExtensionImage

	for i := range extensionCatalog {
		if strings.EqualFold(extensionCatalog[i].typ.Publisher, publisher) {
			out = append(out, extensionImageOf(&extensionCatalog[i]))
		}
	}

	if len(out) == 0 {
		return nil, extensionImageNotFound("publisher", publisher)
	}

	slices.SortFunc(out, func(a, b driver.AzureExtensionImage) int {
		return strings.Compare(strings.ToLower(a.Type), strings.ToLower(b.Type))
	})

	return out, nil
}

// findExtensionImage returns the catalog entry of publisher and type.
func findExtensionImage(publisher, typ string) (*extensionImage, error) {
	for i := range extensionCatalog {
		e := &extensionCatalog[i]
		if strings.EqualFold(e.typ.Publisher, publisher) && strings.EqualFold(e.typ.Type, typ) {
			return e, nil
		}
	}

	return nil, extensionImageNotFound("type", typ)
}

// ListExtensionImageVersions implements driver.AzureVMExtensionImages.
func (*Mock) ListExtensionImageVersions(_ context.Context, publisher, typ string) ([]driver.AzureExtensionImageVersion, error) {
	e, err := findExtensionImage(publisher, typ)
	if err != nil {
		return nil, err
	}

	img := extensionImageOf(e)
	out := make([]driver.AzureExtensionImageVersion, 0, len(e.versions))

	for _, v := range e.versions {
		out = append(out, driver.AzureExtensionImageVersion{Version: v, Image: img})
	}

	return out, nil
}

// GetExtensionImageVersion implements driver.AzureVMExtensionImages.
func (*Mock) GetExtensionImageVersion(_ context.Context, publisher, typ, version string) (*driver.AzureExtensionImage, error) {
	e, err := findExtensionImage(publisher, typ)
	if err != nil {
		return nil, err
	}

	if !slices.Contains(e.versions, version) {
		return nil, extensionImageNotFound("version", version)
	}

	out := extensionImageOf(e)

	return &out, nil
}
