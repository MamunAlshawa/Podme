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
	Valkey      = "valkey"
	Meilisearch = "meilisearch"
)

// Valkey logical database budget: database 0 is reserved for legacy data and
// admin use; apps allocate from 1 through ValkeyDatabases-1.
const ValkeyDatabases = 64
const ValkeyFirstDatabase = 1
const ValkeyLastDatabase = ValkeyDatabases - 1

// Shared lists the one shared service app per supported service. MySQL is
// deliberately absent: every MySQL-protocol app uses MariaDB. Redis is no
// longer shared; its former apps use Valkey logical databases.
var Shared = []string{MariaDB, Postgres, Mongo, Valkey, Meilisearch}

// Repositories maps each shared service app to the exact image repositories it
// may run. A basename match is not enough: an attacker-controlled registry
// using the same image name must never receive service credentials/volumes.
var Repositories = map[string][]string{
	MariaDB:     {"lscr.io/linuxserver/mariadb"},
	Postgres:    {"docker.io/pgvector/pgvector"},
	Mongo:       {"docker.io/library/mongo"},
	Valkey:      {"docker.io/valkey/valkey"},
	Meilisearch: {"docker.io/getmeili/meilisearch"},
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

// PostgresExtensionAllowlist is the set of extensions catalog apps may ask the
// shared Postgres provisioner to install as superuser. Anything outside this
// vetted list is rejected by both storegen and the runtime.
var PostgresExtensionAllowlist = []string{
	"cube",
	"earthdistance",
	"pg_trgm",
	"unaccent",
	"uuid-ossp",
	"vector",
}

// PostgresExtensionDependencies makes ordering explicit so CASCADE is not
// needed when an extension depends on another allowlisted extension.
var PostgresExtensionDependencies = map[string][]string{
	"earthdistance": {"cube"},
}

// IsShared reports whether name is a supported shared service app.
func IsShared(name string) bool {
	return slices.Contains(Shared, name)
}

// SupportsSecondDatabase reports whether a shared service can allocate a
// second logical database for one app (NetBox tasks/cache).
func SupportsSecondDatabase(service string) bool {
	return service == Valkey
}

// RepositoryMatches reports whether service may run an image whose repository
// is exactly one of its allowlisted repositories.
func RepositoryMatches(service, repository string) bool {
	return slices.Contains(Repositories[service], repository)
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
