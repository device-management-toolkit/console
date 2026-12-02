package openapi

import (
	"net/http"
	"time"

	"github.com/go-fuego/fuego"

	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	dtov2 "github.com/device-management-toolkit/console/internal/entity/dto/v2"
)

func (f *FuegoAdapter) RegisterProfileRoutes() {
	fuego.Get(
		f.server, "/api/v1/admin/profiles", f.getProfiles,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("List Profiles"),
		fuego.OptionDescription("Retrieve all profiles with optional pagination"),
		fuego.OptionQueryInt("$top", "Number of records to return"),
		fuego.OptionQueryInt("$skip", "Number of records to skip"),
		fuego.OptionQueryBool("$count", "Include total count"),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v1/admin/profiles/{name}", f.getProfileByName,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Get Profile by Name"),
		fuego.OptionDescription("Retrieve a specific profile by name"),
		fuego.OptionPath("name", "Profile name"),
		protectedRouteOptions(),
	)

	fuego.Post(
		f.server, "/api/v1/admin/profiles", f.createProfile,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Create Profile"),
		fuego.OptionDescription("Create a new profile"),
		fuego.OptionDefaultStatusCode(http.StatusCreated),
		protectedRouteOptions(),
	)

	fuego.Patch(
		f.server, "/api/v1/admin/profiles", f.updateProfile,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Update Profile"),
		fuego.OptionDescription("Update an existing profile"),
		protectedRouteOptions(),
	)

	fuego.Delete(
		f.server, "/api/v1/admin/profiles/{name}", f.deleteProfile,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Delete Profile"),
		fuego.OptionDescription("Delete a profile by name"),
		fuego.OptionPath("name", "Profile name"),
		fuego.OptionDefaultStatusCode(http.StatusNoContent),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v1/admin/profiles/export/{name}", f.exportProfile,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Export Profile"),
		fuego.OptionDescription("Deprecated: use the v2 export endpoint, which withholds the decryption key for a separate one-time claim."),
		fuego.OptionDeprecated(),
		fuego.OptionPath("name", "Profile name"),
		fuego.OptionQuery("domainName", "Domain name for export"),
		protectedRouteOptions(),
	)

	fuego.Get(
		f.server, "/api/v2/admin/profiles/export/{name}", f.exportProfileV2,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Export Profile (key withheld)"),
		fuego.OptionDescription("Export an encrypted profile configuration. The decryption key is not returned; claim it once via the keyId before keyExpiresAt. Keys are held in memory on the exporting Console instance: in multi-instance deployments the claim must be routed to the same instance, and unclaimed keys are lost on restart (export again)."),
		fuego.OptionPath("name", "Profile name"),
		fuego.OptionQuery("domainName", "Domain name for export"),
		fuego.OptionAddResponse(http.StatusTooManyRequests, "Export rate limit exceeded; retry after the Retry-After interval", fuego.Response{Type: ErrorResponse{}}),
		fuego.OptionAddResponse(http.StatusServiceUnavailable, "Export key storage is full; retry later", fuego.Response{Type: ErrorResponse{}}),
		protectedRouteOptions(),
	)

	fuego.Post(
		f.server, "/api/v2/admin/profiles/export/keys/{keyId}", f.claimProfileExportKey,
		fuego.OptionTags("Profiles"),
		fuego.OptionSummary("Claim Profile Export Key"),
		fuego.OptionDescription("Return the decryption key for a v2 profile export. Single use; returns 404 once claimed, expired, or when routed to a different or restarted Console instance."),
		fuego.OptionPath("keyId", "Key ID from the v2 export response"),
		fuego.OptionDefaultStatusCode(http.StatusOK),
		protectedRouteOptions(),
	)
}

func (f *FuegoAdapter) getProfiles(_ fuego.ContextNoBody) (dto.ProfileCountResponse, error) {
	profiles := []dto.Profile{
		{
			ProfileName:                "example-profile",
			AMTPassword:                "Password123!",
			GenerateRandomPassword:     false,
			Activation:                 "ccmactivate",
			MEBXPassword:               "MEBXPass123!",
			GenerateRandomMEBxPassword: false,
			DHCPEnabled:                true,
			IPSyncEnabled:              true,
			LocalWiFiSyncEnabled:       true,
			TenantID:                   defaultTenantID,
			TLSMode:                    1,
			TLSSigningAuthority:        "SelfSigned",
			UserConsent:                "All",
			IDEREnabled:                true,
		},
	}

	return dto.ProfileCountResponse{
		Count: len(profiles),
		Data:  profiles,
	}, nil
}

func (f *FuegoAdapter) getProfileByName(_ fuego.ContextNoBody) (dto.Profile, error) {
	return dto.Profile{
		ProfileName:                "example-profile",
		AMTPassword:                "Password123!",
		GenerateRandomPassword:     false,
		Activation:                 "ccmactivate",
		MEBXPassword:               "MEBXPass123!",
		GenerateRandomMEBxPassword: false,
		DHCPEnabled:                true,
		IPSyncEnabled:              true,
		LocalWiFiSyncEnabled:       true,
		TenantID:                   defaultTenantID,
		TLSMode:                    1,
		TLSSigningAuthority:        "SelfSigned",
		UserConsent:                "All",
		IDEREnabled:                true,
	}, nil
}

func (f *FuegoAdapter) createProfile(c fuego.ContextWithBody[dto.Profile]) (dto.Profile, error) {
	body, err := c.Body()
	if err != nil {
		return dto.Profile{}, err
	}

	return body, nil
}

func (f *FuegoAdapter) updateProfile(c fuego.ContextWithBody[dto.Profile]) (dto.Profile, error) {
	body, err := c.Body()
	if err != nil {
		return dto.Profile{}, err
	}

	return body, nil
}

func (f *FuegoAdapter) deleteProfile(_ fuego.ContextNoBody) (NoContentResponse, error) {
	return NoContentResponse{}, nil
}

func (f *FuegoAdapter) exportProfile(_ fuego.ContextNoBody) (dto.ProfileExportResponse, error) {
	return dto.ProfileExportResponse{
		Filename: "example-profile.yaml",
		Content:  "# Example profile YAML content",
		Key:      "example-key",
	}, nil
}

func (f *FuegoAdapter) exportProfileV2(_ fuego.ContextNoBody) (dtov2.ProfileExportV2Response, error) {
	return dtov2.ProfileExportV2Response{
		Filename:     "example-profile.yaml",
		Content:      "# Example encrypted profile YAML content",
		KeyID:        "EXAMPLEKEYID234567ABCDEFGH",
		KeyExpiresAt: time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC),
	}, nil
}

func (f *FuegoAdapter) claimProfileExportKey(_ fuego.ContextNoBody) (dtov2.ProfileExportKeyResponse, error) {
	return dtov2.ProfileExportKeyResponse{Key: "example-key"}, nil
}
