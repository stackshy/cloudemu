package chaos

import (
	"context"

	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// chaosIAM wraps an IAM driver. Hot-path: user/role/policy CRUD plus
// CheckPermission. Groups, access keys, and instance profiles delegate through.
type chaosIAM struct {
	iamdriver.IAM
	engine *Engine
}

// WrapIAM returns an IAM driver that consults engine on principal/policy
// management and permission checks. The optional GCP operations and access key
// import of inner stay available on the result.
func WrapIAM(inner iamdriver.IAM, engine *Engine) iamdriver.IAM {
	wrapped := &chaosIAM{IAM: inner, engine: engine}
	importer, canImport := inner.(iamdriver.AccessKeyImporter)

	if x, ok := inner.(iamdriver.GCPExtras); ok {
		gcp := &chaosGCPIAM{chaosIAM: wrapped, GCPExtras: x}
		if canImport {
			return &chaosGCPImporterIAM{chaosGCPIAM: gcp, AccessKeyImporter: importer}
		}

		return gcp
	}

	if canImport {
		return &chaosImporterIAM{chaosIAM: wrapped, AccessKeyImporter: importer}
	}

	return wrapped
}

// chaosImporterIAM is chaosIAM over a driver that can import access keys, which
// delegates through like the other access key calls.
type chaosImporterIAM struct {
	*chaosIAM
	iamdriver.AccessKeyImporter
}

// chaosGCPIAM is chaosIAM over a driver with the GCP extras. Account and role
// changes take faults; lookups and access key calls delegate through.
type chaosGCPIAM struct {
	*chaosIAM
	iamdriver.GCPExtras
}

// chaosGCPImporterIAM is chaosGCPIAM plus access key import.
type chaosGCPImporterIAM struct {
	*chaosGCPIAM
	iamdriver.AccessKeyImporter
}

func (c *chaosGCPIAM) UpdateUser(ctx context.Context, name string, tags map[string]string) (*iamdriver.UserInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "UpdateUser"); err != nil {
		return nil, err
	}

	return c.GCPExtras.UpdateUser(ctx, name, tags)
}

func (c *chaosGCPIAM) SetUserDisabled(ctx context.Context, name string, disabled bool) error {
	if err := applyChaos(ctx, c.engine, "iam", "SetUserDisabled"); err != nil {
		return err
	}

	return c.GCPExtras.SetUserDisabled(ctx, name, disabled)
}

func (c *chaosGCPIAM) UndeleteUser(ctx context.Context, nameOrUniqueID string) (*iamdriver.UserInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "UndeleteUser"); err != nil {
		return nil, err
	}

	return c.GCPExtras.UndeleteUser(ctx, nameOrUniqueID)
}

func (c *chaosGCPIAM) UpdateRole(ctx context.Context, name, doc string) (*iamdriver.RoleInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "UpdateRole"); err != nil {
		return nil, err
	}

	return c.GCPExtras.UpdateRole(ctx, name, doc)
}

func (c *chaosGCPIAM) UndeleteRole(ctx context.Context, name string) (*iamdriver.RoleInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "UndeleteRole"); err != nil {
		return nil, err
	}

	return c.GCPExtras.UndeleteRole(ctx, name)
}

func (c *chaosGCPIAM) PatchServiceAccount(ctx context.Context, name string, tags map[string]string) (*iamdriver.UserInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "PatchServiceAccount"); err != nil {
		return nil, err
	}

	return c.GCPExtras.PatchServiceAccount(ctx, name, tags)
}

func (c *chaosGCPIAM) PatchRole(ctx context.Context, name string, rev int, doc string) (*iamdriver.RoleInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "PatchRole"); err != nil {
		return nil, err
	}

	return c.GCPExtras.PatchRole(ctx, name, rev, doc)
}

func (c *chaosGCPIAM) DeleteRoleAt(ctx context.Context, name string, rev int) error {
	if err := applyChaos(ctx, c.engine, "iam", "DeleteRole"); err != nil {
		return err
	}

	return c.GCPExtras.DeleteRoleAt(ctx, name, rev)
}

func (c *chaosIAM) CreateUser(ctx context.Context, cfg iamdriver.UserConfig) (*iamdriver.UserInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "CreateUser"); err != nil {
		return nil, err
	}

	return c.IAM.CreateUser(ctx, cfg)
}

func (c *chaosIAM) DeleteUser(ctx context.Context, name string) error {
	if err := applyChaos(ctx, c.engine, "iam", "DeleteUser"); err != nil {
		return err
	}

	return c.IAM.DeleteUser(ctx, name)
}

func (c *chaosIAM) GetUser(ctx context.Context, name string) (*iamdriver.UserInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "GetUser"); err != nil {
		return nil, err
	}

	return c.IAM.GetUser(ctx, name)
}

func (c *chaosIAM) ListUsers(ctx context.Context) ([]iamdriver.UserInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "ListUsers"); err != nil {
		return nil, err
	}

	return c.IAM.ListUsers(ctx)
}

func (c *chaosIAM) CreateRole(ctx context.Context, cfg iamdriver.RoleConfig) (*iamdriver.RoleInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "CreateRole"); err != nil {
		return nil, err
	}

	return c.IAM.CreateRole(ctx, cfg)
}

func (c *chaosIAM) DeleteRole(ctx context.Context, name string) error {
	if err := applyChaos(ctx, c.engine, "iam", "DeleteRole"); err != nil {
		return err
	}

	return c.IAM.DeleteRole(ctx, name)
}

func (c *chaosIAM) GetRole(ctx context.Context, name string) (*iamdriver.RoleInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "GetRole"); err != nil {
		return nil, err
	}

	return c.IAM.GetRole(ctx, name)
}

func (c *chaosIAM) ListRoles(ctx context.Context) ([]iamdriver.RoleInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "ListRoles"); err != nil {
		return nil, err
	}

	return c.IAM.ListRoles(ctx)
}

func (c *chaosIAM) CreatePolicy(ctx context.Context, cfg iamdriver.PolicyConfig) (*iamdriver.PolicyInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "CreatePolicy"); err != nil {
		return nil, err
	}

	return c.IAM.CreatePolicy(ctx, cfg)
}

func (c *chaosIAM) DeletePolicy(ctx context.Context, arn string) error {
	if err := applyChaos(ctx, c.engine, "iam", "DeletePolicy"); err != nil {
		return err
	}

	return c.IAM.DeletePolicy(ctx, arn)
}

func (c *chaosIAM) GetPolicy(ctx context.Context, arn string) (*iamdriver.PolicyInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "GetPolicy"); err != nil {
		return nil, err
	}

	return c.IAM.GetPolicy(ctx, arn)
}

func (c *chaosIAM) ListPolicies(ctx context.Context) ([]iamdriver.PolicyInfo, error) {
	if err := applyChaos(ctx, c.engine, "iam", "ListPolicies"); err != nil {
		return nil, err
	}

	return c.IAM.ListPolicies(ctx)
}

func (c *chaosIAM) CheckPermission(ctx context.Context, principal, action, resource string) (bool, error) {
	if err := applyChaos(ctx, c.engine, "iam", "CheckPermission"); err != nil {
		return false, err
	}

	return c.IAM.CheckPermission(ctx, principal, action, resource)
}
