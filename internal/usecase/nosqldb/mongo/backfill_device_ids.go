package mongo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/device-management-toolkit/console/pkg/logger"
)

// docKey is the document key every Mongo document has.
const docKey = "_id"

// backfillBatchSize is how many id updates go into one bulk write.
const backfillBatchSize = 500

// backfillTimeout caps the whole backfill, so it cannot hold startup for long.
const backfillTimeout = time.Minute

// remainingCountTimeout caps the count that is reported when the backfill fails.
const remainingCountTimeout = 5 * time.Second

// BackfillDeviceIDs gives every device that has no id one, soft-deleted
// devices included. Safe to run on every start and from several instances.
// On failure the error says how many devices still have no id.
func BackfillDeviceIDs(ctx context.Context, db *mongo.Database, log logger.Interface) error {
	devices := db.Collection(CollectionDevices)
	// Matches an empty id and, through nil, a missing one.
	withoutID := bson.M{opIn: bson.A{"", nil}}

	fillCtx, cancel := context.WithTimeout(ctx, backfillTimeout)
	defer cancel()

	err := fillDeviceIDs(fillCtx, devices, withoutID, log)
	if err == nil {
		return nil
	}

	countCtx, cancelCount := context.WithTimeout(ctx, remainingCountTimeout)
	defer cancelCount()

	remaining, countErr := devices.CountDocuments(countCtx, bson.M{fieldID: withoutID})
	if countErr != nil {
		return err
	}

	return fmt.Errorf("%d device(s) still without an id: %w", remaining, err)
}

// fillDeviceIDs sets the missing ids in bulk writes of backfillBatchSize.
func fillDeviceIDs(ctx context.Context, devices *mongo.Collection, withoutID bson.M, log logger.Interface) error {
	cur, err := devices.Find(ctx, bson.M{fieldID: withoutID}, options.Find().SetProjection(bson.M{docKey: 1}))
	if err != nil {
		return fmt.Errorf("mongo.BackfillDeviceIDs: find: %w", err)
	}

	defer cur.Close(ctx)

	var filled int64

	// Sends the collected updates as one bulk write and empties the batch.
	batch := make([]mongo.WriteModel, 0, backfillBatchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}

		res, err := devices.BulkWrite(ctx, batch, options.BulkWrite().SetOrdered(false))
		if err != nil {
			return fmt.Errorf("mongo.BackfillDeviceIDs: update: %w", err)
		}

		filled += res.ModifiedCount
		batch = batch[:0]

		return nil
	}

	for cur.Next(ctx) {
		var doc struct {
			Key any `bson:"_id"`
		}

		if err := cur.Decode(&doc); err != nil {
			return fmt.Errorf("mongo.BackfillDeviceIDs: read: %w", err)
		}

		// The id condition keeps an id another instance set first.
		batch = append(batch, mongo.NewUpdateOneModel().
			SetFilter(bson.M{docKey: doc.Key, fieldID: withoutID}).
			SetUpdate(bson.M{opSet: bson.M{fieldID: uuid.New().String()}}))

		if len(batch) == backfillBatchSize {
			if err := flush(); err != nil {
				return err
			}
		}
	}

	if err := cur.Err(); err != nil {
		return fmt.Errorf("mongo.BackfillDeviceIDs: read: %w", err)
	}

	if err := flush(); err != nil {
		return err
	}

	if filled > 0 {
		// The logger does not format, so build the text first.
		log.Info(fmt.Sprintf("device id backfill: %d device(s) given an id", filled))
	}

	return nil
}
