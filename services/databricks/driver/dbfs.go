package driver

import "context"

// DBFS is the Databricks file system of a workspace. Paths are absolute, and
// every workspace has the root directory "/".
// It is an optional capability of a DataPlane, found by type assertion.
type DBFS interface {
	// MakeDBFSDirs creates a directory with its missing parents.
	MakeDBFSDirs(ctx context.Context, workspaceID, path string) error
	// PutDBFSFile writes a file and creates its missing parents.
	PutDBFSFile(ctx context.Context, workspaceID, path string, data []byte, overwrite bool) error
	// OpenDBFSStream starts an upload in blocks. The file appears when the
	// stream is closed.
	OpenDBFSStream(ctx context.Context, workspaceID, path string, overwrite bool) (handle int64, err error)
	AppendDBFSStream(ctx context.Context, workspaceID string, handle int64, data []byte) error
	CloseDBFSStream(ctx context.Context, workspaceID string, handle int64) error
	DeleteDBFS(ctx context.Context, workspaceID, path string, recursive bool) error
	GetDBFSStatus(ctx context.Context, workspaceID, path string) (*DBFSEntry, error)
	// ListDBFS lists what is directly in a directory, or the one file at path.
	ListDBFS(ctx context.Context, workspaceID, path string) ([]DBFSEntry, error)
	// ReadDBFSFile returns up to length bytes from offset, or the rest of the
	// file for a length of 0.
	ReadDBFSFile(ctx context.Context, workspaceID, path string, offset, length int64) ([]byte, error)
}

// DBFSEntry is a file or a directory.
type DBFSEntry struct {
	Path  string
	IsDir bool
	Size  int64
}
