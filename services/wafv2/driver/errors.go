package driver

// WAFv2 exception names, used to select the precise X-Amzn-Errortype at the wire
// layer. WAFv2 models several distinct exceptions that don't map one-to-one to
// canonical codes, so errors carry the exception they concern.
const (
	ExNonexistentItem   = "WAFNonexistentItemException"
	ExDuplicateItem     = "WAFDuplicateItemException"
	ExOptimisticLock    = "WAFOptimisticLockException"
	ExInvalidParameter  = "WAFInvalidParameterException"
	ExUnavailableEntity = "WAFUnavailableEntityException"
	ExAssociatedItem    = "WAFAssociatedItemException"
	ExLimitsExceeded    = "WAFLimitsExceededException"

	ExInvalidPermissionPolicy = "WAFInvalidPermissionPolicyException"
)
