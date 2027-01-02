package sql

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ---- Server (logical) ops ----

func (h *Handler) createOrUpdateServer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armServer
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	reqVersion := stringFrom(body.Properties, func(p *armServerProps) string { return p.Version })
	reqTLS := stringFrom(body.Properties, func(p *armServerProps) string { return p.MinimalTLSVersion })
	reqPNA := stringFrom(body.Properties, func(p *armServerProps) string { return p.PublicNetworkAccess })
	reqRONA := stringFrom(body.Properties, func(p *armServerProps) string { return p.RestrictOutboundNetworkAccess })
	reqPrimary := stringFrom(body.Properties, serverPrimaryIdentity)
	reqAzureADOnly := boolFrom(body.Properties, func(p *armServerProps) bool {
		return p.Administrators != nil &&
			p.Administrators.AzureADOnlyAuthentication != nil &&
			*p.Administrators.AzureADOnlyAuthentication
	})
	reqAzureADAdministrator := azureADAdministratorFrom(body.Properties)

	cfg := rdsdriver.ClusterConfig{
		ID:             rp.ResourceName,
		Engine:         "SQLServer",
		Location:       body.Location,
		MasterUsername: stringFrom(body.Properties, func(p *armServerProps) string { return p.AdministratorLogin }),
		MasterUserPassword: stringFrom(body.Properties, func(p *armServerProps) string {
			return p.AdministratorLoginPassword
		}),
		EngineVersion:                 reqVersion,
		Tags:                          body.Tags,
		Scope:                         scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup},
		MinimalTLSVersion:             reqTLS,
		PublicNetworkAccess:           reqPNA,
		RestrictOutboundNetworkAccess: reqRONA,
		Identity:                      body.Identity,
		PrimaryUserAssignedIdentityID: reqPrimary,
		AzureADOnlyAuthentication:     reqAzureADOnly,
		AzureADAdministrator:          reqAzureADAdministrator,
	}

	// ARM PUT of a new resource returns 201 Created; an in-place update of an
	// existing one returns 200.
	status := http.StatusCreated

	cluster, err := h.db.CreateCluster(r.Context(), cfg)
	if err != nil {
		if !cerrors.IsAlreadyExists(err) {
			azurearm.WriteCErr(w, err)
			return
		}

		// Upsert: PUT on an existing server applies the body (admin/version/tags)
		// rather than returning the stale record. Use the raw request version so
		// a PUT that omits version preserves the existing one (ModifyCluster
		// guards empty).
		cluster, err = h.db.ModifyCluster(r.Context(), rp.ResourceName, rdsdriver.ModifyInstanceInput{
			EngineVersion:                 reqVersion,
			Tags:                          body.Tags,
			MinimalTLSVersion:             reqTLS,
			PublicNetworkAccess:           reqPNA,
			RestrictOutboundNetworkAccess: reqRONA,
			Identity:                      body.Identity,
			PrimaryUserAssignedIdentityID: reqPrimary,
		})
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		status = http.StatusOK
	}

	azurearm.WriteJSON(w, status, toARMServer(cluster, rp.Subscription, rp.ResourceGroup))
}

func (h *Handler) updateServer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armServer
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	input := rdsdriver.ModifyInstanceInput{
		EngineVersion:                 stringFrom(body.Properties, func(p *armServerProps) string { return p.Version }),
		Tags:                          body.Tags,
		MinimalTLSVersion:             stringFrom(body.Properties, func(p *armServerProps) string { return p.MinimalTLSVersion }),
		PublicNetworkAccess:           stringFrom(body.Properties, func(p *armServerProps) string { return p.PublicNetworkAccess }),
		RestrictOutboundNetworkAccess: stringFrom(body.Properties, serverRestrictOutbound),
		Identity:                      body.Identity,
		PrimaryUserAssignedIdentityID: stringFrom(body.Properties, serverPrimaryIdentity),
	}

	cluster, err := h.db.ModifyCluster(r.Context(), rp.ResourceName, input)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMServer(cluster, rp.Subscription, rp.ResourceGroup))
}

func (h *Handler) getServer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	clusters, err := h.db.DescribeClusters(r.Context(), []string{rp.ResourceName})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMServer(&clusters[0], rp.Subscription, rp.ResourceGroup))
}

func (h *Handler) deleteServer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// ARM DELETE is idempotent: deleting an absent server is a success, not a
	// 404 (Servers-Delete documents 204 = "does not exist").
	if err := h.db.DeleteCluster(r.Context(), rp.ResourceName); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listServers(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	clusters, err := h.db.DescribeClusters(r.Context(), nil)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	filter := scope.Scope{Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup}

	out := make([]armServer, 0, len(clusters))

	for i := range clusters {
		if !clusters[i].Scope.Matches(filter) {
			continue
		}

		// Render the id from the server's own group, not the request path's
		// (empty on a subscription-scoped list), so the id carries its true
		// resourceGroups/{rg} segment.
		rg := clusters[i].Scope.ResourceGroup
		if rg == "" {
			rg = rp.ResourceGroup
		}

		out = append(out, toARMServer(&clusters[i], rp.Subscription, rg))
	}

	azurearm.WriteJSON(w, http.StatusOK, armList[armServer]{Value: out})
}

