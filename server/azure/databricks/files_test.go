package databricks_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/service/files"
	"github.com/databricks/databricks-sdk-go/service/workspace"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
)

func TestSDKWorkspaceFilesSurviveRestorePerWorkspace(t *testing.T) {
	restored, _ := checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		if err := w.Workspace.MkdirsByPath(ctx, "/Users/a"); err != nil {
			return err
		}

		return w.Workspace.Import(ctx, workspace.Import{
			Path: "/Users/a/nb", Content: base64.StdEncoding.EncodeToString([]byte("print(1)")),
			Format: workspace.ImportFormatSource, Language: workspace.LanguagePython,
		})
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		objects, err := w.Workspace.ListAll(ctx, workspace.ListWorkspaceRequest{Path: "/Users/a"})
		if err != nil {
			return nil, err
		}

		nb, err := w.Workspace.Export(ctx, workspace.ExportRequest{Path: "/Users/a/nb", Format: workspace.ExportFormatSource})

		return []any{objects, nb}, err
	})

	ctx := context.Background()

	nb, err := restored.Workspace.GetStatusByPath(ctx, "/Users/a/nb")
	require.NoError(t, err)
	require.NoError(t, restored.Workspace.MkdirsByPath(ctx, "/Users/b"))

	next, err := restored.Workspace.GetStatusByPath(ctx, "/Users/b")
	require.NoError(t, err)
	require.Greater(t, next.ObjectId, nb.ObjectId)
}

func TestSDKDbfsSurvivesRestorePerWorkspace(t *testing.T) {
	var handle int64

	restored, _ := checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		if err := w.Dbfs.WriteFile(ctx, "/d/f", []byte("body")); err != nil {
			return err
		}

		stream, err := w.Dbfs.Create(ctx, files.Create{Path: "/d/stream"})
		if err != nil {
			return err
		}

		handle = stream.Handle

		return w.Dbfs.AddBlock(ctx, files.AddBlock{Handle: handle, Data: base64.StdEncoding.EncodeToString([]byte("part1-"))})
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		entries, err := w.Dbfs.ListAll(ctx, files.ListDbfsRequest{Path: "/d"})
		if err != nil {
			return nil, err
		}

		body, err := w.Dbfs.ReadFile(ctx, "/d/f")

		return []any{entries, body}, err
	})

	// The upload that was open goes on.
	ctx := context.Background()
	require.NoError(t, restored.Dbfs.AddBlock(ctx, files.AddBlock{Handle: handle, Data: base64.StdEncoding.EncodeToString([]byte("part2"))}))
	require.NoError(t, restored.Dbfs.Close(ctx, files.Close{Handle: handle}))

	got, err := restored.Dbfs.ReadFile(ctx, "/d/stream")
	require.NoError(t, err)
	require.Equal(t, "part1-part2", string(got))
}

func TestSDKReposSurviveRestorePerWorkspace(t *testing.T) {
	var id int64

	restored, _ := checkSurvivesRestore(t, func(ctx context.Context, w *databricks.WorkspaceClient) error {
		made, err := w.Repos.Create(ctx, workspace.CreateRepoRequest{
			Url: "https://github.com/example/demo.git", Provider: "gitHub", Path: "/Repos/a/demo",
		})
		if err != nil {
			return err
		}

		id = made.Id

		return w.Repos.Update(ctx, workspace.UpdateRepoRequest{RepoId: id, Tag: "v1"})
	}, func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error) {
		repos, err := w.Repos.ListAll(ctx, workspace.ListReposRequest{})

		return []any{repos}, err
	})

	next, err := restored.Repos.Create(context.Background(), workspace.CreateRepoRequest{Url: "https://github.com/example/b.git", Provider: "gitHub"})
	require.NoError(t, err)
	require.NotEqual(t, id, next.Id)
}

// TestSDKWorkspaceUpload sends the content as a multipart form, as the Upload
// helper and the Terraform databricks_workspace_file resource do.
func TestSDKWorkspaceUpload(t *testing.T) {
	ctx := context.Background()
	w := workspaceClient(t, cloudemu.NewAzure(), "")

	require.NoError(t, w.Workspace.Upload(ctx, "/settings.txt", strings.NewReader("env=dev"), workspace.UploadFormat(workspace.ImportFormatAuto)))

	st, err := w.Workspace.GetStatusByPath(ctx, "/settings.txt")
	require.NoError(t, err)
	require.Equal(t, workspace.ObjectTypeFile, st.ObjectType)

	got, err := w.Workspace.Export(ctx, workspace.ExportRequest{Path: "/settings.txt"})
	require.NoError(t, err)
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("env=dev")), got.Content)
	require.Equal(t, "SOURCE", got.FileType)

	require.Error(t, w.Workspace.Upload(ctx, "/settings.txt", strings.NewReader("x"), workspace.UploadFormat(workspace.ImportFormatAuto)))
	require.NoError(t, w.Workspace.Upload(ctx, "/settings.txt", strings.NewReader("x"),
		workspace.UploadFormat(workspace.ImportFormatAuto), workspace.UploadOverwrite()))
}

// TestSDKFileErrorCodes checks the codes and the status 400 that these two
// APIs answer in place of the usual 404 and 409.
func TestSDKFileErrorCodes(t *testing.T) {
	ctx := context.Background()
	w := workspaceClient(t, cloudemu.NewAzure(), "")

	require.NoError(t, w.Workspace.MkdirsByPath(ctx, "/a/b"))
	require.NoError(t, w.Dbfs.Put(ctx, files.Put{Path: "/f"}))
	require.NoError(t, w.Workspace.Import(ctx, workspace.Import{Path: "/n"}))

	for want, err := range map[string]error{
		"DIRECTORY_NOT_EMPTY":     w.Workspace.Delete(ctx, workspace.Delete{Path: "/a"}),
		"RESOURCE_ALREADY_EXISTS": w.Dbfs.Put(ctx, files.Put{Path: "/f"}),
		"RESOURCE_DOES_NOT_EXIST": w.Dbfs.AddBlock(ctx, files.AddBlock{Handle: 9}),
		"INVALID_PARAMETER_VALUE": w.Workspace.Delete(ctx, workspace.Delete{Path: "/", Recursive: true}),
	} {
		var apiErr *apierr.APIError

		require.ErrorAs(t, err, &apiErr, want)
		require.Equal(t, want, apiErr.ErrorCode)
		require.Equal(t, 400, apiErr.StatusCode)
	}
}
