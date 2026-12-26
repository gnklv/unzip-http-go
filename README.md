# unzip-http-go

This fork of [psct/unzip-http-go](https://github.com/psct/unzip-http-go)
buffers HTTP range reads to reduce round trips when extracting files from remote
ZIP archives. See [HTTP range reads](HTTP_OPTIMIZATION.md) for details.

## Features

- Extract single files from remote ZIP archives using HTTP range requests
- List entries from the ZIP central directory
- Support for wildcard patterns
- Write to stdout or extract to disk
- Recreate folder structure or flatten to current directory

## Requirements

- Go 1.21 or higher
- The server must provide a size via HEAD and honor byte ranges with 206 and Content-Range

## Installation

```bash
go build -o unzip-http
```

## Usage

### Command Line

```bash
# List files in remote ZIP
unzip-http -l https://example.com/archive.zip

# Extract with 4 MiB blocks by default
unzip-http https://example.com/archive.zip README.txt

# Choose the block size and log file progress, speed and HTTP requests
unzip-http -block-mib 8 -stats https://example.com/archive.zip data.bin

# Extract multiple files
unzip-http https://example.com/archive.zip file1.txt file2.txt

# Extract with wildcard pattern
unzip-http https://example.com/archive.zip "*.txt"

# Recreate folder structure
unzip-http -f https://example.com/archive.zip docs/manual.pdf

# Write to stdout
unzip-http -o https://example.com/archive.zip data.json
```

### Go API within the same package

```go
package main

import (
    "fmt"
    "log"
)

func main() {
    // Open remote ZIP file
    rzf, err := NewRemoteZipFile("https://example.com/archive.zip")
    if err != nil {
        log.Fatal(err)
    }

    defer rzf.Close()

    // List files
    files := rzf.List()
    for _, name := range files {
        fmt.Println(name)
    }

    // Extract a specific file
    data, err := rzf.Extract("README.txt")
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("File content: %s\n", data)

    // Open file for reading
    rc, err := rzf.Open("data.json")
    if err != nil {
        log.Fatal(err)
    }
    defer rc.Close()

    // Read from rc...
}
```

## Options

- `-l` - List files in remote .zip file (default if no filenames given)
- `-f` - Recreate folder structure from .zip file when extracting (instead of extracting files to the current directory)
- `-o` - Write files to stdout (patterns in command-line order, matches in ZIP order)
- `-block-mib N` - Set read-ahead for compressed data to 1–32 MiB (default 4)
- `-stats` - Log file progress, speed and individual HTTP requests to stderr

When extracting to disk in a terminal, the progress line updates about once a
second as bytes arrive. Each entry has its own percentage based on compressed
size. The last line shows the average transfer rate after successful extraction.

```text
Extracting folder/random.bin...
 41.6%  319.95 KiB / 768.23 KiB  269.30 KiB/s
100.0%  768.23 KiB / 768.23 KiB  avg 257.60 KiB/s
```

Use `-stats` to keep progress in redirected logs or with `-o`. The extracted
bytes and the logs use separate streams.

Place options before the URL. A missing match or failed extraction returns a
nonzero exit code. Extract untrusted archives into an empty directory without
symlinks. When writing to disk, the CLI creates private files and replaces an
existing file only after the new entry has been read successfully.

## Examples

```bash
# List files in a remote ZIP
./unzip-http -l "https://github.com/example/repo/archive/refs/heads/main.zip"

# Extract README from GitHub archive
./unzip-http "https://github.com/example/repo/archive/refs/heads/main.zip" "*/README.md"

# Extract all text files and pipe to grep
./unzip-http -o "https://example.com/data.zip" "*.txt" | grep "searchterm"
```

## License

MIT License

## Credits

Original Python implementation by [Saul Pwanson](https://saul.pw)
Go port created using Claude