// ---- Database ops (Databases capability) ----

// databases returns the optional Databases capability. Logical Azure SQL
// databases are backed by this capability (not the RDS instance path) so a
// database created over the wire is the same record Resource Graph enumerates
// via ListDatabases.
func (h *Handler) databases() (rdsdriver.Databases, bool) {
	d, ok := h.db.(rdsdriver.Databases)
	return d, ok
}

func dbCfgFromBody(body *armDatabase, rp *azurearm.ResourcePath) rdsdriver.DatabaseConfig {
	cfg := rdsdriver.DatabaseConfig{
		Server:   rp.ResourceName,
		Name:     rp.SubResourceName,
		Location: body.Location,
		Tags:     body.Tags,
		Identity: body.Identity,
	}
	if body.SKU != nil {
		cfg.SKUName = body.SKU.Name
		cfg.SKUTier = body.SKU.Tier
		cfg.SKUFamily = body.SKU.Family
		cfg.SKUCapacity = body.SKU.Capacity
	}

	if body.Properties != nil {
		cfg.Collation = body.Properties.Collation
		if body.Properties.ElasticPoolID != nil {
			cfg.ElasticPoolID = *body.Properties.ElasticPoolID
		}
		cfg.CreateMode = body.Properties.CreateMode
		cfg.SourceDatabaseID = body.Properties.SourceDatabaseID
		cfg.MaxSizeBytes = body.Properties.MaxSizeBytes
		cfg.BackupStorageRedundancy = body.Properties.RequestedBackupStorageRedundancy
		cfg.ReadScale = body.Properties.ReadScale

		if body.Properties.ZoneRedundant != nil {
			cfg.ZoneRedundant = *body.Properties.ZoneRedundant
		}
	}

	return cfg
}

// putDatabase serves both PUT (CreateOrUpdate) and PATCH (Update): create when
// absent, otherwise apply the body's sku/tier/zoneRedundant to the existing
// record. The Databases capability has no update verb, so an upsert merges the
// body over the stored fields and re-creates.
func (h *Handler) putDatabase(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, db rdsdriver.Databases) {
	var body armDatabase
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := dbCfgFromBody(&body, rp)

	out, err := db.CreateDatabase(r.Context(), cfg)
	if err == nil {
		azurearm.WriteJSON(w, http.StatusOK, toARMDatabase(out, rp))
		return
	}

	if cerrors.IsNotFound(err) {
		// CreateDatabase raises NotFound for three distinct causes: a missing
		// parent server, a Copy/PointInTimeRestore sourceDatabaseId that doesn't
		// resolve, or (once the server exists) an elasticPoolId that doesn't
		// resolve to a pool on it. Disambiguate by server existence + copy mode.
		h.writeDatabaseNotFound(r.Context(), w, rp.ResourceName, &cfg, err)
		return
	}

	if !cerrors.IsAlreadyExists(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	out, err = replaceDatabase(r.Context(), db, &body, &cfg)
	if err == nil {
		azurearm.WriteJSON(w, http.StatusOK, toARMDatabase(out, rp))
		return
	}

	if cerrors.IsNotFound(err) {
		// replaceDatabase's only NotFound is its elastic-pool pre-check (the
		// copy path never runs on the update half), so pass no cfg.
		h.writeDatabaseNotFound(r.Context(), w, rp.ResourceName, nil, err)
		return
	}

	azurearm.WriteCErr(w, err)
}

// patchDatabase changes an existing database. Unlike PUT it never creates one.
func (h *Handler) patchDatabase(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, db rdsdriver.Databases) {
	var body armDatabase
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := dbCfgFromBody(&body, rp)

	out, err := replaceDatabase(r.Context(), db, &body, &cfg)

	switch {
	case err == nil:
		azurearm.WriteJSON(w, http.StatusOK, toARMDatabase(out, rp))
	case cerrors.IsNotFound(err):
		h.writePatchNotFound(r.Context(), w, db, &cfg, err)
	default:
		azurearm.WriteCErr(w, err)
	}
}

// writePatchNotFound tells a missing server or database from a missing
// elastic pool, the other NotFound a database update can raise.
func (h *Handler) writePatchNotFound(
	ctx context.Context, w http.ResponseWriter, db rdsdriver.Databases, cfg *rdsdriver.DatabaseConfig, err error,
) {
	if _, getErr := db.GetDatabase(ctx, cfg.Server, cfg.Name); getErr == nil {
		h.writeDatabaseNotFound(ctx, w, cfg.Server, nil, err)
		return
	}

	if clusters, dErr := h.db.DescribeClusters(ctx, []string{cfg.Server}); dErr != nil || len(clusters) == 0 {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeDatabaseNotFound distinguishes the two NotFound causes a database
// create/replace can raise: a missing parent server (real Azure answers 404
// ParentResourceNotFound for a child under an absent parent) vs an existing
// server whose referenced elastic pool doesn't exist (real Azure answers 400
// TargetElasticPoolDoesNotExist, see
// https://learn.microsoft.com/en-us/rest/api/sql/databases/create-or-update).
func (h *Handler) writeDatabaseNotFound(
	ctx context.Context, w http.ResponseWriter, server string, cfg *rdsdriver.DatabaseConfig, err error,
) {
	clusters, dErr := h.db.DescribeClusters(ctx, []string{server})
	if dErr != nil || len(clusters) == 0 {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	// Server exists: a Copy/PointInTimeRestore whose sourceDatabaseId is set
	// resolved the source before the pool check, so the NotFound is the source.
	if cfg != nil && cfg.SourceDatabaseID != "" {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonSourceDatabaseNotFound))
		return
	}

	azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonTargetElasticPoolDoesNotExist))
}

