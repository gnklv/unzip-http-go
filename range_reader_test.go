package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func testServer(t *testing.T, data []byte) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("ETag", "\"v1\"")
		if req.Method == http.MethodGet && req.Header.Get("If-Match") != "\"v1\"" {
			t.Error("range request missing strong validator")
		}
		http.ServeContent(w, req, "test.zip", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestReadAt(t *testing.T) {
	data := []byte("abcdefghijklmnopqrstuvwxyz")
	s := testServer(t, data)
	r := &remoteReaderAt{
		client: s.Client(), url: s.URL, etag: "\"v1\"", size: int64(len(data)), blockSize: 8,
	}
	r.setReadAhead(0, r.size)
	for _, tc := range []struct {
		off    int64
		length int
		want   string
		err    error
		gets   int
	}{
		{0, 3, "abc", nil, 1},
		{1, 5, "bcdef", nil, 1},
		{6, 12, "ghijklmnopqr", nil, 3},
		{23, 3, "xyz", nil, 4},
		{25, 4, "z", io.EOF, 4},
		{26, 0, "", nil, 4},
		{27, 1, "", io.EOF, 4},
		{5, 3, "fgh", nil, 5},
	} {
		p := make([]byte, tc.length)
		n, err := r.ReadAt(p, tc.off)
		if string(p[:n]) != tc.want || err != tc.err || r.requests != tc.gets {
			t.Fatalf("read at %d: %q, %v, %d GETs, want %q, %v, %d", tc.off, p[:n], err, r.requests, tc.want, tc.err, tc.gets)
		}
	}
	if _, err := r.ReadAt(make([]byte, 1), -1); err == nil {
		t.Error("accepted a negative offset")
	}
	var wg sync.WaitGroup
	for offset := 0; offset < 20; offset++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := make([]byte, 6)
			if _, err := r.ReadAt(p, int64(i)); err != nil || !bytes.Equal(p, data[i:i+6]) {
				t.Errorf("concurrent read at %d: %q, %v", i, p, err)
			}
		}(offset)
	}
	wg.Wait()
}

func TestFailedBlockIsNeverCached(t *testing.T) {
	for _, tc := range []struct {
		name               string
		status             int
		contentRange, body string
	}{
		{"ignored range", 200, "", "abcdefgh"},
		{"wrong offset", 206, "bytes 0-3/8", "abcd"},
		{"changed size", 206, "bytes 4-7/9", "efgh"},
		{"short body", 206, "bytes 4-7/8", "ef"},
		{"stale version", 412, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("abcdefgh")
			failed := false
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Range") == "bytes=4-7" && !failed {
					failed = true
					w.Header().Set("Content-Range", tc.contentRange)
					w.WriteHeader(tc.status)
					w.(http.Flusher).Flush() // exercise a short chunked response
					fmt.Fprint(w, tc.body)
					return
				}
				http.ServeContent(w, req, "test.zip", time.Time{}, bytes.NewReader(data))
			}))
			defer s.Close()
			r := &remoteReaderAt{client: s.Client(), url: s.URL, size: 8, blockSize: 4}
			r.setReadAhead(0, 8)
			p := make([]byte, 8)
			if n, err := r.ReadAt(p, 0); n != 4 || err == nil || string(p[:4]) != "abcd" {
				t.Fatalf("read corrupt data: n=%d, err=%v, data=%q", n, err, p)
			}
			if _, err := r.ReadAt(p, 0); err != nil || !bytes.Equal(p, data) {
				t.Fatalf("retry: %q, %v", p, err)
			}
		})
	}
}
