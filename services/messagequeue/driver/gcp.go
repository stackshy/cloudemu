package driver

// GCPSubscription is what the rules of a Pub/Sub subscription look at.
type GCPSubscription struct {
	Detached bool
	// DeliveryConfigs counts the delivery configs that are set: push,
	// BigQuery, Cloud Storage and Bigtable.
	DeliveryConfigs int
}

// GCPExtras is the optional Pub/Sub surface beyond the cross-cloud
// MessageQueue driver: the rules of a subscription, which the shared queue
// model has no place for. providers/gcp/pubsub implements it and the Pub/Sub
// wire handler type-asserts for it.
type GCPExtras interface {
	// CheckDelivery refuses a subscription with more than one delivery config.
	CheckDelivery(sub GCPSubscription) error
	// CheckPull refuses a pull from the subscription called name. sub is nil
	// when there is no such subscription.
	CheckPull(name string, sub *GCPSubscription) error
}
