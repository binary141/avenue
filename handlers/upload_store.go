package handlers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"avenue/backend/db"
	"avenue/backend/logger"
	"avenue/backend/sdk"
	"avenue/backend/shared"

	"github.com/spf13/afero"
)

// unlimitedQuota is the user quota value meaning "no storage limit".
const unlimitedQuota = 0

// maxParentFieldBytes bounds the "parent" multipart field, which only ever
// holds a folder UUID.
const maxParentFieldBytes = 1024

// multipartOverheadBytes is headroom on top of the file size limit for the
// request body's multipart framing (boundaries, part headers and the small
// form fields). The file part itself is limited exactly by copyAtMost, so a
// file at the advertised limit isn't rejected because of this framing.
const multipartOverheadBytes = 64 << 10

var (
	errFileTooLarge = errors.New("file too large")

	// errClientRead marks a failure reading the client's request body, as
	// opposed to a failure on our side (disk, database).
	errClientRead = errors.New("unable to read request body")
)

// clientReader marks the errors of the wrapped client body reader with
// errClientRead so a caller copying from it into a blob can tell them apart
// from errors writing the blob.
type clientReader struct{ r io.Reader }

func (cr clientReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = fmt.Errorf("%w: %w", errClientRead, err)
	}
	return n, err
}

// readFailureStatus maps a failure reading the client's request body to a
// status: 413 when the body hit the size limit, otherwise 400 since the
// client sent something unreadable or cut the connection.
func readFailureStatus(err error) int {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// uploadFailureStatus maps an error from storeFilePart to a status: 413 for a
// file over the limit, 400 for a body the client sent badly, else 500.
func uploadFailureStatus(err error) int {
	if errors.Is(err, errFileTooLarge) || errors.Is(err, http.ErrBodyReadAfterClose) {
		return http.StatusRequestEntityTooLarge
	}
	if errors.Is(err, errClientRead) {
		return readFailureStatus(err)
	}
	return http.StatusInternalServerError
}

// copyAtMost copies src to dst and returns errFileTooLarge if src holds more
// than limit bytes. A negative limit means nothing more may be written.
func copyAtMost(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	if limit < 0 {
		return 0, errFileTooLarge
	}
	// One extra byte tells "exactly at the limit" apart from "over it".
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, errFileTooLarge
	}
	return n, nil
}

// computeUploadLimit derives the max upload size a user may use for a single
// request. An unlimitedQuota means the limit is just envMax. With a quota,
// usage at or beyond it returns true for the second value (over quota);
// otherwise the limit is whichever is smaller of the remaining quota and
// envMax.
func computeUploadLimit(quota, used, envMax int64) (int64, bool) {
	if quota == unlimitedQuota {
		return envMax, false
	}

	if used >= quota {
		return 0, true
	}

	remaining := quota - used
	if remaining < envMax {
		return remaining, false
	}
	return envMax, false
}

// userUploadLimit is computeUploadLimit for user, looking up their current
// usage only when they have a quota to compare it with.
func userUploadLimit(user sdk.User, envMax int64) (int64, bool, error) {
	var used int64
	if user.Quota != unlimitedQuota {
		var err error
		used, err = db.GetUserUsage(user.ID)
		if err != nil {
			return 0, false, err
		}
	}

	limit, overQuota := computeUploadLimit(user.Quota, used, envMax)
	return limit, overQuota, nil
}

// splitFileName returns the base name of a client-supplied file name (so a
// path in it can't place the file elsewhere) and its lowercased extension
// without the dot.
func splitFileName(raw string) (string, string) {
	name := filepath.Base(raw)
	return name, fileExtension(name)
}

// fileExtension returns name's lowercased extension without the dot.
func fileExtension(name string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
}

// readSniff reads up to shared.CONTENTSNIFFLEN leading bytes of r, which is
// enough for http.DetectContentType. A short or empty r is not an error.
func readSniff(r io.Reader) ([]byte, error) {
	buf := make([]byte, shared.CONTENTSNIFFLEN)
	// ReadFull fills the buffer across short reads; a short file surfaces as
	// io.EOF / io.ErrUnexpectedEOF with n < len(buf).
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:n], nil
}

