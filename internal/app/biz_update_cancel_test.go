package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Deterministically cancel after opening an entry and copying its first
// chunks; no sleeps or scheduler assumptions are needed for the fixture.
type cancelExtractContext struct {
	context.Context
	checks int
	cancel context.CancelFunc
}

func (c *cancelExtractContext) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestUpdateExtractionCancellationAndRetry(t *testing.T) {
	dir := t.TempDir()
	archive, dest := filepath.Join(dir, "update.zip"), filepath.Join(dir, "staged")
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	entry, err := z.Create("Ally.exe")
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("update fixture\n"), 65536)
	if _, err := entry.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controlled := &cancelExtractContext{Context: ctx, checks: 6, cancel: cancel}
	err = extractZipContext(controlled, archive, dest)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled extraction returned %v", err)
	}
	info, err := os.Stat(filepath.Join(dest, "Ally.exe"))
	if err != nil || info.Size() >= int64(len(payload)) {
		t.Fatalf("cancelled extraction did not stop within its entry: %v %v", info, err)
	}
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	if err := extractZipContext(t.Context(), archive, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "Ally.exe"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("retry did not extract complete file")
	}
}

func TestUpdateReadyAndCancelHaveSingleWinner(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		t.Run(map[bool]string{true: "cancel wins", false: "ready wins"}[cancelFirst], func(t *testing.T) {
			a := &App{}
			if err := a.beginUpdateOperation("downloading"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.updateCancel = cancel
			if cancelFirst && !a.CancelUpdate() {
				t.Fatal("active download cannot be cancelled")
			}
			ready := a.commitUpdateDownload(ctx)
			if ready == cancelFirst {
				t.Fatalf("commit ready=%v after cancel=%v", ready, cancelFirst)
			}
			if ready && a.CancelUpdate() {
				t.Fatal("accepted cancellation after ready was finalized")
			}
			if ready && ctx.Err() != nil {
				t.Fatal("ready download was cancelled")
			}
			a.endUpdateOperation()
			if err := a.beginUpdateOperation("downloading"); err != nil {
				t.Fatal("retry remains blocked: ", err)
			}
			a.endUpdateOperation()
		})
	}
}

func TestUpdateReceiptCancellationLeavesNoStagedReceipt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive")
	if err := os.WriteFile(path, bytes.Repeat([]byte("fixture"), 65536), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controlled := &cancelExtractContext{Context: ctx, checks: 3, cancel: cancel}
	if err := saveUpdateReceiptContext(controlled, path, "v2.7.0", "archive"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled receipt returned %v", err)
	}
	if _, err := os.Stat(path + ".receipt.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled receipt persisted: %v", err)
	}
	if err := saveUpdateReceiptContext(t.Context(), path, "v2.7.0", "archive"); err != nil {
		t.Fatal(err)
	}
	if err := verifyUpdateReceipt(path, "v2.7.0", "archive"); err != nil {
		t.Fatal(err)
	}
}
