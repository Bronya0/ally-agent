// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// writeFileAtomic installs a fully written, closed temporary file. Its caller
// decides whether to create the parent and how to encode or sync the data.
func writeFileAtomic(path, pattern string, mode os.FileMode, write func(*os.File) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	err = tmp.Chmod(mode)
	if err == nil {
		err = write(tmp)
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := atomicReplaceFile(tmpPath, path); err != nil {
		return err
	}
	committed = true
	return nil
}

func writeAtomicBytes(path string, data []byte, mode os.FileMode) error {
	return writeAtomicBytesWithSync(path, data, mode, false)
}

func writeAtomicBytesWithSync(path string, data []byte, mode os.FileMode, syncData bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, ".index-*.tmp", mode, func(tmp *os.File) error {
		if _, err := tmp.Write(data); err != nil {
			return err
		}
		if syncData {
			return tmp.Sync()
		}
		return nil
	})
}

// Reuse the compressor's window and hash state across snapshots and histories.
var gzipWriterPool = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

func writeGzipFileAtomic(path, pattern string, write func(io.Writer) error) error {
	return writeFileAtomic(path, pattern, 0o600, func(tmp *os.File) error {
		writer := gzipWriterPool.Get().(*gzip.Writer)
		writer.Reset(tmp)
		defer func() {
			writer.Reset(io.Discard)
			gzipWriterPool.Put(writer)
		}()
		writeErr := write(writer)
		closeErr := writer.Close()
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	})
}
