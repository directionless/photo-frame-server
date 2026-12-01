package photos

import (
	"context"
	"image"
	"io"
	"time"
)

// Photo is one photo from a Source.
type Photo struct {
	Source Source
	// Name identifies the photo within its source, e.g. a path relative to a
	// folder's root.
	Name string
	// Fingerprint identifies the photo's content across sources, so the same
	// photo reached two ways shows once. It changes when the photo does.
	Fingerprint string
	// Taken is the source's own capture time, zero if it has none.
	Taken time.Time
	// Size is the photo's displayed width and height in pixels, after EXIF
	// orientation. The zero value means the size is unknown.
	Size image.Point
}

// Source is somewhere photos come from. Implementations are safe for
// concurrent use.
type Source interface {
	// String names the source for logs and the "No photos" screen.
	String() string
	// List returns the source's photos. If a refresh fails and there is a
	// last good listing, it returns that listing and a nil error (the source
	// logs the failure); it returns an error only when it has nothing to
	// return.
	List(ctx context.Context) ([]Photo, error)
	// Open returns a photo's encoded bytes. The caller closes it.
	Open(ctx context.Context, p Photo) (io.ReadCloser, error)
}
