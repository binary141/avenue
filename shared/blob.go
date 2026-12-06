package shared

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/afero"
)

const (
	// shardLen is the number of UUID characters used for the two shard levels.
	shardLen = 4
	// probe is the file CheckBlobRootWritable creates and removes.
	probe = ".avenue-write-check"
)

// BlobPath returns the on-disk path for a file blob, sharded two levels
// deep by the first four characters of its UUID (e.g. "ab/cd/abcd1234-...").
// Flat directories holding hundreds of thousands of files degrade badly on
// most local filesystems, so blobs are spread across a fixed set of shard
// directories instead of one directory per user.
func BlobPath(uuid string) string {
	return blobDir(uuid) + "/" + uuid
}

// blobDir is the shard directory for uuid. IDs are server-generated UUIDs, but
// a short one must not panic a request (slicing out of range), so it is padded
// with '_' to fill the two shard levels.
func blobDir(uuid string) string {
	shards := uuid
	if len(shards) < shardLen {
		shards += strings.Repeat("_", shardLen-len(shards))
	}
	return "/" + shards[0:2] + "/" + shards[2:4]
}

// CheckBlobRootWritable verifies that the blob root can be written to by
// creating and removing a probe file at its top level. Run at startup so a
// misconfigured or read-only UPLOAD_DIR fails immediately instead of on the
// first upload.
func CheckBlobRootWritable(fs afero.Fs) error {
	f, err := fs.OpenFile(probe, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("unable to create write probe '%s': %w", probe, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("unable to close write probe '%s': %w", probe, err)
	}
	if err := fs.Remove(probe); err != nil {
		return fmt.Errorf("unable to remove write probe '%s': %w", probe, err)
	}
	return nil
}

// EnsureBlobDir creates the shard directory that BlobPath(uuid) lives in, if
// it doesn't already exist.
func EnsureBlobDir(fs afero.Fs, uuid string) error {
	dir := blobDir(uuid)
	exists, err := afero.DirExists(fs, dir)
	if err != nil {
		return fmt.Errorf("unable to check blob dir '%s': %w", dir, err)
	}
	if exists {
		return nil
	}
	if err := fs.MkdirAll(dir, os.ModePerm); err != nil {
		return fmt.Errorf("unable to create blob dir '%s': %w", dir, err)
	}
	return nil
}
