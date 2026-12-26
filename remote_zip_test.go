package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testArchive(t *testing.T, offset int64, method uint16, files ...[]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.SetOffset(offset)
	for i, data := range files {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("dir/%d.bin", i), Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBoundedExtraction(t *testing.T) {
	data := make([]byte, 5*mib+27)
	rand.New(rand.NewSource(42)).Read(data)
	s := testServer(t, testArchive(t, 0, zip.Deflate, data, data, []byte("tiny")))
	for _, block := range []int{1, defaultBlockMiB, maxBlockMiB} {
		t.Run(strconv.Itoa(block), func(t *testing.T) {
			var stats bytes.Buffer
			rzf, err := openRemoteZip(s.URL, block, &stats)
			if err != nil {
				t.Fatal(err)
			}
			defer rzf.Close()
			r := rzf.source
			if len(rzf.List()) != 3 || r.bytesRead > metadataBlock {
				t.Fatalf("listing read %d bytes for %d files", r.bytesRead, len(rzf.List()))
			}
			out, err := rzf.Extract("dir/0.bin")
			if err != nil || !bytes.Equal(out, data) {
				t.Fatalf("extraction mismatch: %v", err)
			}
			compressed := int64(rzf.Files()[0].CompressedSize64)
			wantMax := 2 + int((compressed+int64(block*mib)-1)/int64(block*mib))
			if r.requests > wantMax || r.bytesRead > compressed+metadataBlock || cap(r.cache) > block*mib {
				t.Fatalf("excess read-ahead: %d GETs, %d bytes, cache %d", r.requests, r.bytesRead, cap(r.cache))
			}
			if strings.Count(stats.String(), "GET ") != r.requests {
				t.Error("missing block statistics")
			}
		})
	}
	for _, block := range []int{-1, 0, maxBlockMiB + 1} {
		if _, err := openRemoteZip(s.URL, block, nil); err == nil {
			t.Errorf("accepted block size %d", block)
		}
	}
}

func TestSmallEntryAndBadChecksum(t *testing.T) {
	data := []byte("small entry")
	raw := testArchive(t, 0, zip.Store, data, make([]byte, 2*mib))
	raw[bytes.Index(raw, data)] ^= 1
	s := testServer(t, raw)
	rzf, err := NewRemoteZipFile(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer rzf.Close()
	rc, err := rzf.Open("dir/0.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "existing.bin")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, rc); !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("expected CRC failure, got %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil || string(out) != "original" {
		t.Fatalf("lost original file: %q, %v", out, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected temporary files: %v %v", entries, err)
	}
	if rzf.source.bytesRead > 2*metadataBlock {
		t.Error("read too much of adjacent entry")
	}
}

// A virtual prefix exercises ZIP64 offsets without allocating gigabytes.
func TestZIP64(t *testing.T) {
	const prefix int64 = 5 << 30
	data := bytes.Repeat([]byte("abcd"), 32000)
	raw := testArchive(t, prefix, zip.Store, data)
	size := prefix + int64(len(raw))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			return
		}
		var start, end int64
		if _, err := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || start < prefix || end >= size || end < start {
			http.Error(w, "invalid range", 416)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(raw[start-prefix : end-prefix+1])
	}))
	defer s.Close()
	rzf, err := NewRemoteZipFile(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer rzf.Close()
	rc, err := rzf.Open("dir/0.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	out, err := io.ReadAll(rc)
	if err != nil || !bytes.Equal(out, data) {
		t.Fatalf("ZIP64 extraction mismatch: %v", err)
	}
}
