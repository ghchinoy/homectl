//go:build embed_ui

package ui

import (
	"io/fs"
	"testing"
)

func TestDistFS_EmbeddedBundleContainsIndexHTML(t *testing.T) {
	sub, ok := DistFS()
	if !ok || sub == nil {
		t.Fatalf("DistFS(embed_ui) = (%v, %v), want embedded ui/dist filesystem", sub, ok)
	}
	data, err := fs.ReadFile(sub, "index.html")
	if err != nil || len(data) == 0 {
		t.Fatalf("fs.ReadFile(sub, index.html) = (%d bytes, %v), want non-empty index.html", len(data), err)
	}
}
