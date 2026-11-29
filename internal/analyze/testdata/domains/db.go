// Package domains holds the database. The domains under app/ import it, and app/hooks.go imports them.
package domains

import "database/sql"

var DB *sql.DB
