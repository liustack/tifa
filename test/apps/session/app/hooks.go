package app

import (
	"context"
	"os"

	"github.com/liustack/tifa"

	"example.com/sessiontest"
)

// OnStart keeps the sessions in the file named by SESSION_FILE when it is set.
func OnStart(ctx context.Context) error {
	if path := os.Getenv("SESSION_FILE"); path != "" {
		tifa.SetSessionStore(&sessiontest.FileStore{Path: path})
	}
	return nil
}
