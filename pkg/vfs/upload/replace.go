package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/yinzhenyu/qrypt/pkg/drive"
	"github.com/yinzhenyu/qrypt/pkg/logging"
)

type uploadTarget struct {
	UploadName      string
	ReplaceExisting []drive.Entry
	AlreadyReplaced bool
}

func prepareUploadTargetFromEntries(entries []drive.Entry, name, fid, replaceUploadID string) (uploadTarget, []drive.Entry) {
	target := uploadTarget{UploadName: name}
	tempName := TemporaryUploadName(name, fid)
	var stale []drive.Entry
	for _, entry := range entries {
		if entry.IsDir {
			continue
		}
		switch entry.Name {
		case name:
			if replaceUploadID != "" && entry.ID == replaceUploadID {
				target.AlreadyReplaced = true
				continue
			}
			target.ReplaceExisting = append(target.ReplaceExisting, entry)
		case tempName:
			if replaceUploadID != "" && entry.ID == replaceUploadID {
				continue
			}
			stale = append(stale, entry)
		}
	}
	if len(target.ReplaceExisting) > 0 {
		target.UploadName = tempName
	}
	return target, stale
}
func replaceUploadedFile(ctx context.Context, remote RemoteOps, uploaded drive.Entry, existing []drive.Entry, finalName string) (drive.Entry, error) {
	for _, entry := range existing {
		logging.L.InfofEvery("vfs.remove_existing_after_upload", time.Second, "[VFS] removing existing file after replacement upload parent=%q name=%q id=%q size=%d", entry.ParentID, entry.Name, entry.ID, entry.Size)
		if err := remote.Remove(ctx, entry); err != nil {
			return drive.Entry{}, err
		}
	}
	renamed, err := remote.Rename(ctx, uploaded, finalName)
	if err != nil {
		return drive.Entry{}, err
	}
	return renamed, nil
}
func TemporaryUploadName(name, fid string) string {
	if fid == "" {
		fid = StagingFID(name)
	}
	full := ".qrypt-upload-" + fid + "-" + name
	if len(full) <= maxTemporaryUploadNameBytes {
		return full
	}
	const prefix = ".qrypt-upload-"
	sum := sha256.Sum256([]byte(fid + "\x00" + name))
	hash16 := hex.EncodeToString(sum[:8])
	nameMax := maxTemporaryUploadNameBytes - len(prefix) - len(hash16) - 1
	trimmed := truncateUTF8(name, nameMax)
	if trimmed == "" {
		return prefix + hash16
	}
	return prefix + hash16 + "-" + trimmed
}
func validateUploadedEntry(entry drive.Entry, name string, size int64) error {
	if entry.ID == "" {
		return fmt.Errorf("%w: vfs: upload returned empty entry id", drive.ErrInvalidInput)
	}
	if entry.Size != size {
		return fmt.Errorf("%w: vfs: upload returned size %d, expected %d", drive.ErrInvalidInput, entry.Size, size)
	}
	if entry.Name != "" && entry.Name != name {
		return fmt.Errorf("%w: vfs: upload returned name %q, expected %q", drive.ErrInvalidInput, entry.Name, name)
	}
	return nil
}
