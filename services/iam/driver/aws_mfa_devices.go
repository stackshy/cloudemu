package driver

import "context"

// MFADevices is an OPTIONAL capability, discovered by type assertion: the MFA
// devices of AWS users.
type MFADevices interface {
	CreateVirtualMFADevice(ctx context.Context, name, path string) (*VirtualMFADeviceInfo, error)
	ListMFADevices(ctx context.Context, userName string) ([]MFADeviceInfo, error)
	EnableMFADevice(ctx context.Context, userName, serialNumber, authCode1, authCode2 string) error
	DeactivateMFADevice(ctx context.Context, userName, serialNumber string) error
	DeleteVirtualMFADevice(ctx context.Context, serialNumber string) error
	ListVirtualMFADevices(ctx context.Context, assignmentStatus string) ([]VirtualMFADeviceMetadata, error)
}
