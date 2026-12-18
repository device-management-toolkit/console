package mongo

import (
	"context"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/device-management-toolkit/console/pkg/logger"
)

// MigrateDomainSuffixLowercase is the Mongo counterpart of the SQL migration
// 20261218000000_migrate_domain_suffix_lowercase. Of the domains of a tenant that
// share a suffix apart from case, only one is lowercased, and none when a lowercase
// one exists. It changes nothing on a later start, so it needs no marker.
func MigrateDomainSuffixLowercase(ctx context.Context, db *mongo.Database, log logger.Interface) error {
	col := db.Collection(CollectionDomains)

	cur, err := col.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: fieldProfileName, Value: 1}}))
	if err != nil {
		return fmt.Errorf("mongo.MigrateDomainSuffixLowercase: find: %w", err)
	}

	var docs []struct {
		ID           any    `bson:"_id"`
		DomainSuffix string `bson:"domainsuffix"`
		TenantID     string `bson:"tenantid"`
	}

	if err := cur.All(ctx, &docs); err != nil {
		return fmt.Errorf("mongo.MigrateDomainSuffixLowercase: read: %w", err)
	}

	key := func(tenantID, suffix string) string { return tenantID + "\x00" + suffix }
	taken := make(map[string]bool, len(docs))

	for _, d := range docs {
		if d.DomainSuffix == strings.ToLower(strings.TrimSpace(d.DomainSuffix)) {
			taken[key(d.TenantID, d.DomainSuffix)] = true
		}
	}

	modified := 0

	for _, d := range docs {
		suffix := strings.ToLower(strings.TrimSpace(d.DomainSuffix))
		if taken[key(d.TenantID, suffix)] {
			continue
		}

		taken[key(d.TenantID, suffix)] = true

		if _, err := col.UpdateOne(ctx, bson.M{"_id": d.ID}, bson.M{opSet: bson.M{fieldDomainSuffix: suffix}}); err != nil {
			return fmt.Errorf("mongo.MigrateDomainSuffixLowercase: update: %w", err)
		}

		modified++
	}

	if modified > 0 {
		log.Info("mongo migration: %d domain suffix(es) lowercased", modified)
	}

	return nil
}