// mergeDatabaseSKUAndProps overlays cfg's non-empty SKU and Azure-SQL property
// fields onto merged, leaving fields the request omitted untouched. Split out of
// mergeDatabaseFields to keep that function's cyclomatic complexity down.
func mergeDatabaseSKUAndProps(merged *rdsdriver.Database, cfg *rdsdriver.DatabaseConfig) {
	if cfg.SKUName != "" {
		if merged.SKUName != cfg.SKUName && cfg.SKUFamily == "" {
			merged.SKUFamily = ""
		}

		merged.SKUName = cfg.SKUName
	}

	if cfg.SKUTier != "" {
		merged.SKUTier = cfg.SKUTier
	}

	if cfg.SKUFamily != "" {
		merged.SKUFamily = cfg.SKUFamily
	}

	if cfg.SKUCapacity != 0 {
		merged.SKUCapacity = cfg.SKUCapacity
	}

	if cfg.Collation != "" {
		merged.Collation = cfg.Collation
	}

	if cfg.MaxSizeBytes != 0 {
		merged.MaxSizeBytes = cfg.MaxSizeBytes
	}

	if cfg.BackupStorageRedundancy != "" {
		merged.BackupStorageRedundancy = cfg.BackupStorageRedundancy
	}

	if cfg.ReadScale != "" {
		merged.ReadScale = cfg.ReadScale
	}
}

// mergeDatabaseFields overlays the non-empty fields of cfg (and body's
// pointer-only properties) onto existing, leaving fields the request omitted
// untouched. Split out of replaceDatabase to keep that function's
// cyclomatic complexity down: this is pure field merging, no I/O.
func mergeDatabaseFields(existing *rdsdriver.Database, body *armDatabase, cfg *rdsdriver.DatabaseConfig) rdsdriver.Database {
	merged := *existing

	mergeDatabaseSKUAndProps(&merged, cfg)

	if cfg.Location != "" {
		merged.Location = cfg.Location
	}

	if cfg.Tags != nil {
		merged.Tags = cfg.Tags
	}

	if cfg.Identity != nil {
		merged.Identity = cfg.Identity
	}

	// ElasticPoolID is merged on pointer presence, not on cfg's zero-value check:
	// a request explicitly clearing the field (elasticPoolId: "") must remove the
	// database from its pool, which "" == not-supplied would otherwise mask (see
	// dbCfgFromBody, which only sets cfg.ElasticPoolID when the pointer is set).
	if body.Properties != nil && body.Properties.ElasticPoolID != nil {
		merged.ElasticPoolID = cfg.ElasticPoolID
	}

	if body.Properties != nil && body.Properties.ZoneRedundant != nil {
		merged.ZoneRedundant = *body.Properties.ZoneRedundant
	}

	return merged
}

