package media

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/frame"
	"github.com/mewkiz/flac/meta"
)

const testBlock = 4608

// writeFLAC writes a stereo 16-bit FLAC header at rate, then frames of
// testBlock samples while frames returns true. Left is +0.5 and right is
// -0.25 of full scale, so the mono mix is 0.125.
func writeFLAC(t *testing.T, w io.Writer, rate uint32, frames func(n int) bool) {
	enc, err := flac.NewEncoder(w, &meta.StreamInfo{BlockSizeMin: testBlock, BlockSizeMax: testBlock, SampleRate: rate, NChannels: 2, BitsPerSample: 16})
	if err != nil {
		t.Error(err)
		return
	}
	for n := 0; frames(n); n++ {
		left, right := make([]int32, testBlock), make([]int32, testBlock)
		for i := range left {
			left[i], right[i] = 16384, -8192
		}
		f := &frame.Frame{Header: frame.Header{HasFixedBlockSize: true, BlockSize: testBlock, SampleRate: rate, Channels: frame.ChannelsLR, BitsPerSample: 16},
			Subframes: []*frame.Subframe{{SubHeader: frame.SubHeader{Pred: frame.PredVerbatim}, Samples: left, NSamples: testBlock},
				{SubHeader: frame.SubHeader{Pred: frame.PredVerbatim}, Samples: right, NSamples: testBlock}}}
		if err := enc.WriteFrame(f); err != nil {
			return
		}
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
}

func fetchAll(t *testing.T, url string, done chan struct{}) (frames int, err error) {
	t.Helper()
	out := make(chan []float32, 4)
	result := make(chan error, 1)
	go func() { result <- Fetch(context.Background(), url, out, done) }()
	for s := range out {
		if len(s) != testBlock || math.Abs(float64(s[0])-0.125) > 1e-6 {
			t.Fatalf("frame %d: %d samples, first %g, want %d and 0.125", frames, len(s), s[0], testBlock)
		}
		frames++
	}
	return frames, <-result
}

func TestFiniteFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFLAC(t, w, Rate, func(n int) bool { return n < 5 })
	}))
	defer srv.Close()
	if frames, err := fetchAll(t, srv.URL, nil); frames != 5 || err != nil {
		t.Errorf("%d frames, %v; want 5 and no error", frames, err)
	}
}

func TestRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/new", http.StatusFound) })
	mux.HandleFunc("/new", func(w http.ResponseWriter, r *http.Request) { writeFLAC(t, w, Rate, func(n int) bool { return n < 2 }) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if frames, err := fetchAll(t, srv.URL+"/old", nil); frames != 2 || err != nil {
		t.Errorf("%d frames, %v; want 2 and no error", frames, err)
	}
}

func TestEndlessStreamStopsWhenCancelled(t *testing.T) {
	gone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(gone)
		writeFLAC(t, w, Rate, func(int) bool { return r.Context().Err() == nil })
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan []float32, 4)
	result := make(chan error, 1)
	go func() { result <- Fetch(ctx, srv.URL, out, nil) }()
	for range 100 {
		<-out
	}
	cancel()
	for range out {
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("%v, want context.Canceled", err)
	}
	select {
	case <-gone:
	case <-time.After(2 * time.Second):
		t.Error("the server still sends")
	}
}

func TestDoneStopsTheStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFLAC(t, w, Rate, func(int) bool { return r.Context().Err() == nil })
	}))
	defer srv.Close()
	done := make(chan struct{})
	out := make(chan []float32)
	result := make(chan error, 1)
	go func() { result <- Fetch(context.Background(), srv.URL, out, done) }()
	<-out
	close(done)
	if err := <-result; err != errStopped {
		t.Errorf("%v, want %v", err, errStopped)
	}
	if _, open := <-out; open {
		t.Error("out is still open")
	}
}

// A consumer that holds the stream, as the speaker does while an alarm
// sounds, is not a stall.
func TestStall(t *testing.T) {
	old := stallTimeout
	stallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { stallTimeout = old })
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFLAC(t, w, Rate, func(n int) bool { return n < 3 })
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	out := make(chan []float32)
	result := make(chan error, 1)
	start := time.Now()
	go func() { result <- Fetch(context.Background(), srv.URL, out, nil) }()
	<-out
	time.Sleep(500 * time.Millisecond)
	for range out {
	}
	if err := <-result; err != errStalled {
		t.Errorf("%v, want %v", err, errStalled)
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("the stall was noticed after %s", took)
	}
}

func TestStallBeforeTheHeader(t *testing.T) {
	old := stallTimeout
	stallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { stallTimeout = old })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	if _, err := fetchAll(t, srv.URL, nil); err != errStalled {
		t.Errorf("%v, want %v", err, errStalled)
	}
}

func TestRefused(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/missing", http.NotFound)
	mux.HandleFunc("/mp3", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x00 not flac at all"))
	})
	mux.HandleFunc("/44k", func(w http.ResponseWriter, r *http.Request) {
		writeFLAC(t, w, 44100, func(n int) bool { return n < 2 })
	})
	mux.HandleFunc("/cut", func(w http.ResponseWriter, r *http.Request) {
		pr, pw := io.Pipe()
		go func() {
			writeFLAC(t, pw, Rate, func(n int) bool { return n < 2 })
			pw.Close()
		}()
		data, _ := io.ReadAll(pr)
		w.Write(data[:len(data)-3])
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for path, want := range map[string]string{
		"/missing": "HTTP 404",
		"/mp3":     "not a FLAC stream (audio/mpeg)",
		"/44k":     "FLAC at 44100 Hz",
		"/cut":     "unexpected EOF",
	} {
		_, err := fetchAll(t, srv.URL+path, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
	if _, err := fetchAll(t, "ftp://example.invalid/x.flac", nil); err == nil {
		t.Error("an ftp URL was taken")
	}
}
