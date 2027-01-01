//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"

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
	return []servetest.Case{
		{Name: "azure/databricks/secret-scope+secret+acl", Create: dbxSecretsCreate, Read: dbxSecretsRead, Want: dbxSecretsWant()},
		{Name: "azure/databricks/token", Create: dbxTokenCreate, Read: dbxTokenRead, Check: dbxTokenCheck, Want: dbxTokenWant()},
		{
			Name:   "azure/databricks/git-credential",
			Create: dbxGitCredentialCreate, Read: dbxGitCredentialRead, Check: dbxGitCredentialCheck,
			Want: dbxGitCredentialWant(),
		},
		{Name: "azure/databricks/repo", Create: dbxRepoCreate, Read: dbxRepoRead, Check: dbxRepoCheck, Want: dbxRepoWant()},
		{Name: "azure/databricks/dbfs/dir+file", Create: dbxDBFSCreate, Read: dbxDBFSRead, Want: dbxDBFSWant()},
		{
			Name:   "azure/databricks/workspace/dir+notebook",
			Create: dbxNotebookCreate, Read: dbxNotebookRead, Check: dbxNotebookCheck,
			Want: dbxNotebookWant(),
		},
		{
			Name:   "azure/databricks/sql-warehouse",
			Create: dbxWarehouseCreate, Read: dbxWarehouseRead, Check: dbxWarehouseCheck,
			Want: dbxWarehouseWant(),
		},
		{
			Name:   "azure/databricks/pipeline",
			Create: dbxPipelineCreate, Read: dbxPipelineRead, Check: dbxPipelineCheck,
			Want: dbxPipelineWant(),
		},
		{
			Name:   "azure/databricks/serving-endpoint",
			Create: dbxServingCreate, Read: dbxServingRead, Check: dbxServingCheck,
			Want: dbxServingWant(),
		},
		{
			Name: "azure/databricks/unity-catalog/catalog+schema+table", Create: dbxCatalogCreate, Read: dbxCatalogRead,
			Want: dbxCatalogWant(),
		},
		{
			Name:   "azure/databricks/unity-catalog/metastore+credential+location+volume",
			Create: dbxStorageCreate, Read: dbxStorageRead,
			Want: dbxStorageWant(),
		},
		{Name: "azure/databricks/scim/user+group+service-principal", Create: dbxSCIMCreate, Read: dbxSCIMRead, Want: dbxSCIMWant()},
		{Name: "azure/databricks/current-user", Create: dbxCurrentUserCreate, Read: dbxCurrentUserRead, Want: dbxCurrentUserWant()},
	}
}

const (
	dbxGroup     = "rt-rg-databricks"
	dbxWorkspace = "rt-dbx-workspace"
)

// dbxWorkspaceHost creates the rows' workspace through ARM (a second call
// updates it) and returns its workspace URL host.
func dbxWorkspaceHost(ctx context.Context, inst *servetest.Instance, name string) (string, error) {
	return dbxWorkspaceIn(ctx, inst, name, azLocation)
}

// dbxWorkspaceIn is dbxWorkspaceHost for a workspace in another region.
func dbxWorkspaceIn(ctx context.Context, inst *servetest.Instance, name, location string) (string, error) {
	if err := azGroup(ctx, inst, dbxGroup, nil); err != nil {
		return "", err
	}

	c, err := armdatabricks.NewWorkspacesClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return "", err
	}

	p, err := c.BeginCreateOrUpdate(ctx, dbxGroup, name, armdatabricks.Workspace{
		Location: to.Ptr(location),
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
		return "", fmt.Errorf("%w: workspace %s has no workspace URL", errMismatch, name)
	}

	return *ws.Properties.WorkspaceURL, nil
}

