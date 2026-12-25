package finops

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileReportsFailedClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.csv")
	if err := writeFile(path, func(w io.Writer) error { _, err := io.WriteString(w, "ok"); return err }); err != nil {
		t.Fatal(err)
	}
	// Closing early makes the final close fail, like a full disk can.
	if err := writeFile(path, func(w io.Writer) error { return w.(io.Closer).Close() }); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("failed close reported as %v", err)
	}
}
