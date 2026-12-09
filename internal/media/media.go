// Package media streams FLAC over HTTP and decodes it for the speaker.
package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mewkiz/flac"
)

const Rate = 48000

var (
	stallTimeout = 10 * time.Second
	errStalled   = errors.New("the stream stalled")
	errStopped   = errors.New("the speaker stopped the stream")
	client       = &http.Client{}
)

// Fetch streams the FLAC at url into out as mono samples at Rate, from -1
// to 1, one FLAC frame per slice, until the stream ends, ctx is cancelled or
// done is closed. It closes out. Endless streams without a length work;
// memory stays at one frame plus what out buffers.
func Fetch(ctx context.Context, url string, out chan<- []float32, done <-chan struct{}) (err error) {
	defer close(out)
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("FLAC decoder: %v", r)
		}
	}()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	defer stall.Stop()
	cause := func(err error) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return cause(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	stream, err := flac.New(watched{resp.Body, stall})
	if err != nil {
		return cause(fmt.Errorf("not a FLAC stream (%s): %w", resp.Header.Get("Content-Type"), err))
	}
	info := stream.Info
	if info.SampleRate != Rate || info.BitsPerSample < 4 || info.BitsPerSample > 32 {
		return fmt.Errorf("FLAC at %d Hz with %d bits, the clock plays %d Hz", info.SampleRate, info.BitsPerSample, Rate)
	}
	full := float32(uint64(1) << (info.BitsPerSample - 1))
	for {
		f, err := stream.ParseNext()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return cause(err)
		}
		n := int(f.BlockSize)
		samples := make([]float32, n)
		scale := 1 / full / float32(len(f.Subframes))
		for _, sub := range f.Subframes {
			for i, s := range sub.Samples[:n] {
				samples[i] += float32(s) * scale
			}
		}
		stall.Stop()
		select {
		case out <- samples:
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-done:
			return errStopped
		}
		stall.Reset(stallTimeout)
	}
}

// watched restarts the stall timer whenever data comes in.
type watched struct {
	r     io.Reader
	stall *time.Timer
}

func (w watched) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.stall.Reset(stallTimeout)
	}
	return n, err
}