// dbxCreate creates the workspace, then runs fn with a client for it; the
// returned Ref also names the workspace host for the reads.
func dbxCreate(ctx context.Context, e *servetest.Env, fn func(*databricks.WorkspaceClient) (servetest.Ref, error)) (servetest.Ref, error) {
	host, err := dbxWorkspaceHost(ctx, e.Inst, dbxWorkspace)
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

// dbxSecretsWant is what dbxSecretsCreate wrote, as dbxSecretsRead reports it.
func dbxSecretsWant() servetest.Observed {
	return servetest.Observed{
		"acl.permission": `"READ"`,
		"acl.principal":  `"data-scientists"`,
		"secret.key":     `"db-password"`,
		"secrets.0.key":  `"db-password"`,
	}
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

// dbxTokenWant is what dbxTokenCreate wrote, as dbxTokenRead reports it.
func dbxTokenWant() servetest.Observed {
	return servetest.Observed{
		"token.comment": `"rt-token"`,
	}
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

// dbxGitCredentialWant is what dbxGitCredentialCreate wrote, as dbxGitCredentialRead reports it.
func dbxGitCredentialWant() servetest.Observed {
	return servetest.Observed{
		"credential.git_provider": `"gitHub"`,
		"credential.git_username": `"octocat"`,
	}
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

// dbxRepoWant is what dbxRepoCreate wrote, as dbxRepoRead reports it.
func dbxRepoWant() servetest.Observed {
	return servetest.Observed{
		"repo.path":     `"/Repos/rt/roundtrip"`,
		"repo.provider": `"gitHub"`,
		"repo.url":      `"https://github.com/example/roundtrip.git"`,
	}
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

// dbxDBFSWant is what dbxDBFSCreate wrote, as dbxDBFSRead reports it.
func dbxDBFSWant() servetest.Observed {
	return servetest.Observed{
		"dir.is_dir": "true",
		"dir.path":   `"/rt/dir"`,
		"file.body.": `"dbfs bytes kept across the round trip"`,
		"file.path":  `"/rt/dir/kept.txt"`,
	}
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

// dbxNotebookWant is what dbxNotebookCreate wrote, as dbxNotebookRead reports it.
func dbxNotebookWant() servetest.Observed {
	return servetest.Observed{
		"dir.path":          `"/Users/rt@example.com"`,
		"notebook.language": `"PYTHON"`,
		"notebook.path":     `"/Users/rt@example.com/kept"`,
	}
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

// dbxWarehouseWant is what dbxWarehouseCreate wrote, as dbxWarehouseRead reports it.
func dbxWarehouseWant() servetest.Observed {
	return servetest.Observed{
		"warehouse.auto_stop_mins":           "30",
		"warehouse.cluster_size":             `"Small"`,
		"warehouse.enable_photon":            "true",
		"warehouse.max_num_clusters":         "2",
		"warehouse.min_num_clusters":         "1",
		"warehouse.name":                     `"rt-warehouse"`,
		"warehouse.tags.custom_tags.0.key":   `"team"`,
		"warehouse.tags.custom_tags.0.value": `"rt"`,
	}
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

// dbxPipelineWant is what dbxPipelineCreate wrote, as dbxPipelineRead reports it.
func dbxPipelineWant() servetest.Observed {
	return servetest.Observed{
		"pipeline.name":             `"rt-pipeline"`,
		"pipeline.spec.continuous":  "true",
		"pipeline.spec.development": "true",
		"pipeline.spec.name":        `"rt-pipeline"`,
		"pipeline.spec.storage":     `"/mnt/rt"`,
		"pipeline.spec.target":      `"rtdb"`,
	}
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

// dbxServingWant is what dbxServingCreate wrote, as dbxServingRead reports it.
func dbxServingWant() servetest.Observed {
	return servetest.Observed{
		"endpoint.config.served_entities.0.entity_name":              `"main.default.model"`,
		"endpoint.config.served_entities.0.entity_version":           `"1"`,
		"endpoint.config.served_entities.0.name":                     `"m"`,
		"endpoint.config.served_entities.0.scale_to_zero_enabled":    "true",
		"endpoint.config.traffic_config.routes.0.served_model_name":  `"m"`,
		"endpoint.config.traffic_config.routes.0.traffic_percentage": "100",
		"endpoint.description":                                       `"kept across the round trip"`,
		"endpoint.name":                                              `"rt-endpoint"`,
	}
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

// dbxCatalogWant is what dbxCatalogCreate wrote, as dbxCatalogRead reports it.
func dbxCatalogWant() servetest.Observed {
	return servetest.Observed{
		"catalog.comment":     `"kept"`,
		"catalog.name":        `"rtcat"`,
		"schema.catalog_name": `"rtcat"`,
		"schema.comment":      `"kept"`,
		"schema.full_name":    `"rtcat.rtsch"`,
		"schema.name":         `"rtsch"`,
		"table.catalog_name":  `"rtcat"`,
		"table.full_name":     `"rtcat.rtsch.rttbl"`,
		"table.name":          `"rttbl"`,
		"table.schema_name":   `"rtsch"`,
	}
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

	// Not dbxCatalog: the rows share a metastore.
	dbxVolumeCatalog = "rtvolcat"
)

func dbxStorageCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(w *databricks.WorkspaceClient) (servetest.Ref, error) {
		ms, err := w.Metastores.Create(ctx, catalog.CreateMetastore{
			Name: "rt-metastore", Region: otherAzLocation, StorageRoot: "abfss://root@rtacct.dfs.core.windows.net/",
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

		if _, err := w.Catalogs.Create(ctx, catalog.CreateCatalog{Name: dbxVolumeCatalog}); err != nil {
			return nil, err
		}

		if _, err := w.Schemas.Create(ctx, catalog.CreateSchema{Name: dbxSchema, CatalogName: dbxVolumeCatalog}); err != nil {
			return nil, err
		}

		_, err = w.Volumes.Create(ctx, catalog.CreateVolumeRequestContent{
			CatalogName: dbxVolumeCatalog, SchemaName: dbxSchema, Name: dbxVolume, VolumeType: catalog.VolumeTypeManaged, Comment: "kept",
		})

		return servetest.Ref{"metastore": ms.MetastoreId}, err
	})
}

// dbxStorageWant is what dbxStorageCreate wrote, as dbxStorageRead reports it.
func dbxStorageWant() servetest.Observed {
	return servetest.Observed{
		"credential.comment":       `"kept"`,
		"credential.name":          `"rt-credential"`,
		"location.comment":         `"kept"`,
		"location.credential_name": `"rt-credential"`,
		"location.name":            `"rt-location"`,
		"location.url":             `"abfss://data@rtacct.dfs.core.windows.net/dir"`,
		"metastore.name":           `"rt-metastore"`,
		"metastore.storage_root":   `"abfss://root@rtacct.dfs.core.windows.net/"`,
		"volume.catalog_name":      `"rtvolcat"`,
		"volume.comment":           `"kept"`,
		"volume.name":              `"rtvol"`,
		"volume.schema_name":       `"rtsch"`,
	}
}

func dbxStorageRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{
			{"metastore", func() (any, error) { return w.Metastores.GetById(ctx, r["metastore"]) }},
			{"credential", func() (any, error) { return w.StorageCredentials.GetByName(ctx, dbxCredential) }},
			{"location", func() (any, error) { return w.ExternalLocations.GetByName(ctx, dbxLocation) }},
			{"volume", func() (any, error) { return w.Volumes.ReadByName(ctx, dbxVolumeCatalog+"."+dbxSchema+"."+dbxVolume) }},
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

// dbxSCIMWant is what dbxSCIMCreate wrote, as dbxSCIMRead reports it.
func dbxSCIMWant() servetest.Observed {
	return servetest.Observed{
		"group.displayName":            `"rt-engineers"`,
		"servicePrincipal.displayName": `"rt-runner"`,
		"user.displayName":             `"Round Trip"`,
		"user.emails.0.primary":        "true",
		"user.emails.0.type":           `"work"`,
		"user.emails.0.value":          `"rt@example.com"`,
		"user.userName":                `"rt@example.com"`,
	}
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

// dbxCurrentUserCreate makes the workspace only: the current user is the
// caller, which nobody creates.
func dbxCurrentUserCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return dbxCreate(ctx, e, func(*databricks.WorkspaceClient) (servetest.Ref, error) { return servetest.Ref{}, nil })
}

// dbxCurrentUserWant is the caller of a request without a checked identity.
func dbxCurrentUserWant() servetest.Observed {
	return servetest.Observed{
		"me.active":           "true",
		"me.emails.0.value":   `"admin@example.com"`,
		"me.groups.0.display": `"admins"`,
		"me.userName":         `"admin@example.com"`,
	}
}

// dbxCurrentUserRead asks who the caller is and which workspace it talks to,
// which must be the one the workspace URL names.
func dbxCurrentUserRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	obs, err := dbxRead(e, r, func(w *databricks.WorkspaceClient) []modelRead {
		return []modelRead{{"me", func() (any, error) { return w.CurrentUser.Me(ctx, iam.MeRequest{}) }}}
	})
	if err != nil {
		return nil, err
	}

	w, err := databricksClient(e.Inst, r["host"])
	if err != nil {
		return nil, err
	}

	id, err := w.CurrentWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}

	if want := fmt.Sprintf("adb-%d.", id); !strings.HasPrefix(r["host"], want) {
		return nil, fmt.Errorf("%w: the workspace id is %d, the workspace URL is %s", errMismatch, id, r["host"])
	}

	return obs, nil
}
