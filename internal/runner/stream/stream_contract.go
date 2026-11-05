// Package stream implements ansible-runner's transmit/worker/process stream
// protocol: Encode produces what `ansible-runner transmit` writes, Decode
// consumes what `ansible-runner worker` writes.
//
// CONTRACT FILE (owned by Lane A). Lane B implements Encode/Decode.
package stream

import (
	"context"
	"io"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/datadir"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/runner/events"
)

// Result is the outcome of a decoded worker stream. RC is RCUnknown (-1)
// when the stream carried no rc file. ArtifactsDir is the artifacts/<ident>/
// directory itself.
type Result struct {
	Status       string
	RC           int
	ArtifactsDir string
}

// DecodeOptions configures Decode. Added by Lane A at contract time: the
// brief's Decode signature had nowhere to say where artifacts go. The option
// is variadic, so Decode(ctx, r, sink) still compiles.
type DecodeOptions struct {
	// ArtifactsDir is where the artifacts payload from the stream is
	// unpacked: it plays the role of artifacts/<ident>/ (Decode does not
	// append the ident). Empty means a new temp dir.
	ArtifactsDir string
}

// DecodeOption mutates DecodeOptions.
type DecodeOption func(*DecodeOptions)

// WithArtifactsDir sets DecodeOptions.ArtifactsDir.
func WithArtifactsDir(dir string) DecodeOption {
	return func(o *DecodeOptions) { o.ArtifactsDir = dir }
}

// Signatures every implementation must keep.
type (
	EncodeFunc func(ctx context.Context, d datadir.DataDir) (io.Reader, error)
	DecodeFunc func(ctx context.Context, r io.Reader, sink events.EventSink, opts ...DecodeOption) (Result, error)
)

var (
	_ EncodeFunc = Encode
	_ DecodeFunc = Decode
)
