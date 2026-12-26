package main

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

func TestProgressMeasuresCompressedNetworkBytes(t *testing.T) {
	var out bytes.Buffer
	start := time.Unix(1, 0)
	// The initial probe already fetched 256 KiB. It contributes to percent
	// complete but must not inflate the speed of the next request.
	p := downloadProgress{out: &out, total: 2 * mib, cached: mib / 4, started: start, last: start}
	p.advance(mib/8, start.Add(time.Second/2))
	if out.Len() != 0 {
		t.Fatal("logged before the first interval")
	}
	p.advance(mib/8, start.Add(time.Second))
	p.advance(mib, start.Add(2*time.Second))
	p.advance(mib/2+16, start.Add(3*time.Second))
	if p.received != 7*mib/4 || strings.Contains(out.String(), "100.0%") {
		t.Fatalf("included descriptor or finished early: %d bytes, %q", p.received, out.String())
	}
	p.finish(true, start.Add(4*time.Second))
	want := " 25.0%  512.00 KiB / 2.00 MiB  256.00 KiB/s\n" +
		" 75.0%  1.50 MiB / 2.00 MiB  1.00 MiB/s\n" +
		"100.0%  2.00 MiB / 2.00 MiB  avg 448.00 KiB/s\n"
	if out.String() != want {
		t.Fatalf("progress:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestProgressNoFalseCompletion(t *testing.T) {
	var out bytes.Buffer
	start := time.Unix(1, 0)
	p := downloadProgress{out: &out, inline: true, total: mib, started: start, last: start}
	p.advance(mib-1, start.Add(time.Second))
	p.finish(false, start.Add(2*time.Second))
	if !strings.Contains(out.String(), "99.9%") || strings.Contains(out.String(), "100.0%") || p.visible {
		t.Fatalf("failed transfer: %q", out.String())
	}
}

func TestProgressResetsBetweenEntries(t *testing.T) {
	s := testServer(t, testArchive(t, 0, zip.Store, make([]byte, 3*mib), []byte("ok"), nil))
	var out bytes.Buffer
	z, err := openRemoteZip(s.URL, 1, &out)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.Files() {
		rc, err := z.openFile(f)
		if err != nil {
			t.Fatal(err)
		}
		z.source.beginProgress(int64(f.CompressedSize64), true)
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		z.source.endProgress(err == nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	log := out.String()
	for _, want := range []string{"file 34.4%", "file 67.7%", "100.0%  3.00 MiB / 3.00 MiB  avg ", "100.0%  2 B / 2 B  cached", "100.0%  0 B / 0 B  empty"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in %s", want, log)
		}
	}
	if strings.Contains(log, "\r") || strings.Count(log, "100.0%") != 3 {
		t.Fatalf("bad nonterminal output: %q", log)
	}
}
