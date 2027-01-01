package cloudrun

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const latestVersion = "latest"

// SecretSource reads Secret Manager versions; the secrets driver satisfies it.
type SecretSource interface {
	GetSecretValue(ctx context.Context, name, versionID string) (*secretsdriver.SecretVersion, error)
}

// SetSecretSource wires Secret Manager so engine-backed executions receive the
// values of secret env vars.
func (m *Mock) SetSecretSource(s SecretSource) { m.secrets = s }

// resolveSecrets returns a copy of containers with every secret env ref
// replaced by its value. Without a source the containers are returned as is.
func (m *Mock) resolveSecrets(ctx context.Context, project string, in []driver.Container) ([]driver.Container, error) {
	if m.secrets == nil {
		return in, nil
	}

	out := cloneContainers(in)

	for i := range out {
		for j := range out[i].Env {
			e := &out[i].Env[j]
			if e.Secret == "" {
				continue
			}

			value, err := m.secretValue(ctx, project, e.Secret, e.SecretVersion)
			if err != nil {
				return nil, err
			}

			e.Value = value
		}
	}

	return out, nil
}

// SetProjectNumberResolver lets a secret name its project by number. The
// factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }

// secretValue reads one version of a secret named by id or by
// projects/{p}/secrets/{id}.
func (m *Mock) secretValue(ctx context.Context, project, name, version string) (string, error) {
	if rest, ok := strings.CutPrefix(name, "projects/"); ok {
		project, _, _ = strings.Cut(rest, "/")
	}

	if m.projectID != nil {
		if id, ok := m.projectID(project); ok {
			project = id
		}
	}

	id := lastSegment(name)

	if version == latestVersion {
		version = ""
	}

	v, err := m.secrets.GetSecretValue(scope.WithProject(ctx, project), id, version)
	if err != nil {
		return "", cerrors.Newf(cerrors.FailedPrecondition, "secret %q: %s", id, cerrors.Message(err))
	}

	if v.State != "" && v.State != secretsdriver.VersionEnabled {
		return "", cerrors.Newf(cerrors.FailedPrecondition, "secret %q version %s is %s", id, v.VersionID, v.State)
	}

	return string(v.Value), nil
}
