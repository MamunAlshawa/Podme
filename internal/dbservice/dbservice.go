// Package dbservice defines the shared services Podme supports.
//
// There is exactly one shared store app per supported service. Every app that
// needs a shared service gets its own credentials inside that service instead
// of running its own database/search server. storegen validates the catalogue
// against this list and store provisions through the matching service app, so
// both stay in sync.
package dbservice

import (
	"slices"
	"strings"
)

// Shared service app names.
const (
	MariaDB     = "mariadb"
	Postgres    = "postgres"
	Mongo       = "mongo"
	Redis       = "redis"
	Valkey      = "valkey"
	Meilisearch = "meilisearch"
)

// Shared lists the one shared service app per supported service. MySQL is
// deliberately absent: every MySQL-protocol app uses MariaDB.
var Shared = []string{MariaDB, Postgres, Mongo, Redis, Valkey, Meilisearch}

// Images maps each shared service app to the image basenames it may run.
var Images = map[string][]string{
	MariaDB:     {"mariadb", "mariadb-server"},
	Postgres:    {"postgres", "postgresql", "pgvector"},
	Mongo:       {"mongo", "mongodb"},
	Redis:       {"redis"},
	Valkey:      {"valkey"},
	Meilisearch: {"meilisearch"},
}

// AuthSources maps a shared service to its authSource token, for engines where
// clients need to know which database holds the user accounts.
var AuthSources = map[string]string{Mongo: "admin"}

// ServerImages lists database server image basenames that only shared service
// apps may run. MySQL server images appear here too: MySQL-protocol apps use
// the shared MariaDB service.
var ServerImages = []string{
	"mariadb", "mariadb-server", "mysql", "mysql-server", "percona-server",
	"postgres", "postgresql", "pgvector", "mongo", "mongodb", "redis", "valkey",
	"meilisearch",
}

// DataPaths lists container paths where shared services keep their data.
// Non-shared apps must not declare a volume there.
var DataPaths = []string{
	"/var/lib/mysql", "/var/lib/mariadb", "/var/lib/postgresql",
	"/var/lib/redis", "/var/lib/valkey", "/data/db", "/meili_data",
}

// IsShared reports whether name is a supported shared service app.
func IsShared(name string) bool {
	return slices.Contains(Shared, name)
}

// ImageMatches reports whether a shared service may run an image with the
// given basename.
func ImageMatches(service, imageBase string) bool {
	return slices.Contains(Images[service], imageBase)
}

// IsServerImage reports whether an image basename is a database server that
// only a shared service app may run.
func IsServerImage(imageBase string) bool {
	return slices.Contains(ServerImages, imageBase)
}

// IsDataPath reports whether path is, or is inside, a database data directory.
func IsDataPath(path string) bool {
	for _, dir := range DataPaths {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}
