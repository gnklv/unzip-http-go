package main

import (
	"archive/zip"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(run())
}

func run() int {
	listFiles := flag.Bool("l", false, "List files (default without filenames)")
	recreateStructure := flag.Bool("f", false, "Recreate the folder structure of the ZIP")
	writeStdout := flag.Bool("o", false, "Write extracted data to stdout")
	blockMiB := flag.Int("block-mib", defaultBlockMiB, fmt.Sprintf("Read-ahead size in MiB (1-%d)", maxBlockMiB))
	showStats := flag.Bool("stats", false, "Show download progress, speed and HTTP requests on stderr")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: unzip-http [options] <url> [filenames...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		return 1
	}
	var stats io.Writer
	if *showStats {
		stats = os.Stderr
	}
	rzf, err := openRemoteZip(flag.Arg(0), *blockMiB, stats)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	defer rzf.Close()

	if *listFiles || flag.NArg() == 1 {
		listZipContents(rzf)
		return 0
	}

	status := 0
	for _, pattern := range flag.Args()[1:] {
		if err := extractFiles(rzf, pattern, *recreateStructure, *writeStdout); err != nil {
			fmt.Fprintf(os.Stderr, "Error extracting %s: %v\n", pattern, err)
			status = 1
		}
	}
	return status
}

func listZipContents(rzf *RemoteZipFile) {
	fmt.Printf("%-10s  %-19s  %s\n", "Length", "DateTime", "Name")
	fmt.Println(strings.Repeat("-", 60))

	for _, f := range rzf.Files() {
		fmt.Printf("%-10d  %s  %s\n",
			f.UncompressedSize64,
			f.Modified.Format("2006-01-02 15:04:05"),
			f.Name)
	}
}

func extractFiles(rzf *RemoteZipFile, pattern string, recreateStructure, writeStdout bool) error {
	matched := false
	for _, f := range rzf.Files() {
		if !matchPattern(pattern, f.Name) {
			continue
		}
		matched = true
		if f.FileInfo().IsDir() {
			continue
		}
		if err := extractFile(rzf, f, recreateStructure, writeStdout); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if !matched {
		return fmt.Errorf("no files matched pattern: %s", pattern)
	}
	return nil
}

func extractFile(rzf *RemoteZipFile, f *zip.File, recreateStructure, writeStdout bool) (err error) {
	rc, err := rzf.openFile(f)
	if err != nil {
		return err
	}
	defer rc.Close()
	rzf.source.beginProgress(int64(f.CompressedSize64), writeStdout)
	defer func() { rzf.source.endProgress(err == nil) }()
	if writeStdout {
		if rzf.source.stats != nil {
			fmt.Fprintf(rzf.source.stats, "Extracting %s...\n", f.Name)
		}
		_, err = io.Copy(os.Stdout, rc)
		return err
	}
	output := filepath.FromSlash(f.Name)
	if !recreateStructure {
		output = filepath.Base(output)
	}
	if !filepath.IsLocal(output) || filepath.Clean(output) == "." {
		return fmt.Errorf("invalid output path %q", output)
	}
	fmt.Fprintf(os.Stderr, "Extracting %s...\n", f.Name)
	return writeFile(output, rc)
}

// Publish only after archive/zip reaches EOF and completes its checksum check.
func writeFile(output string, src io.Reader) error {
	dir := filepath.Dir(output)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".unzip-http-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, copyErr := io.Copy(file, src)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), output)
}

// Simple pattern matching with * wildcard support
func matchPattern(pattern, name string) bool {
	// Normalize both pattern and name to use forward slashes for comparison
	pattern = filepath.ToSlash(pattern)
	name = filepath.ToSlash(name)

	if pattern == name {
		return true
	}

	// Handle wildcard patterns
	if strings.Contains(pattern, "*") {
		parts := strings.Split(pattern, "*")
		if len(parts) == 2 {
			// Simple prefix*suffix matching
			return strings.HasPrefix(name, parts[0]) && strings.HasSuffix(name, parts[1])
		}
	}

	return false
}
