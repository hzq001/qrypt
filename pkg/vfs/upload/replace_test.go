package upload

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yinzhenyu/qrypt/pkg/drive"
)

type recordingRemoteOps struct {
	canWrite bool
	entries  []drive.Entry
	removed  []string
	renamed  []string
}

func (b *recordingRemoteOps) CanWrite() bool {
	return b.canWrite
}

func (b *recordingRemoteOps) List(context.Context, string) ([]drive.Entry, error) {
	return append([]drive.Entry(nil), b.entries...), nil
}

func (b *recordingRemoteOps) PutSource(context.Context, drive.UploadRequest) (drive.Entry, error) {
	return drive.Entry{}, nil
}

func (b *recordingRemoteOps) Remove(_ context.Context, entry drive.Entry) error {
	b.removed = append(b.removed, entry.ID)
	return nil
}

func (b *recordingRemoteOps) Rename(_ context.Context, entry drive.Entry, newName string) (drive.Entry, error) {
	b.renamed = append(b.renamed, entry.ID+":"+newName)
	entry.Name = newName
	return entry, nil
}

func TestPrepareUploadTarget(t *testing.T) {
	remote := &recordingRemoteOps{
		canWrite: true,
		entries: []drive.Entry{
			{ID: "existing", ParentID: "root", Name: "file.txt", Size: 10},
			{ID: "stale-temp", ParentID: "root", Name: TemporaryUploadName("file.txt", "fid"), Size: 3},
		},
	}
	index := NewTargetIndex(time.Minute)
	indexed := indexedRemoteOps{RemoteOps: remote, index: index}
	target, lease, _, err := index.prepare(context.Background(), indexed, "root", "file.txt", "fid", "")
	if err != nil {
		t.Fatal(err)
	}
	index.release(lease)
	if target.UploadName != TemporaryUploadName("file.txt", "fid") || len(target.ReplaceExisting) != 1 || target.ReplaceExisting[0].ID != "existing" {
		t.Fatalf("target = %+v, want temp replacement target", target)
	}
	if len(remote.removed) != 1 || remote.removed[0] != "stale-temp" {
		t.Fatalf("removed = %+v, want stale temp", remote.removed)
	}
}

func TestReplaceUploadedFile(t *testing.T) {
	remote := &recordingRemoteOps{canWrite: true}
	renamed, err := replaceUploadedFile(context.Background(), remote, drive.Entry{ID: "uploaded"}, []drive.Entry{{ID: "old-1"}, {ID: "old-2"}}, "final.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(remote.removed) != 2 || remote.removed[0] != "old-1" || remote.removed[1] != "old-2" {
		t.Fatalf("removed = %+v, want old files", remote.removed)
	}
	if len(remote.renamed) != 1 || remote.renamed[0] != "uploaded:final.txt" {
		t.Fatalf("renamed = %+v, want uploaded rename", remote.renamed)
	}
	if renamed.ID != "uploaded" || renamed.Name != "final.txt" {
		t.Fatalf("renamed entry = %+v, want the entry the remote reported", renamed)
	}
}

func TestTemporaryUploadNameBoundedAndCollisionFree(t *testing.T) {
	short := TemporaryUploadName("file.txt", "fid")
	if short != ".qrypt-upload-fid-file.txt" {
		t.Fatalf("short TemporaryUploadName = %q, want unchanged legacy format", short)
	}

	longA := strings.Repeat("x", 214) + "A.c9r"
	longB := strings.Repeat("x", 214) + "B.c9r"
	fid := NewStagingFID("/mac/666/d/PG/" + longA)
	t1 := TemporaryUploadName(longA, fid)
	t2 := TemporaryUploadName(longB, fid)
	if len(t1) > 200 || len(t2) > 200 {
		t.Fatalf("TemporaryUploadName lengths = (%d, %d), want <= 200", len(t1), len(t2))
	}
	if !strings.HasPrefix(t1, ".qrypt-upload-") || !strings.HasPrefix(t2, ".qrypt-upload-") {
		t.Fatalf("missing .qrypt-upload- prefix: %q %q", t1, t2)
	}
	if t1 == t2 {
		t.Fatalf("distinct long names collided to %q", t1)
	}
	if t1 != TemporaryUploadName(longA, fid) {
		t.Fatal("TemporaryUploadName is not deterministic")
	}

	cjk := strings.Repeat("课程音频", 30) + ".mp3"
	tc := TemporaryUploadName(cjk, NewStagingFID("/dir/"+cjk))
	if len(tc) > 200 {
		t.Fatalf("CJK TemporaryUploadName len=%d, want <= 200", len(tc))
	}
	if !utf8.ValidString(tc) {
		t.Fatalf("CJK TemporaryUploadName produced invalid UTF-8: %q", tc)
	}
}
