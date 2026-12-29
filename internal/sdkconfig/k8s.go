package sdkconfig

import "k8s.io/client-go/rest"

// K8s returns a client-go config for the Kubernetes listener at endpoint that
// trusts caPEM (the CA the cluster advertises, as kubectl does) and sends
// token as the bearer token. An empty token sends none.
func K8s(endpoint string, caPEM []byte, token string) *rest.Config {
	return &rest.Config{
		Host:            endpoint,
		BearerToken:     token,
		TLSClientConfig: rest.TLSClientConfig{CAData: caPEM},
	}
}
