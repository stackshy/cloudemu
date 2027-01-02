package driver

import "context"

// Types of a workspace object.
const (
	WorkspaceNotebook  = "NOTEBOOK"
	WorkspaceDirectory = "DIRECTORY"
	WorkspaceFile      = "FILE"
)

// WorkspaceFormatAuto lets an import choose between a file and a notebook by
// the extension and the first line of the content.
const WorkspaceFormatAuto = "AUTO"

// ReasonDirectoryNotEmpty names the failure of a delete that is not recursive.
const ReasonDirectoryNotEmpty = "DIRECTORY_NOT_EMPTY"

// WorkspaceFiles is the tree of notebooks, files and directories of a
// workspace. Every workspace has the root directory "/".
// It is an optional capability of a DataPlane, found by type assertion.
type WorkspaceFiles interface {
	ImportWorkspaceObject(ctx context.Context, workspaceID string, in *WorkspaceImport) error
	// ExportWorkspaceObject returns the content of a notebook or a file.
	ExportWorkspaceObject(ctx context.Context, workspaceID, path string) ([]byte, error)
	GetWorkspaceObject(ctx context.Context, workspaceID, path string) (*WorkspaceObject, error)
	// ListWorkspaceObjects lists what is directly in a directory.
	ListWorkspaceObjects(ctx context.Context, workspaceID, path string) ([]WorkspaceObject, error)
	// MakeWorkspaceDirs creates a directory with its missing parents.
	MakeWorkspaceDirs(ctx context.Context, workspaceID, path string) error
	DeleteWorkspaceObject(ctx context.Context, workspaceID, path string, recursive bool) error
}

// WorkspaceImport is a notebook or a file to write.
type WorkspaceImport struct {
	Path      string
	Format    string
	Language  string // of a notebook; PYTHON when empty
	Content   []byte
	Overwrite bool
}

// WorkspaceObject describes one object of the tree.
type WorkspaceObject struct {
	Path     string
	Type     string
	Language string // of a notebook
	ID       int64
}

// WorkspaceExportFormats knows the format a workspace export is in.
type WorkspaceExportFormats interface {
	// ExportFormat returns requested, or SOURCE when it is empty.
	ExportFormat(requested string) string
}
