package driver

import "context"

// DomainEmailResender is an OPTIONAL capability, discovered by type assertion:
// it also checks the domains of a ResendValidationEmail request.
type DomainEmailResender interface {
	ResendValidationEmailFor(ctx context.Context, arn, domain, validationDomain string) error
}
