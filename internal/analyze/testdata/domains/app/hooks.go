package app

import (
	"context"

	"example.com/domains/app/projects"
)

// OnStart reaches a domain that reads the database of the root package: the hooks sit above both.
func OnStart(ctx context.Context) error {
	_ = projects.ListProjects()
	return nil
}
