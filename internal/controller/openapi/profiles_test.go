package openapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRegisterProfileRoutesDocumentsExportResponseSchemas(t *testing.T) {
	t.Parallel()

	f := newTestAdapter()
	f.RegisterProfileRoutes()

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
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(specBytes, &spec))

	require.Equal(t, "#/components/schemas/ProfileExportResponse", spec.Paths["/api/v1/admin/profiles/export/{name}"]["get"].Responses["200"].Content["application/json"].Schema.Ref)
	require.Equal(t, "#/components/schemas/ProfileExportV2Response", spec.Paths["/api/v2/admin/profiles/export/{name}"]["get"].Responses["200"].Content["application/json"].Schema.Ref)
	require.Equal(t, "#/components/schemas/ProfileExportKeyResponse", spec.Paths["/api/v2/admin/profiles/export/keys/{keyId}"]["post"].Responses["200"].Content["application/json"].Schema.Ref)

	require.Contains(t, spec.Components.Schemas["ProfileExportResponse"].Properties, "key")
	require.NotContains(t, spec.Components.Schemas["ProfileExportResponse"].Properties, "keyId")
	require.Contains(t, spec.Components.Schemas["ProfileExportV2Response"].Properties, "keyId")
	require.Contains(t, spec.Components.Schemas["ProfileExportV2Response"].Properties, "keyExpiresAt")
	require.NotContains(t, spec.Components.Schemas["ProfileExportV2Response"].Properties, "key")
	require.Contains(t, spec.Components.Schemas["ProfileExportKeyResponse"].Properties, "key")
}
