package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// CheckGCPUploadedSource refuses a function whose sourceUploadUrl held nothing:
// one the server did not mint, one already used or one nothing was uploaded to.
func CheckGCPUploadedSource(code []byte) error {
	if len(code) > 0 {
		return nil
	}

	return cerrors.New(cerrors.InvalidArgument, "unknown or already-consumed sourceUploadUrl")
}

// CheckGCPSourceArchive refuses a function whose sourceArchiveUrl is an empty object.
func CheckGCPSourceArchive(archiveURL string, code []byte) error {
	if len(code) > 0 {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "sourceArchiveUrl %q resolves to an empty object", archiveURL)
}
