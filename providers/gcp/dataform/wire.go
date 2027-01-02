package dataform

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

// The nested messages of a Repository, as dataform.googleapis.com defines them.
type gitRemoteSettings struct {
	URL                              string                   `json:"url,omitempty"`
	DefaultBranch                    string                   `json:"defaultBranch,omitempty"`
	AuthenticationTokenSecretVersion string                   `json:"authenticationTokenSecretVersion,omitempty"`
	SSHAuthenticationConfig          *sshAuthenticationConfig `json:"sshAuthenticationConfig,omitempty"`
	GitRepositoryLink                string                   `json:"gitRepositoryLink,omitempty"`
	AccountConnector                 string                   `json:"accountConnector,omitempty"` // v1beta1 only

	// Output only: accepted and dropped.
	EffectiveDefaultBranch string `json:"effectiveDefaultBranch,omitempty"`
	TokenStatus            string `json:"tokenStatus,omitempty"`
}

type sshAuthenticationConfig struct {
	UserPrivateKeySecretVersion string `json:"userPrivateKeySecretVersion,omitempty"`
	HostPublicKey               string `json:"hostPublicKey,omitempty"`
}

type workspaceCompilationOverrides struct {
	DefaultDatabase string `json:"defaultDatabase,omitempty"`
	SchemaSuffix    string `json:"schemaSuffix,omitempty"`
	TablePrefix     string `json:"tablePrefix,omitempty"`
}

type endUserAuthConfig struct {
	OAuthConfig *oauthConfig `json:"oauthConfig,omitempty"`
}

type oauthConfig struct {
	AdditionalOAuthScopes []string `json:"additionalOauthScopes,omitempty"`
}

// fieldTree is the fields a mask may name; a nil subtree is a leaf.
type fieldTree map[string]fieldTree

func mutableFields() fieldTree {
	return fieldTree{
		maskDisplayName: nil, maskLabels: nil, maskServiceAccount: nil, maskKmsKeyName: nil,
		maskContainingFolder: nil, maskNpmrc: nil,
		maskGitRemote: {
			"url": nil, "defaultBranch": nil, "authenticationTokenSecretVersion": nil, "gitRepositoryLink": nil,
			"accountConnector":        nil,
			"sshAuthenticationConfig": {"userPrivateKeySecretVersion": nil, "hostPublicKey": nil},
		},
		maskWorkspaceOv: {"defaultDatabase": nil, "schemaSuffix": nil, "tablePrefix": nil},
		maskEndUserAuth: {"oauthConfig": {"additionalOauthScopes": nil}},
	}
}

// unwritable are the output only and input only fields; a patch ignores them.
func unwritable() []string {
	return []string{
		"name", "createTime", "dataEncryptionState", "internalMetadata", "teamFolderName", "setAuthenticatedUserAdmin",
		maskGitRemote + ".effectiveDefaultBranch", maskGitRemote + ".tokenStatus",
	}
}

// patchPaths splits the paths of an updateMask, in JSON or proto spelling. An
// empty mask is every mutable field. "*" is not accepted by this API.
func patchPaths(mask []string) ([][]string, error) {
	mutable, skipped := mutableFields(), unwritable()
	paths := make([][]string, 0, max(len(mask), len(mutable)))

	if len(mask) == 0 {
		for _, field := range slices.Sorted(maps.Keys(mutable)) {
			paths = append(paths, []string{field})
		}

		return paths, nil
	}

	for _, raw := range mask {
		path := camelCase(raw)
		if slices.Contains(skipped, path) {
			continue
		}

		segments := strings.Split(path, ".")
		if !mutable.has(segments) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid updateMask path %q", raw)
		}

		paths = append(paths, segments)
	}

	return paths, nil
}

func (t fieldTree) has(path []string) bool {
	sub, ok := t[path[0]]

	return ok && (len(path) == 1 || sub.has(path[1:]))
}

// camelCase turns a proto field name into its JSON name: table_prefix becomes
// tablePrefix.
func camelCase(s string) string {
	head, rest, found := strings.Cut(s, "_")

	for found {
		var word string

		word, rest, found = strings.Cut(rest, "_")
		if word != "" {
			head += strings.ToUpper(word[:1]) + word[1:]
		}
	}

	return head
}

// camelNames renames every key of the objects in v to its JSON name.
func camelNames(v any) any {
	obj, ok := v.(map[string]any)
	if !ok {
		return v
	}

	out := make(map[string]any, len(obj))
	for k, val := range obj {
		out[camelCase(k)] = camelNames(val)
	}

	return out
}

func unset(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)

	return len(trimmed) == 0 || string(trimmed) == "null"
}

