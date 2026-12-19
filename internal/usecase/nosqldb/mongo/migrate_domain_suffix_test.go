package mongo_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	mongodriver "go.mongodb.org/mongo-driver/v2/mongo"

	mongo "github.com/device-management-toolkit/console/internal/usecase/nosqldb/mongo"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func domainDoc(id, suffix, tenantID string) bson.D {
	return bson.D{
		{Key: "_id", Value: id},
		{Key: "domainsuffix", Value: suffix},
		{Key: "tenantid", Value: tenantID},
	}
}

func TestMigrateDomainSuffixLowercase(t *testing.T) {
	t.Parallel()

	ns := "testdb." + mongo.CollectionDomains

	run := func(db *mongodriver.Database) error {
		return mongo.MigrateDomainSuffixLowercase(context.Background(), db, logger.New("error"))
	}

	t.Run("lowercases one domain per suffix and tenant", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		// Two updates are answered: "a" and "e". An update of "b", "c" or "d" would find no reply and fail.
		md.AddResponses(
			findResponse(
				ns,
				domainDoc("a", " VproDemo.COM ", ""),
				domainDoc("b", "VPRODEMO.com", ""),
				domainDoc("c", "example.com", ""),
				domainDoc("d", "Example.com", ""),
				domainDoc("e", "Example.com", "t1"),
			),
			updateResponse(1),
			updateResponse(1),
		)

		require.NoError(t, run(db))
	})

	t.Run("does nothing when every suffix is lowercase", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		md.AddResponses(findResponse(ns, domainDoc("a", "vprodemo.com", "")))

		require.NoError(t, run(db))
	})

	t.Run("fails when the domains cannot be read", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		md.AddResponses(commandErrorResponse())

		require.ErrorContains(t, run(db), "find:")
	})

	t.Run("fails when an update fails", func(t *testing.T) {
		t.Parallel()

		db, md := newMockedDB(t)
		md.AddResponses(findResponse(ns, domainDoc("a", "VproDemo.com", "")), commandErrorResponse())

		require.ErrorContains(t, run(db), "update:")
	})
}
