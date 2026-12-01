package v1

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/console/internal/entity"
	dto "github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

func TestDeviceListDelegatesParsedQuery(t *testing.T) {
	t.Parallel()

	mock, engine := devicesTest(t)
	expected := entity.DeviceListQuery{
		Hostname: "lab-pc", Tags: "lab", Discovered: true, Top: 1, Skip: 1, Count: true,
		Filter: &entity.DeviceFilter{Operator: "or", Children: []*entity.DeviceFilter{
			{Operator: "contains", Field: entity.DeviceOS, Value: "ubuntu"},
			{Operator: "and", Children: []*entity.DeviceFilter{
				{Operator: "eq", Field: entity.DeviceSKU, Value: "vpro"},
				{Operator: "eq", Field: entity.DeviceLMS, Value: "false"},
			}},
		}},
		Order: []entity.DeviceSort{{Field: entity.DeviceAMTVersion, Descending: true}, {Field: "hostname"}},
	}
	mock.EXPECT().ListDevices(gomock.Any(), "", expected).Return([]dto.Device{{GUID: "guid1"}}, 3, nil)

	query := url.Values{
		"hostname": {"lab-pc"}, "tags": {"lab"}, "discovered": {"true"},
		"$filter":  {"contains(os,'UBUNTU') or skuType eq 'VPRO' and lmsInstalled eq false"},
		"$orderby": {"amtVersion desc, hostname"}, "$top": {"1"}, "$skip": {"1"}, "$count": {"true"},
	}
	res := httptest.NewRecorder()
	engine.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/devices?"+query.Encode(), http.NoBody))
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), `"totalCount":3`)
}

func TestDeviceListRejectsInvalidQuery(t *testing.T) {
	t.Parallel()

	_, engine := devicesTest(t)

	for _, test := range []struct{ key, value string }{
		{"$top", ""},
		{"$orderby", "invalid"},
		{"$orderby", ""},
		{"$orderby", "hostname sideways"},
		{"$orderby", "hostname,"},
		{"$orderby", "hostname asc desc"},
		{"$filter", ""},
		{"$filter", "skuType ne 'vPro'"},
		{"$filter", "not lmsInstalled eq true"},
		{"$filter", "contains(deviceInfo.osDistro,'linux')"},
		{"$filter", "os eq 'Linux'"},
		{"$filter", "startswith(os,'win')"},
		{"$filter", "lmsInstalled eq 'true'"},
		{"$filter", "(skuType eq 'vPro'"},
		{"$filter", "skuType eq 'vPro' or"},
		{"$filter", "skuType eq 'invalid'"},
		{"$filter", "currentMode eq 'invalid'"},
		{"$filter", "skuType eq 'vPro'and lmsInstalled eq true"},
		{"$filter", "skuType eq 'vPro' and(lmsInstalled eq true)"},
		{"$filter", "contains(os,'Ubuntu') extra"},
		{"$filter", "contains(os,'Ubuntu'"},
		{"$filter", "contains(os,Ubuntu)"},
	} {
		t.Run(test.key+"/"+test.value, func(t *testing.T) {
			t.Parallel()

			res := httptest.NewRecorder()
			query := url.Values{test.key: {test.value}}.Encode()
			engine.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/devices?"+query, http.NoBody))
			require.Equal(t, http.StatusBadRequest, res.Code)
		})
	}
}

func TestParseDeviceInventoryPredicates(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		expression, field, operator, value string
	}{
		{"skuType eq 'VPRO'", entity.DeviceSKU, "eq", "vpro"},
		{"contains(os,'O''Brien')", entity.DeviceOS, "contains", "o'brien"},
		{"startswith(amtVersion,'16.1')", entity.DeviceAMTVersion, "startswith", "16.1"},
		{"currentMode eq 'ACM'", entity.DeviceMode, "eq", "acm"},
		{"lmsInstalled eq true", entity.DeviceLMS, "eq", "true"},
	} {
		t.Run(test.expression, func(t *testing.T) {
			t.Parallel()

			filter, err := parseDeviceFilter(test.expression)
			require.NoError(t, err)
			require.Equal(t, &entity.DeviceFilter{Field: test.field, Operator: test.operator, Value: test.value}, filter)
		})
	}
}

func TestParseDeviceFilterParenthesesChangePrecedence(t *testing.T) {
	t.Parallel()

	ungrouped, err := parseDeviceFilter("skuType eq 'vPro' or skuType eq 'ISM' and lmsInstalled eq false")
	require.NoError(t, err)
	require.Equal(t, "or", ungrouped.Operator)
	require.Len(t, ungrouped.Children, 2)
	require.Equal(t, "and", ungrouped.Children[1].Operator)

	grouped, err := parseDeviceFilter("(skuType eq 'vPro' or skuType eq 'ISM') and lmsInstalled eq false")
	require.NoError(t, err)
	require.Equal(t, "and", grouped.Operator)
	require.Len(t, grouped.Children, 2)
	require.Equal(t, "or", grouped.Children[0].Operator)
}

func TestDeviceListTopZeroAndDefault(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, suffix, body string
		query              entity.DeviceListQuery
	}{
		{"zero with count", "?hostname=lab&%24top=0&%24count=true", `{"totalCount":2,"data":[]}`, entity.DeviceListQuery{Hostname: "lab", Count: true}},
		{"zero without count", "?%24top=0", `[]`, entity.DeviceListQuery{}},
		{"omitted top", "?hostname=lab&%24count=true", "", entity.DeviceListQuery{Hostname: "lab", Top: DefaultPageSize, Count: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			mock, engine := devicesTest(t)
			query := test.query

			rows := []dto.Device{}
			if query.Top > 0 {
				rows = append(rows, dto.Device{GUID: "g1"})
			}

			mock.EXPECT().ListDevices(gomock.Any(), "", query).Return(rows, 2, nil)

			res := httptest.NewRecorder()
			engine.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/devices"+test.suffix, http.NoBody))
			require.Equal(t, http.StatusOK, res.Code, res.Body.String())

			if test.body == "" {
				require.Contains(t, res.Body.String(), `"guid":"g1"`)

				return
			}

			require.JSONEq(t, test.body, res.Body.String())
		})
	}
}

func TestDeviceListRejectsRepeatedFilter(t *testing.T) {
	t.Parallel()

	_, engine := devicesTest(t)
	query := url.Values{"$filter": {"skuType eq 'vPro'", "skuType eq 'ISM'"}}
	res := httptest.NewRecorder()
	engine.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/devices?"+query.Encode(), http.NoBody))

	require.Equal(t, http.StatusBadRequest, res.Code)
	require.Contains(t, res.Body.String(), "$filter may only appear once")
}
