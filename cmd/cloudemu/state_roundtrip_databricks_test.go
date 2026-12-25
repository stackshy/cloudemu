//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/databricks/armdatabricks"
	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/catalog"
	"github.com/databricks/databricks-sdk-go/service/files"
	"github.com/databricks/databricks-sdk-go/service/iam"
	"github.com/databricks/databricks-sdk-go/service/pipelines"
	dbserving "github.com/databricks/databricks-sdk-go/service/serving"
	"github.com/databricks/databricks-sdk-go/service/settings"
	"github.com/databricks/databricks-sdk-go/service/sql"
	"github.com/databricks/databricks-sdk-go/service/workspace"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// databricksRows are the Databricks workspace data-plane round-trip rows.
// Every row first creates its workspace through ARM, then drives the data
// plane at the workspace URL with the real databricks-sdk-go, as a real
// client does. Rows whose ids come from a counter also check that a new
// object after the round trip gets a new id.
func databricksRows() []servetest.Case {
	m := modesWithoutCLI()
	gap := &servetest.Gap{Issues: []string{"A2"}, Symptom: `read after [a-z-]+: servetest: not found`}

	return []servetest.Case{
		{Name: "azure/databricks/secret-scope+secret+acl", Modes: m, Gap: gap, Create: dbxSecretsCreate, Read: dbxSecretsRead},
		{Name: "azure/databricks/token", Modes: m, Gap: gap, Create: dbxTokenCreate, Read: dbxTokenRead, Check: dbxTokenCheck},
		{
			Name: "azure/databricks/git-credential", Modes: m, Gap: gap,
			Create: dbxGitCredentialCreate, Read: dbxGitCredentialRead, Check: dbxGitCredentialCheck,
		},
		{Name: "azure/databricks/repo", Modes: m, Gap: gap, Create: dbxRepoCreate, Read: dbxRepoRead, Check: dbxRepoCheck},
		{Name: "azure/databricks/dbfs/dir+file", Modes: m, Gap: gap, Create: dbxDBFSCreate, Read: dbxDBFSRead},
		{
			Name: "azure/databricks/workspace/dir+notebook", Modes: m, Gap: gap,
			Create: dbxNotebookCreate, Read: dbxNotebookRead, Check: dbxNotebookCheck,
		},
		{
			Name: "azure/databricks/sql-warehouse", Modes: m, Gap: gap,
			Create: dbxWarehouseCreate, Read: dbxWarehouseRead, Check: dbxWarehouseCheck,
		},
		{
			Name: "azure/databricks/pipeline", Modes: m, Gap: gap,
			Create: dbxPipelineCreate, Read: dbxPipelineRead, Check: dbxPipelineCheck,
		},
		{
			Name: "azure/databricks/serving-endpoint", Modes: m, Gap: gap,
			Create: dbxServingCreate, Read: dbxServingRead, Check: dbxServingCheck,
		},
		{Name: "azure/databricks/unity-catalog/catalog+schema+table", Modes: m, Gap: gap, Create: dbxCatalogCreate, Read: dbxCatalogRead},
		{
			Name: "azure/databricks/unity-catalog/metastore+credential+location+volume", Modes: m, Gap: gap,
			Create: dbxStorageCreate, Read: dbxStorageRead,
		},
		{Name: "azure/databricks/scim/user+group+service-principal", Modes: m, Gap: gap, Create: dbxSCIMCreate, Read: dbxSCIMRead},
	}
}

const (
	dbxGroup     = "rt-rg-databricks"
	dbxWorkspace = "rt-dbx-workspace"
)