// sniffAndHash detects the content type of r from its leading bytes and
// returns it with the hex sha256 digest of everything r holds.
func sniffAndHash(r io.Reader) (string, string, error) {
	head, err := readSniff(r)
	if err != nil {
		return "", "", fmt.Errorf("unable to read content to sniff: %w", err)
	}

	hasher := sha256.New()
	hasher.Write(head)
	if _, err := io.Copy(hasher, r); err != nil {
		return "", "", fmt.Errorf("unable to checksum content: %w", err)
	}
	return http.DetectContentType(head), hex.EncodeToString(hasher.Sum(nil)), nil
}

// createBlob creates the (empty) blob for fileID, and its shard directory.
func (s *Server) createBlob(fileID string) (afero.File, error) {
	if err := shared.EnsureBlobDir(s.fs, fileID); err != nil {
		return nil, fmt.Errorf("unable to ensure blob dir for '%s': %w", fileID, err)
	}
	dst, err := s.fs.Create(shared.BlobPath(fileID))
	if err != nil {
		return nil, fmt.Errorf("unable to create blob for '%s': %w", fileID, err)
	}
	return dst, nil
}

// discardUpload removes a partly stored upload's blob and file record. It only
// logs failures: the caller is already reporting the error that got us here.
func (s *Server) discardUpload(fileID string, ownerID int64) {
	if err := s.fs.Remove(shared.BlobPath(fileID)); err != nil && !errors.Is(err, afero.ErrFileNotFound) {
		logger.Errorf("upload rollback: remove blob %s: %v", fileID, err)
	}
	if err := db.DeleteFile(fileID, strconv.FormatInt(ownerID, 10)); err != nil {
		logger.Errorf("upload rollback: %v", err)
	}
}

// storeFilePart stores a multipart file part as a new file owned by ownerID
// in parent, accepting at most limit bytes. It returns the finished file
// record, or an error (see uploadFailureStatus) after rolling back whatever
// it had created, so the caller has nothing to clean up.
func (s *Server) storeFilePart(part *multipart.Part, ownerID int64, parent string, limit int64) (sdk.File, error) {
	body := clientReader{part}
	head, err := readSniff(body)
	if err != nil {
		return sdk.File{}, err
	}

	filename, extension := splitFileName(part.FileName())
	file := sdk.File{
		Name:      filename,
		Extension: extension,
		MimeType:  http.DetectContentType(head),
		Parent:    parent,
		CreatedBy: ownerID,
		CreatedAt: time.Now().UTC(),
	}
	file.UUID, err = db.CreateFile(&file)
	if err != nil {
		return sdk.File{}, fmt.Errorf("unable to create file record: %w", err)
	}

	file.FileSize, file.Checksum, err = s.writeBlob(file.UUID, io.MultiReader(bytes.NewReader(head), body), limit)
	if err == nil {
		err = finishUpload(file)
	}
	if err != nil {
		s.discardUpload(file.UUID, ownerID)
		return sdk.File{}, err
	}
	return file, nil
}

// writeBlob streams src into the blob for fileID, failing with errFileTooLarge
// past limit bytes, and returns the number of bytes written and their hex
// sha256 digest.
func (s *Server) writeBlob(fileID string, src io.Reader, limit int64) (int64, string, error) {
	dst, err := s.createBlob(fileID)
	if err != nil {
		return 0, "", err
	}

	hasher := sha256.New()
	size, err := copyAtMost(io.MultiWriter(dst, hasher), src, limit)
	// Close can surface deferred write errors, so a failure here means the
	// blob may be incomplete.
	if closeErr := dst.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("unable to close blob for '%s': %w", fileID, closeErr)
	}
	if err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(hasher.Sum(nil)), nil
}

// finishUpload records the stored file's final size and checksum, and applies
// its size to the owner's quota usage.
func finishUpload(file sdk.File) error {
	ownerID := strconv.FormatInt(file.CreatedBy, 10)
	if err := db.UpdateFile(file, ownerID); err != nil {
		return fmt.Errorf("unable to update file size: %w", err)
	}

	// CreateFile applied a FileSize of 0 to the usage, so the real size is
	// applied here exactly once.
	if err := db.UpdateUsage(file.CreatedBy, file.FileSize); err != nil {
		return fmt.Errorf("unable to update user quota usage: %w", err)
	}
	return nil
}
