package emr

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

const (
	sshPort = 22
	maxPort = 65535
)

// defaultBlockPublicAccess is the setting every account starts with: public
// security-group rules are blocked on every port except SSH.
func (s *Mock) defaultBlockPublicAccess() *driver.BlockPublicAccess {
	block := true

	return &driver.BlockPublicAccess{
		Configuration: driver.BlockPublicAccessConfiguration{
			BlockPublicSecurityGroupRules: &block,
			PermittedPublicSecurityGroupRuleRanges: []driver.PortRange{
				{MinRange: int32Ptr(sshPort), MaxRange: int32Ptr(sshPort)},
			},
		},
		CreatedByArn: s.callerARN(),
		Created:      s.clock.Now().UTC(),
	}
}

// callerARN is the principal recorded for account-level changes. Requests are
// not authenticated, so it is always the account root.
func (s *Mock) callerARN() string {
	return idgen.AWSARN("iam", "", s.accountID, "root")
}

// GetBlockPublicAccessConfiguration returns the Region's block-public-access
// setting. The first read of an account that never changed it records the
// default, so its creation time stays the same from then on.
func (s *Mock) GetBlockPublicAccessConfiguration(_ context.Context) (*driver.BlockPublicAccess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.blockPublicAccess == nil {
		s.blockPublicAccess = s.defaultBlockPublicAccess()
	}

	out := *s.blockPublicAccess
	out.Configuration = *clonePtr(&s.blockPublicAccess.Configuration)

	return &out, nil
}

// PutBlockPublicAccessConfiguration replaces the Region's block-public-access
// setting. A port range without a MaxRange covers its single MinRange port.
func (s *Mock) PutBlockPublicAccessConfiguration(_ context.Context, cfg *driver.BlockPublicAccessConfiguration) error {
	if cfg == nil {
		return nullMember("blockPublicAccessConfiguration")
	}

	if cfg.BlockPublicSecurityGroupRules == nil {
		return nullMember("blockPublicAccessConfiguration.blockPublicSecurityGroupRules")
	}

	stored := clonePtr(cfg)

	for i := range stored.PermittedPublicSecurityGroupRuleRanges {
		r := &stored.PermittedPublicSecurityGroupRuleRanges[i]
		if r.MinRange == nil {
			return nullMember("blockPublicAccessConfiguration.permittedPublicSecurityGroupRuleRanges.minRange")
		}

		if r.MaxRange == nil {
			r.MaxRange = copyPointer(r.MinRange)
		}

		if *r.MinRange < 0 || *r.MaxRange > maxPort || *r.MinRange > *r.MaxRange {
			return validationErrorf("Port range %d-%d is not valid.", *r.MinRange, *r.MaxRange)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.blockPublicAccess = &driver.BlockPublicAccess{
		Configuration: *stored,
		CreatedByArn:  s.callerARN(),
		Created:       s.clock.Now().UTC(),
	}

	return nil
}