// parseBlock reads a nested message, refusing unknown fields and wrong types.
// It returns nil for a block that is absent or null.
func parseBlock[T any](field string, raw json.RawMessage) (*T, error) {
	if unset(raw) {
		return nil, nil
	}

	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, invalidBlock(field, err)
	}

	named, err := json.Marshal(camelNames(v))
	if err != nil {
		return nil, invalidBlock(field, err)
	}

	dec := json.NewDecoder(bytes.NewReader(named))
	dec.DisallowUnknownFields()

	out := new(T)
	if err := dec.Decode(out); err != nil {
		return nil, invalidBlock(field, err)
	}

	return out, nil
}

func invalidBlock(field string, err error) error {
	return cerrors.Newf(cerrors.InvalidArgument, "invalid value at %q: %v", field, err)
}

// cleanBlock rewrites a block in its JSON names, without what drop clears.
func cleanBlock[T any](field string, raw *json.RawMessage, drop func(*T)) error {
	v, err := parseBlock[T](field, *raw)
	if err != nil || v == nil {
		*raw = nil
		return err
	}

	if drop != nil {
		drop(v)
	}

	out, err := json.Marshal(v)
	*raw = out

	return err
}

// cleanBlocks returns cfg with its nested messages checked and rewritten.
func cleanBlocks(cfg *dfdriver.RepositoryConfig) (dfdriver.RepositoryConfig, error) {
	out := *cfg

	err := cleanBlock(maskGitRemote, &out.GitRemoteSettings, func(g *gitRemoteSettings) {
		g.EffectiveDefaultBranch, g.TokenStatus = "", ""
	})
	if err != nil {
		return out, err
	}

	err = cleanBlock[workspaceCompilationOverrides](maskWorkspaceOv, &out.WorkspaceCompilationOverrides, nil)
	if err != nil {
		return out, err
	}

	err = cleanBlock[endUserAuthConfig](maskEndUserAuth, &out.EndUserAuthConfig, nil)

	return out, err
}

// checkGitRemote checks the required fields and secret names of a stored block.
func checkGitRemote(raw json.RawMessage) error {
	g, err := parseBlock[gitRemoteSettings](maskGitRemote, raw)
	if err != nil || g == nil {
		return err
	}

	if g.URL == "" {
		return cerrors.New(cerrors.InvalidArgument, "gitRemoteSettings.url is required")
	}

	if err := checkFormat("gitRemoteSettings.authenticationTokenSecretVersion",
		g.AuthenticationTokenSecretVersion, secretVersionPattern); err != nil {
		return err
	}

	ssh := g.SSHAuthenticationConfig
	if ssh == nil {
		return nil
	}

	if ssh.HostPublicKey == "" || ssh.UserPrivateKeySecretVersion == "" {
		return cerrors.New(cerrors.InvalidArgument,
			"gitRemoteSettings.sshAuthenticationConfig needs hostPublicKey and userPrivateKeySecretVersion")
	}

	return checkFormat("gitRemoteSettings.sshAuthenticationConfig.userPrivateKeySecretVersion",
		ssh.UserPrivateKeySecretVersion, secretVersionPattern)
}

// effectiveBranch is the default branch of a Git remote, "main" when the
// settings name none, and "" without a remote.
func effectiveBranch(raw json.RawMessage) string {
	if unset(raw) {
		return ""
	}

	var g gitRemoteSettings
	if json.Unmarshal(raw, &g) != nil {
		return ""
	}

	if g.DefaultBranch == "" {
		return "main"
	}

	return g.DefaultBranch
}

// patchBlock writes the field of src at path into dst, the whole block for an
// empty path. A field src leaves out is cleared; the others stay.
func patchBlock(dst *json.RawMessage, src json.RawMessage, path []string) error {
	if len(path) == 0 {
		*dst = slices.Clone(src)
		return nil
	}

	var into, from map[string]any

	if !unset(*dst) {
		if err := json.Unmarshal(*dst, &into); err != nil {
			return err
		}
	}

	if !unset(src) {
		if err := json.Unmarshal(src, &from); err != nil {
			return err
		}
	}

	merged := patchPath(into, from, path)
	if merged == nil {
		return nil
	}

	out, err := json.Marshal(merged)
	*dst = out

	return err
}

// patchPath merges one path of from into into. It returns nil when neither
// has anything there to write.
func patchPath(into, from map[string]any, path []string) map[string]any {
	val, ok := from[path[0]]

	if len(path) > 1 {
		child, _ := into[path[0]].(map[string]any)
		sub, _ := val.(map[string]any)
		val = patchPath(child, sub, path[1:])
		ok = val.(map[string]any) != nil
	}

	if into == nil {
		if !ok {
			return nil
		}

		into = map[string]any{}
	}

	if ok {
		into[path[0]] = val
	} else if len(path) == 1 {
		delete(into, path[0])
	}

	return into
}
