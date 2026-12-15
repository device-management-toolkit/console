package sqldb

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/device-management-toolkit/console/pkg/db"
	"github.com/device-management-toolkit/console/pkg/logger"
)

type deviceKey struct {
	guid     string
	tenantID string
}

// backfillBatchSize is how many id updates go into one transaction.
const backfillBatchSize = 500

// backfillTimeout caps the whole backfill, so it cannot hold startup for long.
const backfillTimeout = time.Minute

// BackfillDeviceIDs gives every device that has no id one, soft-deleted
// devices included. Safe to run on every start and from several instances.
func BackfillDeviceIDs(ctx context.Context, database *db.SQL, log logger.Interface) error {
	ctx, cancel := context.WithTimeout(ctx, backfillTimeout)
	defer cancel()

	keys, err := devicesWithoutID(ctx, database)
	if err != nil {
		return err
	}

	var filled int64

	for start := 0; start < len(keys); start += backfillBatchSize {
		batch := keys[start:min(start+backfillBatchSize, len(keys))]

		n, err := fillDeviceIDs(ctx, database, batch)
		if err != nil {
			return fmt.Errorf("%d device(s) still without an id: %w", len(keys)-start, err)
		}

		filled += n
	}

	if filled > 0 {
		// The logger does not format, so build the text first.
		log.Info(fmt.Sprintf("device id backfill: %d device(s) given an id", filled))
	}

	return nil
}

// fillDeviceIDs gives the devices in keys an id, in one transaction.
func fillDeviceIDs(ctx context.Context, database *db.SQL, keys []deviceKey) (int64, error) {
	tx, err := database.Pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("sqldb.BackfillDeviceIDs: begin: %w", err)
	}

	// No-op once the transaction is committed.
	defer func() { _ = tx.Rollback() }()

	var filled int64

	for _, k := range keys {
		// id = '' keeps an id another instance set first.
		sqlQuery, args, err := database.Builder.
			Update("devices").
			Set("id", uuid.New().String()).
			Where("guid = ? AND tenantid = ? AND id = ''", k.guid, k.tenantID).
			ToSql()
		if err != nil {
			return 0, fmt.Errorf("sqldb.BackfillDeviceIDs: build update: %w", err)
		}

		res, err := tx.ExecContext(ctx, sqlQuery, args...)
		if err != nil {
			return 0, fmt.Errorf("sqldb.BackfillDeviceIDs: update: %w", err)
		}

		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("sqldb.BackfillDeviceIDs: rows affected: %w", err)
		}

		filled += n
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("sqldb.BackfillDeviceIDs: commit: %w", err)
	}

	return filled, nil
}

func devicesWithoutID(ctx context.Context, database *db.SQL) ([]deviceKey, error) {
	sqlQuery, _, err := database.Builder.
		Select("guid", "tenantid").
		From("devices").
		Where("id = ''").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("sqldb.BackfillDeviceIDs: build select: %w", err)
	}

	rows, err := database.Pool.QueryContext(ctx, sqlQuery)
	if err != nil {
		return nil, fmt.Errorf("sqldb.BackfillDeviceIDs: select: %w", err)
	}

	defer rows.Close()

	var keys []deviceKey

	for rows.Next() {
		var k deviceKey

		if err := rows.Scan(&k.guid, &k.tenantID); err != nil {
			return nil, fmt.Errorf("sqldb.BackfillDeviceIDs: scan: %w", err)
		}

		keys = append(keys, k)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqldb.BackfillDeviceIDs: rows: %w", err)
	}

	return keys, nil
}
