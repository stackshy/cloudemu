package kubernetes

// Targets holds the snapshot services of the Kubernetes provider, tagged like
// the services of a cloud. Every cloud registers its clusters in the one data
// plane, so it is saved here and not with a cloud.
type Targets struct {
	DataPlane *APIServer `snapshot:"dataplane"`
}
