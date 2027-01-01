package driver

// AWS Global Accelerator exception names, as they appear in the __type member of
// a JSON 1.1 error body. These are the exact names the
// aws-sdk-go-v2/service/globalaccelerator client (and terraform-provider-aws)
// match on.
const (
	ExAcceleratorNotFound        = "AcceleratorNotFoundException"
	ExAcceleratorNotDisabled     = "AcceleratorNotDisabledException"
	ExListenerNotFound           = "ListenerNotFoundException"
	ExEndpointGroupNotFound      = "EndpointGroupNotFoundException"
	ExAssociatedListenerFound    = "AssociatedListenerFoundException"
	ExAssociatedEndpointGroup    = "AssociatedEndpointGroupFoundException"
	ExEndpointGroupAlreadyExists = "EndpointGroupAlreadyExistsException"
	ExInvalidArgument            = "InvalidArgumentException"
	ExInvalidPortRange           = "InvalidPortRangeException"
	ExLimitExceeded              = "LimitExceededException"
	ExInternalService            = "InternalServiceErrorException"
)
