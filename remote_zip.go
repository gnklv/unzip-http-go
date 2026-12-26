package main

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	mib             = 1 << 20
	defaultBlockMiB = 4
	maxBlockMiB     = 32
)

// Apply the timeout to each blocking read so a slow but active transfer
// can finish even when one large block takes several minutes to arrive.
type idleTimeoutConn struct{ net.Conn }

func (c idleTimeoutConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func newHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return idleTimeoutConn{conn}, nil
		},
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
	}}
}

// RemoteZipFile uses archive/zip for both the central directory and extraction.
type RemoteZipFile struct {
	URL    string
	source *remoteReaderAt
	files  []*zip.File
}

func NewRemoteZipFile(url string) (*RemoteZipFile, error) {
	return openRemoteZip(url, defaultBlockMiB, nil)
}

func openRemoteZip(url string, blockMiB int, stats io.Writer) (*RemoteZipFile, error) {
	if blockMiB < 1 || blockMiB > maxBlockMiB {
		return nil, fmt.Errorf("block-mib must be between 1 and %d", maxBlockMiB)
	}
	client := newHTTPClient()
	resp, err := client.Head(url)
	if err != nil {
		client.CloseIdleConnections()
		return nil, fmt.Errorf("failed to get file info: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength <= 0 {
		client.CloseIdleConnections()
		return nil, fmt.Errorf("cannot determine archive size (HEAD %s, length %d)", resp.Status, resp.ContentLength)
	}
	source := &remoteReaderAt{
		client: client, url: url, size: resp.ContentLength,
		blockSize: blockMiB * mib, stats: stats,
	}
	if tag := resp.Header.Get("ETag"); strings.HasPrefix(tag, "\"") {
		source.etag = tag
	}

	// archive/zip already locates and checks the end record, including ZIP64.
	reader, err := zip.NewReader(source, source.size)
	if err != nil {
		client.CloseIdleConnections()
		return nil, fmt.Errorf("failed to read central directory: %w", err)
	}
	return &RemoteZipFile{URL: url, source: source, files: reader.File}, nil
}

func (rzf *RemoteZipFile) Close() {
	rzf.source.client.CloseIdleConnections()
}

func (rzf *RemoteZipFile) List() []string {
	names := make([]string, len(rzf.files))
	for i, f := range rzf.files {
		names[i] = f.Name
	}
	return names
}

func (rzf *RemoteZipFile) Files() []*zip.File {
	return rzf.files
}

func (rzf *RemoteZipFile) openFile(f *zip.File) (io.ReadCloser, error) {
	// DataOffset reads the local header. Open reuses it from the small cache.
	start, err := f.DataOffset()
	if err != nil {
		return nil, err
	}
	if start < 0 || start > rzf.source.size || f.CompressedSize64 > uint64(rzf.source.size-start) {
		return nil, zip.ErrFormat
	}
	end := start + int64(f.CompressedSize64)
	// With bit 3 set, archive/zip also reads a data descriptor after the payload.
	if f.Flags&8 != 0 {
		end += min(int64(16), rzf.source.size-end)
	}
	rzf.source.setReadAhead(start, end)
	return f.Open()
}

func (rzf *RemoteZipFile) Open(name string) (io.ReadCloser, error) {
	for _, f := range rzf.files {
		if f.Name == name {
			return rzf.openFile(f)
		}
	}
	return nil, fmt.Errorf("file not found: %s", name)
}

// Extract returns the whole file in memory. The CLI streams via openFile instead.
func (rzf *RemoteZipFile) Extract(name string) ([]byte, error) {
	rc, err := rzf.Open(name)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}
