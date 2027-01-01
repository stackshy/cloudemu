package idgen

// AzureOperationPath is the ARM path clients poll for the status of the
// operation id of provider in location. Every provider but the few that name
// the segment differently uses it.
func AzureOperationPath(subscription, location, provider, id string) string {
	return AzureLocationPath(subscription, location, provider, "operationStatuses", id)
}

// AzureLocationPath is the path of an operation under another segment of
// provider's locations, such as operationResults or azureAsyncOperation.
func AzureLocationPath(subscription, location, provider, segment, id string) string {
	return "/subscriptions/" + subscription + "/providers/" + provider + "/locations/" + location + "/" + segment + "/" + id
}
