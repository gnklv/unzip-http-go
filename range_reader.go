package main

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const metadataBlock = 32 << 10

// remoteReaderAt keeps a single window over the compressed archive. All state
// below mu is protected because io.ReaderAt permits simultaneous reads.
type remoteReaderAt struct {
	client    *http.Client
	url, etag string
	size      int64
	blockSize int
	stats     io.Writer

	mu                   sync.Mutex
	start                int64
	cache                []byte
	aheadStart, aheadEnd int64
	requests             int
	bytesRead            int64
	progress             *downloadProgress
}

// A hint only. Reads outside the active entry still work, with less read-ahead.
func (r *remoteReaderAt) setReadAhead(start, end int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.aheadStart, r.aheadEnd = start, end
}

func (r *remoteReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("negative ZIP offset: %d", off)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for n < len(p) {
		if off >= r.size {
			return n, io.EOF
		}
		if off < r.start || off-r.start >= int64(len(r.cache)) {
			if err := r.fill(off); err != nil {
				return n, err
			}
		}
		copied := copy(p[n:], r.cache[off-r.start:])
		n += copied
		off += int64(copied)
	}
	return n, nil
}

func (r *remoteReaderAt) fill(off int64) error {
	// A directory lookup or tiny entry shouldn't pull in megabytes of neighbours.
	length := min(int64(metadataBlock), r.size-off)
	if off >= r.aheadStart && off < r.aheadEnd {
		length = min(int64(r.blockSize), r.aheadEnd-off)
	}
	// Invalidate before reusing the backing array. A short HTTP response must
	// never be visible as either the old or the new cached block.
	r.cache = r.cache[:0]
	if int64(cap(r.cache)) < length {
		r.cache = make([]byte, 0, length)
	}
	buf := r.cache[:length]
	started := time.Now()
	if err := r.readRange(off, buf); err != nil {
		return fmt.Errorf("read ZIP at byte %d: %w", off, err)
	}
	r.start, r.cache = off, buf
	r.requests++
	r.bytesRead += length
	if r.stats != nil {
		elapsed := time.Since(started)
		suffix := ""
		if p := r.progress; p != nil {
			p.clear()
			if p.cached+p.received < p.total {
				suffix = fmt.Sprintf(", file %.1f%%", p.percent())
			}
		}
		fmt.Fprintf(r.stats, "GET %d: %d bytes in %.2fs (%s), total %s%s\n",
			r.requests, length, elapsed.Seconds(), speed(length, elapsed), size(r.bytesRead), suffix)
	}
	return nil
}

func (r *remoteReaderAt) readRange(off int64, buf []byte) error {
	last := off + int64(len(buf)) - 1
	req, err := http.NewRequest(http.MethodGet, r.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, last))
	if r.etag != "" {
		req.Header.Set("If-Match", r.etag)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("expected 206 Partial Content, got %s", resp.Status)
	}
	want := fmt.Sprintf("bytes %d-%d/%d", off, last, r.size)
	if got := resp.Header.Get("Content-Range"); got != want {
		return fmt.Errorf("unexpected Content-Range %q, want %q", got, want)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != int64(len(buf)) {
		return fmt.Errorf("unexpected Content-Length %d, want %d", resp.ContentLength, len(buf))
	}
	var body io.Reader = resp.Body
	if r.progress != nil && off >= r.aheadStart && off < r.aheadEnd {
		body = io.TeeReader(body, r.progress)
	}
	_, err = io.ReadFull(body, buf)
	return err
}