// dbxWorkspaceHost creates the rows' workspace through ARM (a second call
// updates it) and returns its workspace URL host.
func dbxWorkspaceHost(ctx context.Context, inst *servetest.Instance) (string, error) {
	if err := azGroup(ctx, inst, dbxGroup, nil); err != nil {
		return "", err
	}

	c, err := armdatabricks.NewWorkspacesClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return "", err
	}

	p, err := c.BeginCreateOrUpdate(ctx, dbxGroup, dbxWorkspace, armdatabricks.Workspace{
		Location: to.Ptr(azLocation),
		SKU:      &armdatabricks.SKU{Name: to.Ptr("premium")},
		Properties: &armdatabricks.WorkspaceProperties{
			ManagedResourceGroupID: to.Ptr(azGroupID(dbxGroup + "-managed")),
		},
	}, nil)
	if err != nil {
		return "", err
	}

	ws, err := p.PollUntilDone(ctx, azPollOpts())
	if err != nil {
		return "", err
	}

	if ws.Properties == nil || deref(ws.Properties.WorkspaceURL) == "" {
		return "", fmt.Errorf("%w: workspace %s has no workspace URL", errMismatch, dbxWorkspace)
	}

	return *ws.Properties.WorkspaceURL, nil
}

// dbxCreate creates the workspace, then runs fn with a client for it; the
// returned Ref also names the workspace host for the reads.
func dbxCreate(ctx context.Context, e *servetest.Env, fn func(*databricks.WorkspaceClient) (servetest.Ref, error)) (servetest.Ref, error) {
	host, err := dbxWorkspaceHost(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	w, err := databricksClient(e.Inst, host)
	if err != nil {
		return nil, err
	}

	ref, err := fn(w)
	if err != nil {
		return nil, err
	}

	ref["host"] = host

	return ref, nil
}

// dbxRead reads with a client for the row's workspace and observes every
// model the reads return.
func dbxRead(e *servetest.Env, r servetest.Ref, reads func(*databricks.WorkspaceClient) []modelRead) (servetest.Observed, error) {
	w, err := databricksClient(e.Inst, r["host"])
	if err != nil {
		return nil, err
	}

	return observeAll(reads(w))
}

// dbxNewID runs create with a client for the row's workspace after the round
// trip and fails when the new object took the restored object's id.
func dbxNewID(e *servetest.Env, r servetest.Ref, create func(*databricks.WorkspaceClient) (string, error)) error {
	w, err := databricksClient(e.Inst, r["host"])
	if err != nil {
		return err
	}

	id, err := create(w)
	if err != nil {
		return err
	}

	if id == r["id"] {
		return fmt.Errorf("%w: a new object after the round trip reused id %s", errMismatch, id)
	}

	return nil
}

const (
	dbxScope     = "rt-scope"
	dbxSecretKey = "db-password"
	dbxPrincipal = "data-scientists"
)

func dbxSecretsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		if err := w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: dbxScope}); err != nil {
			return nil, err
		}

		if err := w.Secrets.PutSecret(ctx, workspace.PutSecret{Scope: dbxScope, Key: dbxSecretKey, StringValue: "hunter2"}); err != nil {
			return nil, err
		}

		err := w.Secrets.PutAcl(ctx, workspace.PutAcl{Scope: dbxScope, Principal: dbxPrincipal, Permission: workspace.AclPermissionRead})

		return servetest.Ref{}, err
	})
}

func dbxSecretsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"secrets", func() (any, error) {
				return w.Secrets.ListSecretsAll(ctx, workspace.ListSecretsRequest{Scope: dbxScope})
			}},
			{"secret", func() (any, error) {
				return w.Secrets.GetSecret(ctx, workspace.GetSecretRequest{Scope: dbxScope, Key: dbxSecretKey})
			}},
			{"acl", func() (any, error) {
				return w.Secrets.GetAcl(ctx, workspace.GetAclRequest{Scope: dbxScope, Principal: dbxPrincipal})
			}},
		}
	})
}

func dbxTokenCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		tok, err := w.Tokens.Create(ctx, settings.CreateTokenRequest{Comment: "rt-token", LifetimeSeconds: 3600})
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": tok.TokenInfo.TokenId}, nil
	})
}

func dbxTokenRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"token", func() (any, error) {
			all, err := w.Tokens.ListAll(ctx)
			if err != nil {
				return nil, err
			}

			for _, t := range all {
				if t.TokenId == r["id"] {
					return t, nil
				}
			}

			return nil, fmt.Errorf("%w: token %s is not listed", servetest.ErrNotFound, r["id"])
		}}}
	})
}

func dbxTokenCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		tok, err := w.Tokens.Create(ctx, settings.CreateTokenRequest{Comment: "rt-token-2"})
		if err != nil {
			return "", err
		}

		return tok.TokenInfo.TokenId, nil
	})
}

func dbxGitCredentialCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		c, err := w.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{
			GitProvider: "gitHub", GitUsername: "octocat", PersonalAccessToken: "ghp_roundtrip",
		})
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": strconv.FormatInt(c.CredentialId, 10)}, nil
	})
}

func dbxGitCredentialRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	id, err := strconv.ParseInt(r["id"], 10, 64)
	if err != nil {
		return nil, err
	}

	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"credential", func() (any, error) { return w.GitCredentials.GetByCredentialId(ctx, id) }}}
	})
}

func dbxGitCredentialCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		c, err := w.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{GitProvider: "gitLab", GitUsername: "second"})
		if err != nil {
			return "", err
		}

		return strconv.FormatInt(c.CredentialId, 10), nil
	})
}

func dbxRepoCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		repo, err := w.Repos.Create(ctx, workspace.CreateRepoRequest{
			Url: "https://github.com/example/roundtrip.git", Provider: "gitHub", Path: "/Repos/rt/roundtrip",
		})
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": strconv.FormatInt(repo.Id, 10)}, nil
	})
}

func dbxRepoRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	id, err := strconv.ParseInt(r["id"], 10, 64)
	if err != nil {
		return nil, err
	}

	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"repo", func() (any, error) { return w.Repos.GetByRepoId(ctx, id) }}}
	})
}

func dbxRepoCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		repo, err := w.Repos.Create(ctx, workspace.CreateRepoRequest{
			Url: "https://github.com/example/second.git", Provider: "gitHub", Path: "/Repos/rt/second",
		})
		if err != nil {
			return "", err
		}

		return strconv.FormatInt(repo.Id, 10), nil
	})
}

const (
	dbxDBFSDir  = "/rt/dir"
	dbxDBFSFile = dbxDBFSDir + "/kept.txt"
	dbxDBFSBody = "dbfs bytes kept across the round trip"
)

func dbxDBFSCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		if err := w.Dbfs.Mkdirs(ctx, files.MkDirs{Path: dbxDBFSDir}); err != nil {
			return nil, err
		}

		err := w.Dbfs.Put(ctx, files.Put{
			Path: dbxDBFSFile, Contents: base64.StdEncoding.EncodeToString([]byte(dbxDBFSBody)), Overwrite: true,
		})

		return servetest.Ref{}, err
	})
}

func dbxDBFSRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"dir", func() (any, error) { return w.Dbfs.GetStatusByPath(ctx, dbxDBFSDir) }},
			{"file", func() (any, error) { return w.Dbfs.GetStatusByPath(ctx, dbxDBFSFile) }},
			{"file.body", func() (any, error) {
				b, err := w.Dbfs.ReadFile(ctx, dbxDBFSFile)

				return string(b), err
			}},
		}
	})
}

const (
	dbxNotebookDir  = "/Users/rt@example.com"
	dbxNotebookPath = dbxNotebookDir + "/kept"
	dbxNotebookBody = "print('kept across the round trip')"
)

func dbxNotebookCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		if err := w.Workspace.MkdirsByPath(ctx, dbxNotebookDir); err != nil {
			return nil, err
		}

		if err := w.Workspace.Import(ctx, workspace.Import{
			Path: dbxNotebookPath, Content: base64.StdEncoding.EncodeToString([]byte(dbxNotebookBody)),
			Format: workspace.ImportFormatSource, Language: workspace.LanguagePython, Overwrite: true,
		}); err != nil {
			return nil, err
		}

		obj, err := w.Workspace.GetStatusByPath(ctx, dbxNotebookPath)
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": strconv.FormatInt(obj.ObjectId, 10)}, nil
	})
}

func dbxNotebookRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"dir", func() (any, error) { return w.Workspace.GetStatusByPath(ctx, dbxNotebookDir) }},
			{"notebook", func() (any, error) { return w.Workspace.GetStatusByPath(ctx, dbxNotebookPath) }},
			{"notebook.body", func() (any, error) {
				rc, err := w.Workspace.Download(ctx, dbxNotebookPath)
				if err != nil {
					return nil, err
				}

				defer rc.Close()

				b, err := io.ReadAll(rc)

				return string(b), err
			}},
		}
	})
}

func dbxNotebookCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		if err := w.Workspace.MkdirsByPath(ctx, dbxNotebookDir+"/second"); err != nil {
			return "", err
		}

		obj, err := w.Workspace.GetStatusByPath(ctx, dbxNotebookDir+"/second")
		if err != nil {
			return "", err
		}

		return strconv.FormatInt(obj.ObjectId, 10), nil
	})
}

func dbxWarehouseCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		wait, err := w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{
			Name: "rt-warehouse", ClusterSize: "Small", AutoStopMins: 30, MaxNumClusters: 2, MinNumClusters: 1,
			EnablePhoton: true, Tags: &sql.EndpointTags{CustomTags: []sql.EndpointTagPair{{Key: "team", Value: "rt"}}},
		})
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": wait.Id}, nil
	})
}

func dbxWarehouseRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"warehouse", func() (any, error) { return w.Warehouses.GetById(ctx, r["id"]) }}}
	})
}

func dbxWarehouseCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		wait, err := w.Warehouses.Create(ctx, sql.CreateWarehouseRequest{Name: "rt-warehouse-2", ClusterSize: "Small"})
		if err != nil {
			return "", err
		}

		return wait.Id, nil
	})
}

func dbxPipelineCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		p, err := w.Pipelines.Create(ctx, pipelines.CreatePipeline{
			Name: "rt-pipeline", Storage: "/mnt/rt", Target: "rtdb", Continuous: true, Development: true,
		})
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": p.PipelineId}, nil
	})
}

func dbxPipelineRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"pipeline", func() (any, error) { return w.Pipelines.GetByPipelineId(ctx, r["id"]) }}}
	})
}

func dbxPipelineCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		p, err := w.Pipelines.Create(ctx, pipelines.CreatePipeline{Name: "rt-pipeline-2"})
		if err != nil {
			return "", err
		}

		return p.PipelineId, nil
	})
}

const dbxEndpoint = "rt-endpoint"

func dbxServingConfig() *dbserving.EndpointCoreConfigInput {
	return &dbserving.EndpointCoreConfigInput{
		ServedEntities: []dbserving.ServedEntityInput{
			{Name: "m", EntityName: "main.default.model", EntityVersion: "1", ScaleToZeroEnabled: true},
		},
		TrafficConfig: &dbserving.TrafficConfig{Routes: []dbserving.Route{{ServedModelName: "m", TrafficPercentage: 100}}},
	}
}

func dbxServingCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		wait, err := w.ServingEndpoints.Create(ctx, dbserving.CreateServingEndpoint{
			Name: dbxEndpoint, Description: "kept across the round trip", Config: dbxServingConfig(),
		})
		if err != nil {
			return nil, err
		}

		ep, err := wait.Get()
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"id": ep.Id}, nil
	})
}

func dbxServingRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"endpoint", func() (any, error) { return w.ServingEndpoints.GetByName(ctx, dbxEndpoint) }}}
	})
}

func dbxServingCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	return dbxNewID(e, r, func(w *databricks.WorkspaceClient) (string, error) {
		wait, err := w.ServingEndpoints.Create(ctx, dbserving.CreateServingEndpoint{Name: dbxEndpoint + "-2", Config: dbxServingConfig()})
		if err != nil {
			return "", err
		}

		ep, err := wait.Get()
		if err != nil {
			return "", err
		}

		return ep.Id, nil
	})
}

const (
	dbxCatalog = "rtcat"
	dbxSchema  = "rtsch"
	dbxTable   = "rttbl"
)

func dbxCatalogCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		if _, err := w.Catalogs.Create(ctx, catalog.CreateCatalog{Name: dbxCatalog, Comment: "kept"}); err != nil {
			return nil, err
		}

		if _, err := w.Schemas.Create(ctx, catalog.CreateSchema{Name: dbxSchema, CatalogName: dbxCatalog, Comment: "kept"}); err != nil {
			return nil, err
		}

		_, err := w.Tables.Create(ctx, catalog.CreateTableRequest{
			Name: dbxTable, CatalogName: dbxCatalog, SchemaName: dbxSchema,
			TableType: catalog.TableTypeManaged, DataSourceFormat: catalog.DataSourceFormatDelta,
		})

		return servetest.Ref{}, err
	})
}

func dbxCatalogRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"catalog", func() (any, error) { return w.Catalogs.GetByName(ctx, dbxCatalog) }},
			{"schema", func() (any, error) { return w.Schemas.GetByFullName(ctx, dbxCatalog+"."+dbxSchema) }},
			{"table", func() (any, error) { return w.Tables.GetByFullName(ctx, dbxCatalog+"."+dbxSchema+"."+dbxTable) }},
		}
	})
}

const (
	dbxCredential = "rt-credential"
	dbxLocation   = "rt-location"
	dbxVolume     = "rtvol"
)

func dbxStorageCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		ms, err := w.Metastores.Create(ctx, catalog.CreateMetastore{
			Name: "rt-metastore", Region: azLocation, StorageRoot: "abfss://root@rtacct.dfs.core.windows.net/",
		})
		if err != nil {
			return nil, err
		}

		if _, err := w.StorageCredentials.Create(ctx, catalog.CreateStorageCredential{
			Name: dbxCredential, Comment: "kept",
			AzureManagedIdentity: &catalog.AzureManagedIdentityRequest{
				AccessConnectorId: azGroupID(dbxGroup) + "/providers/Microsoft.Databricks/accessConnectors/rt-ac",
			},
		}); err != nil {
			return nil, err
		}

		if _, err := w.ExternalLocations.Create(ctx, catalog.CreateExternalLocation{
			Name: dbxLocation, Url: "abfss://data@rtacct.dfs.core.windows.net/dir", CredentialName: dbxCredential, Comment: "kept",
		}); err != nil {
			return nil, err
		}

		_, err = w.Volumes.Create(ctx, catalog.CreateVolumeRequestContent{
			CatalogName: dbxCatalog, SchemaName: dbxSchema, Name: dbxVolume, VolumeType: catalog.VolumeTypeManaged, Comment: "kept",
		})

		return servetest.Ref{"metastore": ms.MetastoreId}, err
	})
}

func dbxStorageRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"metastore", func() (any, error) { return w.Metastores.GetById(ctx, r["metastore"]) }},
			{"credential", func() (any, error) { return w.StorageCredentials.GetByName(ctx, dbxCredential) }},
			{"location", func() (any, error) { return w.ExternalLocations.GetByName(ctx, dbxLocation) }},
			{"volume", func() (any, error) { return w.Volumes.ReadByName(ctx, dbxCatalog+"."+dbxSchema+"."+dbxVolume) }},
		}
	})
}

func dbxSCIMCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		u, err := w.Users.Create(ctx, iam.User{
			UserName: "rt@example.com", DisplayName: "Round Trip", Active: true,
			Emails: []iam.ComplexValue{{Value: "rt@example.com", Primary: true, Type: "work"}},
		})
		if err != nil {
			return nil, err
		}

		g, err := w.Groups.Create(ctx, iam.Group{DisplayName: "rt-engineers", Members: []iam.ComplexValue{{Value: u.Id}}})
		if err != nil {
			return nil, err
		}

		sp, err := w.ServicePrincipals.Create(ctx, iam.ServicePrincipal{DisplayName: "rt-runner", Active: true})
		if err != nil {
			return nil, err
		}

		return servetest.Ref{"user": u.Id, "group": g.Id, "sp": sp.Id}, nil
	})
}

func dbxSCIMRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"user", func() (any, error) { return w.Users.GetById(ctx, r["user"]) }},
			{"group", func() (any, error) { return w.Groups.GetById(ctx, r["group"]) }},
			{"servicePrincipal", func() (any, error) { return w.ServicePrincipals.GetById(ctx, r["sp"]) }},
		}
	})
}
