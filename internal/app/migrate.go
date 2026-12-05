package app

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres" // postgres driver
	dbdbdb "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source"
	_ "github.com/golang-migrate/migrate/v4/source/file" // for file source
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "modernc.org/sqlite" // sqlite3 driver

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
	"github.com/device-management-toolkit/console/pkg/db"
)

const (
	_defaultAttempts     = 20
	_defaultTimeout      = time.Second
	_directoryPermission = 0o755
)

//go:embed all:migrations
var content embed.FS

var errMigrate = errors.New("migrate error")

func MigrationError(op string) error {
	return fmt.Errorf("%w: %s", errMigrate, op)
}

func Init(cfg *config.Config) error {
	// Mongo is schemaless; ensureIndexes (in internal/usecase/nosqldb/mongo)
	// creates the unique constraints. SQL migrations don't apply.
	if cfg.Provider == ProviderMongo {
		return nil
	}

	databaseURL := cfg.DB.URL
	if databaseURL == "" {
		log.Printf("migrate: environment variable not declared: DB_URL -- using embedded database")
	}

	postgres := strings.HasPrefix(databaseURL, db.PostgresPrefix)

	migrationsSource, err := sqlMigrations(postgres)
	if err != nil {
		log.Fatal(err)
	}

	if postgres {
		err := setupHostedDB(migrationsSource, databaseURL)
		if err != nil {
			return err
		}
	} else {
		// make sure the directory exists
		err := setupLocalDB(migrationsSource)
		if err != nil {
			return err
		}
	}

	return nil
}

const deviceInventoryMigrationVersion = 20261127000000

func sqlMigrations(postgres bool) (source.Driver, error) {
	driver, err := iofs.New(content, "migrations")
	if err != nil {
		return nil, fmt.Errorf("open SQL migrations: %w", err)
	}

	if postgres {
		return postgresMigrationSource{driver}, nil
	}

	return driver, nil
}

type postgresMigrationSource struct {
	source.Driver
}

// ReadUp adds the PostgreSQL collation to the marked sort keys. SQLite uses
// its default binary collation when those markers remain SQL comments.
func (p postgresMigrationSource) ReadUp(version uint) (io.ReadCloser, string, error) {
	reader, name, err := p.Driver.ReadUp(version)
	if err != nil || version != deviceInventoryMigrationVersion {
		return reader, name, err
	}

	defer reader.Close()

	script, err := io.ReadAll(reader)
	if err != nil {
		return nil, "", fmt.Errorf("read device inventory migration: %w", err)
	}

	migrationSQL := strings.ReplaceAll(string(script), "/* inventory sort collation */", `COLLATE "C"`)

	return io.NopCloser(strings.NewReader(migrationSQL)), name, nil
}

func setupLocalDB(migrationsSource source.Driver) error {
	dirname, err := os.UserConfigDir()
	if err != nil {
		return err
	}

	consoleDir := filepath.Join(dirname, "device-management-toolkit")

	if _, err = os.Stat(consoleDir); os.IsNotExist(err) {
		if err1 := os.Mkdir(consoleDir, _directoryPermission); err1 != nil {
			return err1
		}
	}

	log.Printf("DB path : %s\n", filepath.Join(consoleDir, "console.db"))

	sqlDB, err := sql.Open("sqlite", filepath.Join(consoleDir, "console.db"))
	if err != nil {
		return err
	}

	defer func() {
		if err1 := sqlDB.Close(); err1 != nil {
			return
		}
	}()

	driver, err := dbdbdb.WithInstance(sqlDB, &dbdbdb.Config{})
	if err != nil {
		return err
	}

	m, err := migrate.NewWithInstance("iofs", migrationsSource, "console", driver)
	if err != nil {
		return err
	}

	err = m.Up()
	if err != nil {
		if !errors.Is(err, migrate.ErrNoChange) {
			return err
		}
	}

	_, err = sqlDB.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
	if err != nil {
		return err
	}

	defer m.Close()

	return backfillSQLInventory(sqlDB)
}

func setupHostedDB(migrationsSource source.Driver, databaseURL string) error {
	migrationURL := db.MigrationDSN(databaseURL)
	if migrationURL != databaseURL {
		log.Printf("Migrate: DB_URL sets no sslmode; migrating with sslmode=disable. " +
			"Set sslmode explicitly (e.g. verify-full) to migrate over TLS")
	}

	databaseURL = migrationURL

	var (
		attempts = _defaultAttempts
		err      error
		m        *migrate.Migrate
	)

	for attempts > 0 {
		m, err = migrate.NewWithSourceInstance("iofs", migrationsSource, databaseURL)
		if err == nil {
			break
		}

		log.Printf("Migrate: postgres is trying to connect, attempts left: %d", attempts)
		time.Sleep(_defaultTimeout)

		attempts--
	}

	if err != nil {
		return MigrationError(fmt.Sprintf("postgres connect error: %s", err))
	}

	err = m.Up()
	defer m.Close()

	if err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return MigrationError(fmt.Sprintf("up error: %s", err))
	}

	if errors.Is(err, migrate.ErrNoChange) {
		log.Printf("Migrate: no change")
	} else {
		log.Printf("Migrate: up success")
	}

	pool, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("open PostgreSQL inventory backfill connection: %w", err)
	}
	defer pool.Close()

	return backfillSQLInventory(pool)
}

func backfillSQLInventory(pool *sql.DB) error {
	database := &db.SQL{Pool: pool, Builder: squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)}
	if err := sqldb.NewDeviceRepo(database, nil).BackfillDeviceInventory(context.Background()); err != nil {
		return fmt.Errorf("backfill device inventory: %w", err)
	}

	return nil
}
