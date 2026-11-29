package sessiontest

import (
	"path/filepath"
	"testing"

	"github.com/liustack/tifa/tifatest"
)

func TestFileStoreIsAValidStore(t *testing.T) {
	tifatest.TestSessionStore(t, &FileStore{Path: filepath.Join(t.TempDir(), "sessions.json")})
}
