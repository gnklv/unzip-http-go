package main

import (
	"fmt"
	"io"
	"os"
	"time"
)

// The CLI extracts entries sequentially. Install a counter for the compressed
// bytes of the current entry only, after the local header has been read.
func (r *remoteReaderAt) beginProgress(total int64, stdout bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.stats
	if out == nil && !stdout && interactive(os.Stderr) {
		out = os.Stderr
	}
	if out == nil {
		return
	}
	now := time.Now()
	p := &downloadProgress{out: out, total: total, started: now, last: now}
	if f, ok := out.(*os.File); ok {
		p.inline = interactive(f)
	}
	// The initial probe often holds the first few KiB, or the whole entry.
	if r.start <= r.aheadStart {
		p.cached = min(total, max(int64(0), r.start+int64(len(r.cache))-r.aheadStart))
	}
	r.progress = p
}

func interactive(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
}

func (r *remoteReaderAt) endProgress(success bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.progress; p != nil {
		p.finish(success, time.Now())
		r.progress = nil
	}
}

// Methods run under remoteReaderAt.mu. No ticker or extra copy is required.
type downloadProgress struct {
	out                                io.Writer
	inline, visible                    bool
	total, cached, received, lastBytes int64
	started, last                      time.Time
}

// Write observes the response as it arrives, even inside a single large GET.
func (p *downloadProgress) Write(data []byte) (int, error) {
	p.advance(int64(len(data)), time.Now())
	return len(data), nil
}

func (p *downloadProgress) advance(n int64, now time.Time) {
	// Ignore a trailing ZIP data descriptor when the last GET includes one.
	p.received += min(n, p.total-p.cached-p.received)
	elapsed := now.Sub(p.last)
	if elapsed < time.Second || p.cached+p.received == p.total {
		return
	}
	rate := speed(p.received-p.lastBytes, elapsed)
	p.lastBytes, p.last = p.received, now
	line := fmt.Sprintf("%5.1f%%  %s / %s  %s", p.percent(), size(p.cached+p.received), size(p.total), rate)
	if p.inline {
		fmt.Fprintf(p.out, "\r\033[K%s", line)
		p.visible = true
	} else {
		fmt.Fprintln(p.out, line)
	}
}

func (p *downloadProgress) percent() float64 {
	// Round to one decimal without reporting completion before CRC validation.
	return min(99.9, 100*float64(p.cached+p.received)/float64(p.total))
}

func (p *downloadProgress) clear() {
	if p.visible {
		fmt.Fprint(p.out, "\r\033[K")
		p.visible = false
	}
}

func (p *downloadProgress) finish(success bool, now time.Time) {
	p.clear()
	if !success {
		return
	}
	summary := "cached"
	if p.total == 0 {
		summary = "empty"
	} else if p.received > 0 {
		summary = "avg " + speed(p.received, now.Sub(p.started))
	}
	fmt.Fprintf(p.out, "100.0%%  %s / %s  %s\n", size(p.total), size(p.total), summary)
}

func speed(n int64, duration time.Duration) string {
	if duration <= 0 {
		return "—"
	}
	return formatBytes(float64(n)/duration.Seconds()) + "/s"
}

func size(n int64) string { return formatBytes(float64(n)) }

func formatBytes(n float64) string {
	if n < 1024 {
		return fmt.Sprintf("%.0f B", n)
	}
	for _, unit := range []string{"KiB", "MiB", "GiB"} {
		n /= 1024
		if n < 1024 {
			return fmt.Sprintf("%.2f %s", n, unit)
		}
	}
	return fmt.Sprintf("%.2f TiB", n/1024)
}
