package app

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite" // sqlite3 driver
)

func TestMigrateDomainSuffixLowercase(t *testing.T) {
	t.Parallel()

	script, err := content.ReadFile("migrations/20261218000000_migrate_domain_suffix_lowercase.up.sql")
	require.NoError(t, err)

	sqlDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)

	defer sqlDB.Close()

	_, err = sqlDB.Exec(`CREATE TABLE domains (name TEXT, domain_suffix TEXT, tenant_id TEXT, UNIQUE (domain_suffix, tenant_id))`)
	require.NoError(t, err)

	rows := [][3]string{
		{"mixed", " VproDemo.COM ", ""},
		{"lower", "example.com", ""},
		{"kept", "Example.com", ""},
		{"kept2", "EXAMPLE.COM", ""},
		{"tenant", "Example.com", "t1"},
		{"first", "Intel.com", ""},
		{"second", "INTEL.COM", ""},
	}
	for _, r := range rows {
		_, err = sqlDB.Exec(`INSERT INTO domains VALUES (?, ?, ?)`, r[0], r[1], r[2])
		require.NoError(t, err)
	}

	// Run twice: a second run must change nothing.
	for range 2 {
		_, err = sqlDB.Exec(string(script))
		require.NoError(t, err)
	}

	want := map[string]string{
		"mixed": "vprodemo.com", "lower": "example.com", "kept": "Example.com", "kept2": "EXAMPLE.COM", "tenant": "example.com",
		"first": "intel.com", "second": "INTEL.COM",
	}

	for name, suffix := range want {
		var got string

		require.NoError(t, sqlDB.QueryRow(`SELECT domain_suffix FROM domains WHERE name = ?`, name).Scan(&got), name)
		require.Equal(t, suffix, got, name)
	}
}
