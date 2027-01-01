package emr

import (
	"context"
	"fmt"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

const (
	studioIDPrefix = "es-"

	// maxStudioSubnets is how many subnets a Studio can use.
	maxStudioSubnets = 5
)

// studio returns the stored Studio with the given id, or nil. The caller holds
// the provider mutex.
func (s *Mock) studio(id string) *driver.Studio {
	for _, st := range s.studios {
		if st.ID == id {
			return st
		}
	}

	return nil
}

func copyStudio(in *driver.Studio) *driver.Studio {
	out := *in
	out.SubnetIDs = slices.Clone(in.SubnetIDs)
	out.Tags = slices.Clone(in.Tags)
	out.TrustedIdentityPropagationEnabled = copyPointer(in.TrustedIdentityPropagationEnabled)

	return &out
}

// studioNotFound builds the InvalidRequestException for an unknown Studio.
// terraform-provider-aws matches this text.
func studioNotFound() error {
	return cerrors.New(cerrors.InvalidArgument, "Studio does not exist.")
}

// CreateStudio stores a new EMR Studio.
func (s *Mock) CreateStudio(ctx context.Context, in *driver.CreateStudioInput) (*driver.Studio, error) {
	if err := validateStudio(in); err != nil {
		return nil, err
	}

	_, now, done := s.begin(ctx)
	defer done()

	id := s.newID(studioIDPrefix)
	st := &driver.Studio{
		ID:                   id,
		ARN:                  idgen.AWSARN("elasticmapreduce", s.region, s.accountID, "studio/"+id),
		URL:                  fmt.Sprintf("https://%s.emrstudio-prod.%s.amazonaws.com", id, s.region),
		Created:              now,
		CreateStudioSettings: in.CreateStudioSettings,
	}

	st = copyStudio(st)
	for _, t := range in.Tags {
		st.Tags = setTag(st.Tags, deref(t.Key), deref(t.Value))
	}

	s.studios = append(s.studios, st)

	return copyStudio(st), nil
}

func validateStudio(in *driver.CreateStudioInput) error {
	if in == nil {
		return nullMember(memberName)
	}

	for _, f := range []struct{ member, value string }{
		{memberName, in.Name},
		{"authMode", in.AuthMode},
		{"vpcId", in.VpcID},
		{"serviceRole", in.ServiceRole},
		{"workspaceSecurityGroupId", in.WorkspaceSecurityGroupID},
		{"engineSecurityGroupId", in.EngineSecurityGroupID},
		{"defaultS3Location", in.DefaultS3Location},
	} {
		if f.value == "" {
			return nullMember(f.member)
		}
	}

	if err := validateEnum("authMode", in.AuthMode, "SSO", "IAM"); err != nil {
		return err
	}

	if len(in.SubnetIDs) == 0 {
		return nullMember("subnetIds")
	}

	return validateStudioSubnets(in.SubnetIDs)
}

func validateStudioSubnets(subnets []string) error {
	if len(subnets) > maxStudioSubnets {
		return validationErrorf("A Studio can have at most %d subnets, got %d.", maxStudioSubnets, len(subnets))
	}

	return nil
}

// DescribeStudio returns a Studio by id.
func (s *Mock) DescribeStudio(_ context.Context, id string) (*driver.Studio, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := s.studio(id)
	if st == nil {
		return nil, studioNotFound()
	}

	return copyStudio(st), nil
}

// UpdateStudio changes a Studio's name, description, storage or subnets. New
// subnets must include every subnet the Studio already has.
func (s *Mock) UpdateStudio(_ context.Context, in *driver.UpdateStudioInput) error {
	if in == nil {
		return nullMember("studioId")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.studio(in.StudioID)
	if st == nil {
		return studioNotFound()
	}

	if len(in.SubnetIDs) > 0 {
		if err := validateStudioSubnets(in.SubnetIDs); err != nil {
			return err
		}

		for _, id := range st.SubnetIDs {
			if !slices.Contains(in.SubnetIDs, id) {
				return validationErrorf("SubnetIds must include all subnets of the Studio; %s is missing.", id)
			}
		}

		st.SubnetIDs = slices.Clone(in.SubnetIDs)
	}

	setIfGiven(&st.Name, in.Name)
	setIfGiven(&st.Description, in.Description)
	setIfGiven(&st.DefaultS3Location, in.DefaultS3Location)
	setIfGiven(&st.EncryptionKeyArn, in.EncryptionKeyArn)

	return nil
}

func setIfGiven(dst, value *string) {
	if value != nil {
		*dst = *value
	}
}

// DeleteStudio removes a Studio and its session mappings.
func (s *Mock) DeleteStudio(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.studio(id) == nil {
		return studioNotFound()
	}

	s.studios = slices.DeleteFunc(s.studios, func(st *driver.Studio) bool { return st.ID == id })
	s.sessionMappings = slices.DeleteFunc(s.sessionMappings,
		func(m *driver.StudioSessionMapping) bool { return m.StudioID == id })

	return nil
}

// ListStudios returns a page of the Studios in creation order.
func (s *Mock) ListStudios(_ context.Context, marker string) ([]*driver.Studio, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*driver.Studio, 0, len(s.studios))
	for _, st := range s.studios {
		out = append(out, copyStudio(st))
	}

	return listPage(out, func(st *driver.Studio) []string { return []string{st.ID} }, pagination.Ascending, marker, pageSize)
}
