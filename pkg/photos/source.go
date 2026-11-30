package photos

import (
	"context"
	"io"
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
}

// Source is somewhere photos come from. Implementations are safe for
// concurrent use.
type Source interface {
	// String names the source for logs and the "No photos" screen.
	String() string
	// List returns the source's photos. It may return photos with an error,
	// e.g. a stale listing.
	List(ctx context.Context) ([]Photo, error)
	// Open returns a photo's encoded bytes. The caller closes it.
	Open(ctx context.Context, p Photo) (io.ReadCloser, error)
}
