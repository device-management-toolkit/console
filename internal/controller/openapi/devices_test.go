package openapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

func TestRegisterDeviceRoutes_RedirectStatusSchema(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()
	f.RegisterDeviceRoutes()

	specBytes, err := f.GetOpenAPISpec()
	require.NoError(t, err)

	var spec struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Content map[string]struct {
					Schema struct {
						Ref string `json:"$ref"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"responses"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(specBytes, &spec))

	ref := spec.Paths["/api/v1/devices/redirectstatus/{guid}"]["get"].Responses["200"].Content["application/json"].Schema.Ref
	require.True(t, strings.HasPrefix(ref, "#/components/schemas/"))

	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(spec.Components.Schemas[strings.TrimPrefix(ref, "#/components/schemas/")], &schema))
	properties := schema.Properties

	statusJSON, err := json.Marshal(dto.RedirectStatus{})
	require.NoError(t, err)

	var statusFields map[string]bool
	require.NoError(t, json.Unmarshal(statusJSON, &statusFields))
	require.Len(t, properties, len(statusFields))

	for field := range statusFields {
		require.Contains(t, properties, field)
		require.Equal(t, "boolean", properties[field].Type)
	}
}

func TestRegisterDeviceRoutes_IncludesExportEndpoint(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()
	f.RegisterDeviceRoutes()

	specBytes, err := f.GetOpenAPISpec()
	require.NoError(t, err)

	var spec map[string]interface{}
	require.NoError(t, json.Unmarshal(specBytes, &spec))

	paths, ok := spec["paths"].(map[string]interface{})
	require.True(t, ok)

	require.Contains(t, paths, "/api/v1/devices/export", "device export route should be registered")
	require.NotContains(t, paths, "/api/v1/auth/setup")
	require.NotContains(t, paths, "/api/v1/auth/setup/status")

	exportPath, ok := paths["/api/v1/devices/export"].(map[string]interface{})
	require.True(t, ok)
	require.Contains(t, exportPath, "get", "device export GET operation should be registered")
}

func TestDeviceSchema_ServerManagedFieldsAreReadOnly(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()
	f.RegisterDeviceRoutes()

	specBytes, err := f.GetOpenAPISpec()
	require.NoError(t, err)

	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					ReadOnly bool `json:"readOnly"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(specBytes, &spec))

	props := spec.Components.Schemas["Device"].Properties
	require.NotEmpty(t, props, "Device schema should be exported")

	for _, name := range []string{"id", "createdDate", "lastUpdated"} {
		require.Contains(t, props, name)
		require.True(t, props[name].ReadOnly, "%s should be readOnly", name)
	}

	require.False(t, props["hostname"].ReadOnly, "editable fields stay writable")

	infoProps := spec.Components.Schemas["DeviceInfo"].Properties
	require.Contains(t, infoProps, "guidUnresolved")
	require.True(t, infoProps["guidUnresolved"].ReadOnly, "guidUnresolved should be readOnly")
}

func TestDeviceExamples_IncludeServerManagedFields(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()

	list, err := f.getDevices(nil)
	require.NoError(t, err)
	require.NotEmpty(t, list.Data)

	for i := range list.Data {
		require.NotEmpty(t, list.Data[i].ID)
		require.Equal(t, exampleCreatedDate, list.Data[i].CreatedDate)
		require.Equal(t, exampleLastUpdated, list.Data[i].LastUpdated)
	}

	one, err := f.getDeviceByID(nil)
	require.NoError(t, err)
	require.Equal(t, exampleDeviceID, one.ID)
	require.Equal(t, exampleCreatedDate, one.CreatedDate)
	require.Equal(t, exampleLastUpdated, one.LastUpdated)
}

func TestExportDevices_ReturnsExampleRecord(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()

	resp, err := f.exportDevices(nil)
	require.NoError(t, err)
	require.Equal(t, 1, resp.Summary.TotalCount)
	require.Len(t, resp.Data, 1)
	require.Equal(t, exampleDeviceGUID, resp.Data[0].GUID)
}

func TestGetDeviceByID_ExampleIncludesSerialNumber(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()

	device, err := f.getDeviceByID(nil)
	require.NoError(t, err)
	require.NotNil(t, device.DeviceInfo)
	require.Equal(t, "PF4ABCDE", device.DeviceInfo.SerialNumber)
}

func TestRegisterDeviceRoutes_PasswordChangeContract(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()
	f.RegisterDeviceRoutes()

	specBytes, err := f.GetOpenAPISpec()
	require.NoError(t, err)

	var spec struct {
		Paths map[string]map[string]struct {
			Security    []map[string][]string      `json:"security"`
			RequestBody json.RawMessage            `json:"requestBody"`
			Responses   map[string]json.RawMessage `json:"responses"`
		} `json:"paths"`
	}

	require.NoError(t, json.Unmarshal(specBytes, &spec))
	require.Contains(t, spec.Paths, "/api/v1/authorize/password")
	operation := spec.Paths["/api/v1/authorize/password"]["post"]
	require.NotEmpty(t, operation.Security)
	require.NotEmpty(t, operation.RequestBody)

	for _, status := range []string{"200", "400", "401", "404", "500"} {
		require.Contains(t, operation.Responses, status)
	}

	require.Contains(t, string(specBytes), "currentPassword")
	require.Contains(t, string(specBytes), "newPassword")
	require.Contains(t, string(specBytes), "confirmPassword")
}

func TestResolveDeviceGUID_ExampleReturnsADevice(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()

	device, err := f.resolveDeviceGUID(nil)
	require.NoError(t, err)
	require.NotEmpty(t, device.GUID)
}
