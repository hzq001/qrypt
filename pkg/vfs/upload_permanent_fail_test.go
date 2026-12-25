package vfs_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yinzhenyu/qrypt/pkg/drive"
	"github.com/yinzhenyu/qrypt/pkg/vfs"
)

func newPermanentFailFS(t *testing.T) (*vfs.VFS, *drive.FakeDriver) {
	t.Helper()
	d := drive.NewFakeDriver()
	d.ErrPutSource = fmt.Errorf("%w: permanent", drive.ErrAuth)
	fs, err := vfs.New(d, vfs.Options{StorageDir: t.TempDir(), UploadDelay: testUploadDelay})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fs.Start(ctx)
	t.Cleanup(func() { stopVFS(t, fs) })

	if _, err := fs.Mkdir(ctx, "/d"); err != nil {
		t.Fatal(err)
	}
	writeAndFlush(t, fs, "/d/f.txt", "content")
	waitForPermanentFail(t, fs, "/d/f.txt")
	return fs, d
}

func waitForPermanentFail(t *testing.T, fs *vfs.VFS, path string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, pending := range fs.PendingUploads() {
			if pending.Path == path && pending.PermanentFail {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("upload %q never became permanent: %+v", path, fs.PendingUploads())
}

// TestRemoveClearsPermanentlyFailedPending pins that rm cascades to a
// terminal pending record when the remote lookup succeeds; otherwise the
// record would block idle forever with no user-visible way to clear it.
func TestRemoveClearsPermanentlyFailedPending(t *testing.T) {
	fs, _ := newPermanentFailFS(t)
	if err := fs.Remove(context.Background(), "/d/f.txt"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if pending := fs.PendingUploads(); len(pending) != 0 {
		t.Fatalf("pending after remove = %+v, want none", pending)
	}
}

// TestRemovePermanentFailureReportsRecovery pins the terminal error path:
// when the same backend failure also blocks the remote lookup, rm cannot
// safely decide whether an older remote object exists and must point at the
// offline cleanup command instead of silently dropping the record.
func TestRemovePermanentFailureReportsRecovery(t *testing.T) {
	fs, d := newPermanentFailFS(t)
	d.ErrList = fmt.Errorf("%w: auth expired", drive.ErrAuth)
	err := fs.Remove(context.Background(), "/d/f.txt")
	if err == nil {
		t.Fatal("Remove error = nil, want reconciliation failure")
	}
	if !strings.Contains(err.Error(), "journal prune --failed") {
		t.Fatalf("Remove error lacks recovery guidance: %v", err)
	}
	if pending := fs.PendingUploads(); len(pending) != 1 {
		t.Fatalf("pending after failed remove = %+v, want the terminal record kept", pending)
	}
}

type rejectEmptyUploadDriver struct {
	*drive.FakeDriver
}

func (d *rejectEmptyUploadDriver) PutSource(ctx context.Context, req drive.UploadRequest) (drive.Entry, error) {
	if req.Source.Size() == 0 {
		return drive.Entry{}, drive.NonRetryable(fmt.Errorf("empty files are not allowed"))
	}
	return d.FakeDriver.PutSource(ctx, req)
}

func TestWriteAfterZeroBytePermanentFailureRotatesAndUploads(t *testing.T) {
	base := drive.NewFakeDriver()
	d := &rejectEmptyUploadDriver{FakeDriver: base}
	storageDir := t.TempDir()
	fs, err := vfs.New(d, vfs.Options{StorageDir: storageDir, UploadDelay: testUploadDelay})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fs.Start(ctx)
	t.Cleanup(func() { stopVFS(t, fs) })

	if _, err := fs.Mkdir(ctx, "/d"); err != nil {
		t.Fatal(err)
	}
	const target = "/d/._meta.mp3"
	if err := fs.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	if err := fs.Flush(ctx, target); err != nil {
		t.Fatal(err)
	}
	waitForPermanentFail(t, fs, target)
	failedPending := fs.PendingUploads()
	if len(failedPending) != 1 || failedPending[0].Size != 0 {
		t.Fatalf("failed pending = %+v, want single 0-byte permanent failure", failedPending)
	}
	failedFID := failedPending[0].FID

	payload := bytes.Repeat([]byte("a"), 4096)
	if _, err := fs.WriteAt(ctx, target, payload, 0); err != nil {
		t.Fatalf("WriteAt after permanent fail: %v", err)
	}
	if err := fs.Flush(ctx, target); err != nil {
		t.Fatalf("Flush after permanent fail: %v", err)
	}
	pendingAfterWrite := fs.PendingUploads()
	if len(pendingAfterWrite) != 1 {
		t.Fatalf("pending after rewrite = %+v, want 1", pendingAfterWrite)
	}
	if pendingAfterWrite[0].FID == failedFID {
		t.Fatalf("rewrite reused permanently failed FID %q instead of rotating", failedFID)
	}
	if pendingAfterWrite[0].PermanentFail {
		t.Fatalf("rewrite kept PermanentFail=true: %+v", pendingAfterWrite[0])
	}

	waitNoPending(t, fs)
	rc, err := fs.ReadStream(ctx, target)
	if err != nil {
		t.Fatalf("ReadStream after upload: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content len=%d, want %d", len(got), len(payload))
	}
	stagingEntries, err := os.ReadDir(filepath.Join(storageDir, "staging"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range stagingEntries {
		if strings.HasSuffix(entry.Name(), ".staging") {
			t.Errorf("orphan staging file left behind: %s", entry.Name())
		}
	}
}

func TestCreateWriteReplaceLongFileName(t *testing.T) {
	d := drive.NewFakeDriver()
	fs, err := vfs.New(d, vfs.Options{StorageDir: t.TempDir(), UploadDelay: testUploadDelay})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fs.Start(ctx)
	t.Cleanup(func() { stopVFS(t, fs) })

	dir := ""
	for _, seg := range []string{"mac", "666", "d", "PG", "JN7PAIB3YI5N2BE7PHHS7IGYVLZRB7"} {
		dir += "/" + seg
		if _, err := fs.Mkdir(ctx, dir); err != nil {
			t.Fatal(err)
		}
	}
	longName := strings.Repeat("E", 214) + ".c9r"
	target := dir + "/" + longName

	writeAndFlush(t, fs, target, "first-version")
	waitNoPending(t, fs)

	// Overwriting an existing long-named file exercises TemporaryUploadName too.
	writeAndFlush(t, fs, target, "second-version")
	waitNoPending(t, fs)

	rc, err := fs.ReadStream(ctx, target)
	if err != nil {
		t.Fatalf("ReadStream long file: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "second-version" {
		t.Fatalf("long file content = %q, want second-version", string(got))
	}
}
