# HTTP range reads

The latency cost of extracting an entry depends on how many times the client
waits for the server to respond. Keeping a connection open helps, but each GET
still takes a round trip. A ZIP decoder can issue thousands of small reads for
just a few MiB of compressed data.

## Read-ahead

1. A HEAD request obtains the size and, when available, a strong ETag.
2. Go's archive/zip reads the end record and central directory through a
   ReaderAt. Reads for metadata and local headers use windows of up to 32 KiB.
3. Opening an entry supplies a hint based on its data offset, compressed length
   and optional data descriptor. Reads inside this range use a larger window
   (4 MiB by default). The last window is shortened to fit.
4. The reader keeps one window and serves small requests from it. Alternating
   between entries can evict the cache. Concurrent reads are serialized.
5. The CLI streams decompressed bytes into a temporary file in the destination
   directory. It renames the file after the ZIP reader reaches EOF successfully.
   Stdout streams directly, so a failed command can leave bytes in a pipeline.

A metadata probe can read a small portion of an adjacent entry. Very small
archives may fit in one request. ZIP metadata, decompression buffers and the
in-memory Extract helper are separate from the window size.

## Network behavior

Each GET must return 206 and a matching Content-Range. If the HEAD response
supplied a strong ETag, subsequent requests use If-Match. The client discards
a failed block and reports the error. It never falls back to a full GET.
A slow connection can keep transferring a block while bytes are arriving.
A socket read with no progress for two minutes times out.

Use `-stats` to see each completed GET, elapsed time, speed and cumulative
bytes on stderr. These sizes refer to compressed archive bytes, including ZIP
metadata. The per-file percentage includes cached payload bytes and excludes
ZIP headers and trailing descriptors. Speed samples count newly received
payload bytes during the latest interval. The final average covers the time
from opening the entry to successful extraction. Entries served entirely from
the initial probe display `cached`. A zero-length payload displays `empty`.

Use `-block-mib N` to select an integer from 1 to 32. Larger windows
reduce round trips but consume more memory and delay the first bytes of output.

## Verification

Run `go test -race ./...` locally. TestBoundedExtraction serves a generated
archive on loopback, checks extracted bytes and bounds the request count and
the volume of data fetched. Timing depends on latency and available bandwidth.
