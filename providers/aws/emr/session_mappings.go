package emr

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// Session mappings assign IAM Identity Center users and groups to a Studio.
// There is no identity store to resolve an identity against, so a mapping keeps
// the id or the name it was created with and is found by that same value.

const (
	identityUser  = "USER"
	identityGroup = "GROUP"
)

// mappingIndex returns the position of the mapping in names, or -1. The caller
// holds the provider mutex.
func (s *Mock) mappingIndex(in *driver.StudioSessionMappingInput) int {
	return slices.IndexFunc(s.sessionMappings, func(m *driver.StudioSessionMapping) bool {
		return m.StudioID == in.StudioID && m.IdentityType == in.IdentityType &&
			((in.IdentityID != "" && m.IdentityID == in.IdentityID) ||
				(in.IdentityName != "" && m.IdentityName == in.IdentityName))
	})
}

// checkMapping validates the identity of a session-mapping request and that its
// Studio exists. The caller holds the provider mutex.
func (s *Mock) checkMapping(in *driver.StudioSessionMappingInput) error {
	if in.StudioID == "" {
		return nullMember("studioId")
	}

	if err := validateIdentityType(in.IdentityType); err != nil {
		return err
	}

	if in.IdentityID == "" && in.IdentityName == "" {
		return validationErrorf("Either IdentityId or IdentityName must be specified.")
	}

	if s.studio(in.StudioID) == nil {
		return studioNotFound()
	}

	return nil
}

func validateIdentityType(t string) error {
	if t == "" {
		return nullMember("identityType")
	}

	return validateEnum("identityType", t, identityUser, identityGroup)
}

// findMapping validates the request and returns the stored mapping. The caller
// holds the provider mutex.
func (s *Mock) findMapping(in *driver.StudioSessionMappingInput) (*driver.StudioSessionMapping, error) {
	if err := s.checkMapping(in); err != nil {
		return nil, err
	}

	i := s.mappingIndex(in)
	if i < 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "Studio session mapping does not exist.")
	}

	return s.sessionMappings[i], nil
}

// CreateStudioSessionMapping assigns a user or group to a Studio.
func (s *Mock) CreateStudioSessionMapping(_ context.Context, in *driver.StudioSessionMappingInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.checkMapping(in); err != nil {
		return err
	}

	if in.IdentityID != "" && in.IdentityName != "" {
		return validationErrorf("IdentityId and IdentityName cannot both be specified.")
	}

	if in.SessionPolicyArn == "" {
		return nullMember("sessionPolicyArn")
	}

	if s.mappingIndex(in) >= 0 {
		return cerrors.New(cerrors.InvalidArgument, "Studio session mapping already exists.")
	}

	now := s.clock.Now().UTC()
	s.sessionMappings = append(s.sessionMappings, &driver.StudioSessionMapping{
		StudioID:         in.StudioID,
		IdentityID:       in.IdentityID,
		IdentityName:     in.IdentityName,
		IdentityType:     in.IdentityType,
		SessionPolicyArn: in.SessionPolicyArn,
		Created:          now,
		LastModified:     now,
	})

	return nil
}

// GetStudioSessionMapping returns one session mapping.
func (s *Mock) GetStudioSessionMapping(_ context.Context, in *driver.StudioSessionMappingInput) (*driver.StudioSessionMapping, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	m, err := s.findMapping(in)
	if err != nil {
		return nil, err
	}

	return copyPointer(m), nil
}

// UpdateStudioSessionMapping changes the session policy of a mapping.
func (s *Mock) UpdateStudioSessionMapping(_ context.Context, in *driver.StudioSessionMappingInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	m, err := s.findMapping(in)
	if err != nil {
		return err
	}

	if in.SessionPolicyArn == "" {
		return nullMember("sessionPolicyArn")
	}

	m.SessionPolicyArn = in.SessionPolicyArn
	m.LastModified = s.clock.Now().UTC()

	return nil
}

// DeleteStudioSessionMapping removes a mapping.
func (s *Mock) DeleteStudioSessionMapping(_ context.Context, in *driver.StudioSessionMappingInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	m, err := s.findMapping(in)
	if err != nil {
		return err
	}

	s.sessionMappings = slices.DeleteFunc(s.sessionMappings,
		func(o *driver.StudioSessionMapping) bool { return o == m })

	return nil
}

// ListStudioSessionMappings returns the mappings of one Studio, or of all when
// studioID is empty, optionally of one identity type.
func (s *Mock) ListStudioSessionMappings(_ context.Context, studioID, identityType string) ([]*driver.StudioSessionMapping, error) {
	if err := validateEnum("identityType", identityType, identityUser, identityGroup); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if studioID != "" && s.studio(studioID) == nil {
		return nil, studioNotFound()
	}

	out := []*driver.StudioSessionMapping{}

	for _, m := range s.sessionMappings {
		if (studioID == "" || m.StudioID == studioID) && (identityType == "" || m.IdentityType == identityType) {
			out = append(out, copyPointer(m))
		}
	}

	return out, nil
}
