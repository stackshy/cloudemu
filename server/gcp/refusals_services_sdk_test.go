package gcp_test

import (
	"context"

	"google.golang.org/api/artifactregistry/v1"
	"google.golang.org/api/cloudfunctions/v1"
	"google.golang.org/api/dns/v1"
	"google.golang.org/api/fcm/v1"
	"google.golang.org/api/option"
	"google.golang.org/api/redis/v1"
	"google.golang.org/api/secretmanager/v1"
)

// badZones sends the Cloud DNS requests that are refused before a change is
// applied.
func badZones() []refusal {
	create := func(z *dns.ManagedZone) func(context.Context, option.ClientOption) error {
		return sdkCall(dns.NewService, func(s *dns.Service) (any, error) { return s.ManagedZones.Create("demo", z).Do() })
	}
	inZone := func(do func(*dns.Service) (any, error)) func(context.Context, option.ClientOption) error {
		return sdkCall(dns.NewService, func(s *dns.Service) (any, error) {
			_, _ = s.ManagedZones.Create("demo", &dns.ManagedZone{Name: "refused", DnsName: "refused.example.", Description: "d"}).Do()

			return do(s)
		})
	}

	return []refusal{
		{"dns zone name", create(&dns.ManagedZone{Name: "Bad", DnsName: "a.example."})},
		{"dns zone without a dnsName", create(&dns.ManagedZone{Name: "z"})},
		{"dns name without the dot", create(&dns.ManagedZone{Name: "z", DnsName: "a.example"})},
		{"dns zone visibility", create(&dns.ManagedZone{Name: "z", DnsName: "a.example.", Visibility: "hidden"})},
		{"dns missing zone", sdkCall(dns.NewService, func(s *dns.Service) (any, error) { return s.ManagedZones.Get("demo", "none").Do() })},
		{"dns missing change", inZone(func(s *dns.Service) (any, error) { return s.Changes.Get("demo", "refused", "99").Do() })},
		{"dns missing key", inZone(func(s *dns.Service) (any, error) { return s.DnsKeys.Get("demo", "refused", "9").Do() })},
	}
}

// badMasks sends the update masks and the requests with a wrong target that
// single services refuse.
func badMasks() []refusal {
	secret := func(mask string) func(context.Context, option.ClientOption) error {
		return sdkCall(secretmanager.NewService, func(s *secretmanager.Service) (any, error) {
			return s.Projects.Secrets.Patch("projects/demo/secrets/none", &secretmanager.Secret{}).UpdateMask(mask).Do()
		})
	}
	cache := func(mask string) func(context.Context, option.ClientOption) error {
		return sdkCall(redis.NewService, func(s *redis.Service) (any, error) {
			const parent = "projects/demo/locations/us-central1"

			_, _ = s.Projects.Locations.Instances.Create(parent, &redis.Instance{Tier: "BASIC", MemorySizeGb: 1}).InstanceId("refused").Do()

			return s.Projects.Locations.Instances.Patch(parent+"/instances/refused", &redis.Instance{}).UpdateMask(mask).Do()
		})
	}
	message := func(m *fcm.Message) func(context.Context, option.ClientOption) error {
		return sdkCall(fcm.NewService, func(s *fcm.Service) (any, error) {
			return s.Projects.Messages.Send("projects/demo", &fcm.SendMessageRequest{Message: m}).Do()
		})
	}

	return []refusal{
		{"secret patch without a mask", secret("")},
		{"secret patch mask", secret("labels,replication")},
		{"redis version in the mask", cache("redisVersion")},
		{"redis mask", cache("tier")},
		{"redis persistence mask", cache("persistenceConfig.bad")},
		{"fcm message without a target", message(&fcm.Message{Data: map[string]string{"a": "b"}})},
		{"fcm message with two targets", message(&fcm.Message{Topic: "t", Token: "k"})},
		{"function source without an entry point", sdkCall(cloudfunctions.NewService, func(s *cloudfunctions.Service) (any, error) {
			return s.Projects.Locations.Functions.Create("projects/demo/locations/us-central1", &cloudfunctions.CloudFunction{
				Name: "projects/demo/locations/us-central1/functions/refused", Runtime: "python312",
				HttpsTrigger: &cloudfunctions.HttpsTrigger{}, SourceUploadUrl: "http://127.0.0.1/none",
			}).Do()
		})},
		{"artifact package missing", sdkCall(artifactregistry.NewService, func(s *artifactregistry.Service) (any, error) {
			const parent = "projects/demo/locations/us-central1"

			_, _ = s.Projects.Locations.Repositories.Create(parent, &artifactregistry.Repository{Format: "DOCKER"}).RepositoryId("refused").Do()

			return s.Projects.Locations.Repositories.Packages.Get(parent + "/repositories/refused/packages/none").Do()
		})},
	}
}