// replaceDatabase merges the request body over the stored database and applies
// the result in place, so a PUT/PATCH against an existing database changes
// sku/tier/HA while leaving omitted fields intact.
//
// It updates the record in place via the DatabaseUpdater capability rather than
// deleting and re-creating it. A delete+recreate upsert dropped the database's
// transparentDataEncryption record and re-materialized it as Enabled on the
// re-create, silently re-enabling TDE on a database the user had disabled it on.
// The in-place update leaves the TDE sub-resource untouched.
//
// The merged elasticPoolId is validated before the update: a request that
// references a nonexistent pool must fail with no side effect.
func replaceDatabase(
	ctx context.Context, db rdsdriver.Databases, body *armDatabase, cfg *rdsdriver.DatabaseConfig,
) (*rdsdriver.Database, error) {
	existing, err := db.GetDatabase(ctx, cfg.Server, cfg.Name)
	if err != nil {
		return nil, err
	}

	merged := mergeDatabaseFields(existing, body, cfg)

	if err := requireElasticPool(ctx, db, cfg.Server, merged.ElasticPoolID); err != nil {
		return nil, err
	}

	updater, ok := db.(rdsdriver.DatabaseUpdater)
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "database update is not supported by this provider")
	}

	return updater.UpdateDatabase(ctx, rdsdriver.DatabaseConfig{
		Server:                  merged.Server,
		Name:                    merged.Name,
		Charset:                 merged.Charset,
		Collation:               merged.Collation,
		Location:                merged.Location,
		Tags:                    merged.Tags,
		SKUName:                 merged.SKUName,
		SKUTier:                 merged.SKUTier,
		SKUFamily:               merged.SKUFamily,
		SKUCapacity:             merged.SKUCapacity,
		ZoneRedundant:           merged.ZoneRedundant,
		ElasticPoolID:           merged.ElasticPoolID,
		MaxSizeBytes:            merged.MaxSizeBytes,
		BackupStorageRedundancy: merged.BackupStorageRedundancy,
		ReadScale:               merged.ReadScale,
		CreateMode:              cfg.CreateMode,
		SourceDatabaseID:        cfg.SourceDatabaseID,
		Identity:                merged.Identity,
	})
}

// requireElasticPool returns NotFound when a non-empty elastic-pool reference
// doesn't resolve to an existing pool on the server. Empty id is a no-op (a
// standalone database). Mirrors the provider-level check CreateDatabase
// applies, so replaceDatabase can fail before mutating anything instead of
// only after CreateDatabase re-validates on the re-create half of the upsert.
func requireElasticPool(ctx context.Context, db rdsdriver.Databases, server, poolID string) error {
	if poolID == "" {
		return nil
	}

	pools, ok := db.(rdsdriver.ElasticPools)
	if !ok {
		return nil
	}

	_, err := pools.GetElasticPool(ctx, server, rdsdriver.ElasticPoolName(poolID))

	return err
}

func (h *Handler) getDatabase(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, db rdsdriver.Databases) {
	out, err := db.GetDatabase(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMDatabase(out, rp))
}

func (*Handler) deleteDatabase(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, db rdsdriver.Databases,
) {
	// ARM DELETE is idempotent: deleting an absent database is a success, not a
	// 404 (Databases-Delete documents 204 = "does not exist").
	if err := db.DeleteDatabase(r.Context(), rp.ResourceName, rp.SubResourceName); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listDatabases(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, db rdsdriver.Databases,
) {
	items, err := db.ListDatabases(r.Context(), rp.ResourceName)
	if cerrors.IsNotFound(err) {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]armDatabase, 0, len(items))
	for i := range items {
		out = append(out, toARMDatabase(&items[i], rp))
	}

	azurearm.WriteJSON(w, http.StatusOK, armList[armDatabase]{Value: out})
}

// serverRestrictOutbound extracts restrictOutboundNetworkAccess from server
// props; a named func keeps the ModifyInstanceInput literal under the line limit.
func serverRestrictOutbound(p *armServerProps) string { return p.RestrictOutboundNetworkAccess }

// serverPrimaryIdentity extracts primaryUserAssignedIdentityId from server props.
func serverPrimaryIdentity(p *armServerProps) string { return p.PrimaryUserAssignedIdentityID }

func azureADAdministratorFrom(p *armServerProps) *rdsdriver.AzureADAdministrator {
	if p == nil || p.Administrators == nil {
		return nil
	}

	admin := p.Administrators
	if admin.AdministratorType == "" && admin.PrincipalType == "" &&
		admin.Login == "" && admin.SID == "" && admin.TenantID == "" {
		return nil
	}

	return &rdsdriver.AzureADAdministrator{
		AdministratorType: admin.AdministratorType,
		PrincipalType:     admin.PrincipalType,
		Login:             admin.Login,
		SID:               admin.SID,
		TenantID:          admin.TenantID,
	}
}

func boolPtr(value bool) *bool { return &value }

// stringFrom returns f(p) when p is non-nil, else "". A small helper that
// keeps body decoders compact when most fields are pointer-deref accesses.
func stringFrom[T any](p *T, f func(*T) string) string {
	if p == nil {
		return ""
	}

	return f(p)
}

func boolFrom[T any](p *T, f func(*T) bool) bool {
	if p == nil {
		return false
	}

	return f(p)
}
