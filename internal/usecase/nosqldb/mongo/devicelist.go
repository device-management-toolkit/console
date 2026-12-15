package mongo

import (
	"context"
	"regexp"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/device-management-toolkit/console/internal/entity"
)

const (
	fieldDeviceInfo = "deviceinfo"
	opAnd           = "$and"
	opEq            = "$eq"
	opOptions       = "$options"
)

// fwSku bits as divisor and modulus, so they can be tested without $bitAnd
// (MongoDB 6.3+): ISM is bit 0x10 (16, 2); bits 0x18 (8, 4) are 1 for vPro
// and 0 for none.
const (
	skuISMDivisor, skuISMModulus       = 16, 2
	skuFamilyDivisor, skuFamilyModulus = 8, 4
)

// List returns one page of the tenant's devices matching every filter in q,
// in q.OrderBy order, and the number of devices that match in total.
func (r *DeviceRepo) List(ctx context.Context, tenantID string, q entity.DeviceListQuery) ([]entity.Device, int, error) {
	if tenantID != "" && !identifierRegex.MatchString(tenantID) {
		return []entity.Device{}, 0, nil
	}

	filter := deviceListFilter(tenantID, q)

	count, err := r.col.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, errDeviceDatabase.Wrap("List", "CountDocuments", err)
	}

	limit := int64(DefaultTop)
	if q.Top > 0 {
		limit = int64(q.Top)
	}

	offset := int64(0)
	if q.Skip > 0 {
		offset = int64(q.Skip)
	}

	devs, err := r.findSorted(ctx, "List", filter, q.OrderBy, limit, offset)
	if err != nil {
		return nil, 0, err
	}

	return devs, int(count), nil
}

// deviceListFilter builds the filter for a device list: the tenant plus every
// filter in q, combined with AND.
func deviceListFilter(tenantID string, q entity.DeviceListQuery) bson.M {
	var conds bson.A

	switch q.State {
	case entity.DeviceStateActivated:
		conds = append(conds, bson.M{opNor: bson.A{discoveredStateFilter()}})
	case entity.DeviceStateDiscovered:
		conds = append(conds, discoveredStateFilter())
	case entity.DeviceStateAll:
	}

	if len(q.Tags) > 0 {
		// Tags are a comma-joined string (SQL-compat); regex against it.
		tags := make(bson.A, 0, len(q.Tags))
		for _, t := range q.Tags {
			tags = append(tags, bson.M{fieldTags: bson.M{opRegex: "(^|,)" + regexp.QuoteMeta(t) + "(,|$)"}})
		}

		op := opOr
		if q.MatchAllTags {
			op = opAnd
		}

		conds = append(conds, bson.M{op: tags})
	}

	if q.Filter != nil {
		conds = append(conds, filterDocument(*q.Filter))
	}

	filter := bson.M{fieldTenantID: tenantID}
	if len(conds) > 0 {
		filter[opAnd] = conds
	}

	return filter
}

// filterDocument turns a parsed $filter into a Mongo filter. deviceinfo is the
// reported JSON stored as a string, so its fields are matched with regexes on
// that string; operand text is quoted, so it matches literally.
func filterDocument(f entity.DeviceFilter) bson.M {
	switch f.Op {
	case entity.DeviceFilterOpAnd, entity.DeviceFilterOpOr:
		operands := make(bson.A, 0, len(f.Operands))
		for _, operand := range f.Operands {
			operands = append(operands, filterDocument(operand))
		}

		if f.Op == entity.DeviceFilterOpAnd {
			return bson.M{opAnd: operands}
		}

		return bson.M{opOr: operands}
	case entity.DeviceFilterOpTerm:
	}

	t := f.Term

	switch t.Field {
	case entity.FilterSKUType:
		return bson.M{"$expr": skuTypeExpr(t.SKUType)}
	case entity.FilterControlMode:
		return controlModeFilter(t.ControlMode)
	case entity.FilterLMSInstalled:
		value := "false"
		if t.LMSInstalled {
			value = "true"
		}

		return reportedMatch(`"lmsInstalled":` + value + `\b`)
	case entity.FilterOSContains:
		text := regexp.QuoteMeta(t.Text)

		return bson.M{opOr: bson.A{
			reportedMatch(`"osDistro":"[^"]*` + text),
			// osName counts only when osDistro is missing or empty.
			bson.M{opAnd: bson.A{
				bson.M{fieldDeviceInfo: bson.M{"$not": bson.Regex{Pattern: `"osDistro":"[^"]`}}},
				reportedMatch(`"osName":"[^"]*` + text),
			}},
		}}
	case entity.FilterAMTVersionPrefix:
		return reportedMatch(`"fwVersion":"` + regexp.QuoteMeta(t.Text))
	}

	return bson.M{fieldGUID: bson.M{opIn: bson.A{}}}
}

// reportedMatch matches a case-insensitive regex against the deviceinfo string.
func reportedMatch(pattern string) bson.M {
	return bson.M{fieldDeviceInfo: bson.M{opRegex: pattern, opOptions: "i"}}
}

// skuTypeExpr tests the fwSku bits in deviceinfo. A missing fwSku matches no family.
func skuTypeExpr(t entity.SKUType) bson.M {
	sku := bson.M{"$let": bson.M{
		"vars": bson.M{"m": bson.M{"$regexFind": bson.M{"input": "$" + fieldDeviceInfo, "regex": `"fwSku":"([0-9]+)"`}}},
		"in":   bson.M{"$toLong": bson.M{"$arrayElemAt": bson.A{"$$m.captures", 0}}},
	}}
	// bits returns floor(sku / div) mod n.
	bits := func(div, n int) bson.M {
		return bson.M{"$mod": bson.A{bson.M{"$floor": bson.M{"$divide": bson.A{sku, div}}}, n}}
	}

	switch t {
	case entity.SKUTypeISM:
		return bson.M{opEq: bson.A{bits(skuISMDivisor, skuISMModulus), 1}}
	case entity.SKUTypeVPro:
		return bson.M{opEq: bson.A{bits(skuFamilyDivisor, skuFamilyModulus), 1}}
	case entity.SKUTypeNone:
		return bson.M{opEq: bson.A{bits(skuFamilyDivisor, skuFamilyModulus), 0}}
	}

	return bson.M{opEq: bson.A{1, 0}}
}

// controlModeFilter matches devices in one control mode from currentmode.
func controlModeFilter(m entity.ControlMode) bson.M {
	switch m {
	case entity.ControlModeACM:
		return bson.M{fieldCurrentMode: bson.M{opRegex: "admin", opOptions: "i"}}
	case entity.ControlModeCCM:
		return bson.M{fieldCurrentMode: bson.M{opRegex: "client", opOptions: "i"}}
	case entity.ControlModeNotActivated:
		// null also matches a device with no currentmode at all.
		return bson.M{opOr: bson.A{
			bson.M{fieldCurrentMode: nil},
			bson.M{fieldCurrentMode: bson.M{opRegex: `^\s*(not activated|pre-provisioning state)?\s*$`, opOptions: "i"}},
		}}
	}

	return bson.M{fieldGUID: bson.M{opIn: bson.A{}}}
}
