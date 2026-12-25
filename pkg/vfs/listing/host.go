// Package listing implements the VFS directory-listing domain: list
// coalescing, deterministic paging, and directory prefetch. It is driven
// by a Host interface so it stays free of VFS internals.
package listing

import (
	"context"
	"time"

	"github.com/yinzhenyu/qrypt/pkg/drive"
)

// Remote is the remote-IO surface the listing domain needs: path
// resolution and backend child listing. It is separate from View so the
// listing domain consumes a synthesized directory view without owning the
// overlay's sources. VFS implements it via vfsListingRemote.
type Remote interface {
	Resolve(ctx context.Context, path string) (drive.Entry, error)
	ListChildren(ctx context.Context, parentID string) ([]drive.Entry, error)
}

// View is the synthesized directory-view surface: the overlay / local
// state, the fresh-list cache, and the pending-upload projection. Listing
// reads a finished view through this interface instead of reaching into
// the overlay's sources. VFS implements it via vfsListingView.
type View interface {
	// IsUnavailable reports whether path is hidden by the visibility
	// overlay (deleted/hidden) - independent of the entry cache.
	IsUnavailable(path string) bool
	// Entry returns the cached entry identity for path. A miss (ok=false)
	// means the entry cache has no entry yet - it does NOT mean the path is
	// unavailable; Children callers already hold the parentID and only need
	// visibility.
	Entry(path string) (drive.Entry, bool)

	// HasFreshListCache reports whether parentPath has an unexpired complete
	// listing at now. It must only inspect cache metadata, without cloning
	// entries or projecting the effective view; false means absent or expired.
	HasFreshListCache(parentPath string, now time.Time) bool
	// FreshListCache returns the current effective children of parentPath
	// when its complete remote listing is fresh at now; false means a reload
	// is required. The returned entries may include current local children.
	FreshListCache(parentPath string, now time.Time) ([]drive.Entry, bool)
	// ListGeneration returns the owner's directory-listing generation. It
	// advances on every committed mutation; a persisted listing fetched
	// under an older generation must not be served.
	ListGeneration() uint64
	// CommitRemoteChildren folds a freshly fetched remote listing into the
	// synthesized view as a single semantic operation: rename/delete overlay
	// update, filtering of invisible remote nodes, local-modtime
	// application, entry/list-cache commit, and local-children merge -
	// returning the final effective listing. The view implementation owns
	// the ordered protocol (and its locks); the listing domain does not
	// orchestrate the internal steps.
	CommitRemoteChildren(parentPath string, remote []drive.Entry, expires time.Time) []drive.Entry
	// ProjectChildren applies the CURRENT visibility state to an already
	// fetched or cached entry snapshot: local modtimes, deleted/hidden
	// filtering, and local-children merge. It does not update the overlay,
	// does not touch the list cache, and does not mutate the input slice.
	ProjectChildren(parentPath string, entries []drive.Entry) []drive.Entry
	// EvictMissingDir removes a non-root directory and its cached subtree when
	// the remote backend reports drive.ErrNotFound for its listing, and
	// invalidates its parent listing cache. Recently created local directories
	// must be left untouched.
	EvictMissingDir(path string)
}

// HealthRecorder receives listing-domain health statistics. It is optional:
// the listing domain works without one (a no-op sink), and VFS wires its
// health tracker through it so statistics never widen the host surface.
type HealthRecorder interface {
	RecordResult(op string, err error)
}

// noopHealth is the default HealthRecorder.
type noopHealth struct{}

func (noopHealth) RecordResult(string, error) {}
