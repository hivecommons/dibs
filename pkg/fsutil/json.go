// Package fsutil provides shared filesystem persistence helpers.
package fsutil

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Test hooks for fault injection; production code always uses the real calls.
var (
	writeFile = (*os.File).Write
	closeFile = (*os.File).Close
	syncFile  = (*os.File).Sync
	dirSync   = (*os.File).Sync
	syncDir   = func(dir string) error {
		d, err := os.Open(dir)
		if err != nil {
			return err
		}
		if err := dirSync(d); err != nil {
			d.Close()
			return err
		}
		return d.Close()
	}
)

// AtomicWriteJSON writes v as indented JSON via AtomicWriteFile, so readers
// never see a partially written file and the write survives a power failure
// once it returns nil. The directory must already exist. The resulting file
// has mode 0600.
func AtomicWriteJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling: %w", err)
	}
	return AtomicWriteFile(path, data)
}

// AtomicWriteFile writes data to path via a temporary file in path's
// directory and a rename. The temporary file is fsynced before the rename and
// the directory after it, so once AtomicWriteFile returns nil the new contents
// survive a power failure or kernel panic. The resulting file has mode 0600.
//
// If only the final directory fsync fails, path already holds the new
// contents but they may not be durable; the error is returned so the caller
// does not acknowledge the write.
func AtomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := writeFile(tmp, data); err != nil {
		closeFile(tmp)
		os.Remove(tmpName)
		return fmt.Errorf("writing temp file: %w", err)
	}
	if err := syncFile(tmp); err != nil {
		closeFile(tmp)
		os.Remove(tmpName)
		return fmt.Errorf("syncing temp file: %w", err)
	}
	if err := closeFile(tmp); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("closing temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("renaming temp file: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("syncing directory: %w", err)
	}
	return nil
}
