package mongo_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"

	mongo "github.com/device-management-toolkit/console/internal/usecase/nosqldb/mongo"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func TestBackfillDeviceIDs(t *testing.T) {
	t.Parallel()

	devicesNS := "testdb." + mongo.CollectionDevices
	log := logger.New("error")

	t.Run("sets a UUID only where the id is still empty", func(t *testing.T) {
		t.Parallel()

		db, md, cc := newMonitoredDB(t)
		md.AddResponses(
			findResponse(devicesNS, bson.D{{Key: "_id", Value: "doc-1"}}, bson.D{{Key: "_id", Value: "doc-2"}}),
			// One bulk write for both; another instance filled doc-2 first.
			updateResponse(1),
		)

		require.NoError(t, mongo.BackfillDeviceIDs(context.Background(), db, log))

		// The find has no soft-delete condition, so deleted devices are included.
		find, ok := cc.byName("find")
		require.True(t, ok)

		var findCmd struct {
			Filter bson.M `bson:"filter"`
		}

		require.NoError(t, bson.Unmarshal(find, &findCmd))
		require.Len(t, findCmd.Filter, 1)
		require.Contains(t, findCmd.Filter, "id")

		update, ok := cc.byName("update")
		require.True(t, ok)

		var updateCmd struct {
			Updates []struct {
				Q bson.M `bson:"q"`
				U struct {
					Set bson.M `bson:"$set"`
				} `bson:"u"`
			} `bson:"updates"`
		}

		require.NoError(t, bson.Unmarshal(update, &updateCmd))
		require.Len(t, updateCmd.Updates, 2, "both devices go in one bulk write")
		require.Equal(t, "doc-1", updateCmd.Updates[0].Q["_id"])
		require.Equal(t, "doc-2", updateCmd.Updates[1].Q["_id"])
		require.Contains(t, updateCmd.Updates[0].Q, "id", "the update is guarded by the empty-id condition")
		require.Len(t, updateCmd.Updates[0].U.Set, 1, "only id is written")

		id, ok := updateCmd.Updates[0].U.Set["id"].(string)
		require.True(t, ok)

		_, err := uuid.Parse(id)
		require.NoError(t, err)
	})

	t.Run("sends a large fleet in batches", func(t *testing.T) {
		t.Parallel()

		docs := make([]bson.D, 0, 501)
		for i := range 501 {
			docs = append(docs, bson.D{{Key: "_id", Value: i}})
		}

		db, md := newMockedDB(t)
		// 501 devices: one full bulk write of 500, then one with the last device.
		md.AddResponses(findResponse(devicesNS, docs...), updateResponse(500), updateResponse(1))

		require.NoError(t, mongo.BackfillDeviceIDs(context.Background(), db, log))
	})

	t.Run("does nothing when every device has an id", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		// Only the find is answered. An update would find no queued reply and fail.
		md.AddResponses(findResponse(devicesNS))

		require.NoError(t, mongo.BackfillDeviceIDs(context.Background(), db, log))
	})

	t.Run("fails when the devices cannot be read", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		// The find fails, and so does the count of what is left.
		md.AddResponses(commandErrorResponse(), commandErrorResponse())

		err := mongo.BackfillDeviceIDs(context.Background(), db, log)
		require.ErrorContains(t, err, "find:")
	})

	t.Run("fails when an update fails", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		md.AddResponses(
			findResponse(devicesNS, bson.D{{Key: "_id", Value: "doc-1"}}),
			commandErrorResponse(),
			// The count of devices still without an id.
			findResponse(devicesNS, bson.D{{Key: "n", Value: int32(1)}}),
		)

		err := mongo.BackfillDeviceIDs(context.Background(), db, log)
		require.ErrorContains(t, err, "update:")
		require.ErrorContains(t, err, "1 device(s) still without an id")
	})
}
