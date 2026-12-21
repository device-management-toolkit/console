package profiles_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/config"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	local "github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/mocks"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/internal/usecase/profiles"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
	"github.com/device-management-toolkit/console/pkg/logger"
)

type test struct {
	name        string
	top         int
	skip        int
	tenantID    string
	profileName string
	input       entity.Profile
	mock        func(*mocks.MockProfilesRepository, *mocks.MockWiFiConfigsRepository, *mocks.MockProfileWiFiConfigsFeature)
	res         interface{}
	err         error
}

func profilesTest(t *testing.T, cryptors ...security.Cryptor) (*profiles.UseCase, *mocks.MockProfilesRepository, *mocks.MockWiFiConfigsRepository, *mocks.MockProfileWiFiConfigsFeature) {
	t.Helper()

	return newProfilesTest(t, false, cryptors...)
}

func newProfilesTest(t *testing.T, disableCIRA bool, cryptors ...security.Cryptor) (*profiles.UseCase, *mocks.MockProfilesRepository, *mocks.MockWiFiConfigsRepository, *mocks.MockProfileWiFiConfigsFeature) {
	t.Helper()

	mockCtl := gomock.NewController(t)
	defer mockCtl.Finish()

	repo := mocks.NewMockProfilesRepository(mockCtl)
	wificonfigs := mocks.NewMockWiFiConfigsRepository(mockCtl)
	profilewificonfigs := mocks.NewMockProfileWiFiConfigsFeature(mockCtl)
	ieeeMock := mocks.NewMockIEEE8021xConfigsFeature(mockCtl)
	domains := mocks.NewMockDomainsFeature(mockCtl)
	cira := mocks.NewMockCIRAConfigsRepository(mockCtl)

	var cryptor security.Cryptor = mocks.MockCrypto{}
	if len(cryptors) > 0 {
		cryptor = cryptors[0]
	}

	log := logger.New("error")
	useCase := profiles.New(repo, wificonfigs, profilewificonfigs, ieeeMock, log, domains, cira, cryptor, disableCIRA)

	return useCase, repo, wificonfigs, profilewificonfigs
}

type profilePatchCrypto struct {
	mocks.MockCrypto
}

func (profilePatchCrypto) Decrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}

	return "P@ssw0rd", nil
}

func (profilePatchCrypto) Encrypt(value string) (string, error) {
	return "encrypted:" + value, nil
}

func TestGetCount(t *testing.T) {
	t.Parallel()

	tests := []test{
		{
			name: "empty result",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().GetCount(context.Background(), "").Return(0, nil)
			},
			res: 0,
			err: nil,
		},
		{
			name: "result with error",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().GetCount(context.Background(), "").Return(0, profiles.ErrDatabase)
			},
			res: 0,
			err: profiles.ErrDatabase,
		},
	}

	for _, tc := range tests {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase, repo, wifiFeat, pwfFeat := profilesTest(t)

			tc.mock(repo, wifiFeat, pwfFeat)

			res, err := useCase.GetCount(context.Background(), "")

			require.Equal(t, tc.res, res)
			require.IsType(t, tc.err, err)
		})
	}
}

func TestGet(t *testing.T) {
	t.Parallel()

	ieeeProfileName := "test-8021x-profile-1"

	testProfiles := []entity.Profile{
		{
			ProfileName:            "test-profile-1",
			TenantID:               "tenant-id-456",
			IEEE8021xProfileName:   &ieeeProfileName,
			AuthenticationProtocol: &[]int{1}[0],
			WiredInterface:         &[]bool{true}[0],
		},
		{
			ProfileName: "test-profile-2",
			TenantID:    "tenant-id-456",
		},
	}

	testProfileDTOs := []dto.Profile{
		{
			ProfileName:          "test-profile-1",
			TenantID:             "tenant-id-456",
			Tags:                 []string{""},
			IEEE8021xProfileName: &ieeeProfileName,
			IEEE8021xProfile: &dto.IEEE8021xConfig{
				ProfileName:            ieeeProfileName,
				TenantID:               "tenant-id-456",
				WiredInterface:         true,
				AuthenticationProtocol: 1,
			},
		},
		{
			ProfileName: "test-profile-2",
			TenantID:    "tenant-id-456",
			Tags:        []string{""},
		},
	}

	tests := []test{
		{
			name:     "successful retrieval",
			top:      10,
			skip:     0,
			tenantID: "tenant-id-456",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, profileWifiRepo *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Get(context.Background(), 10, 0, "tenant-id-456").
					Return(testProfiles, nil)
				profileWifiRepo.EXPECT().
					GetByProfileName(context.Background(), "test-profile-1", "tenant-id-456").
					Return([]dto.ProfileWiFiConfigs{}, nil)
				profileWifiRepo.EXPECT().
					GetByProfileName(context.Background(), "test-profile-2", "tenant-id-456").
					Return([]dto.ProfileWiFiConfigs{}, nil)
			},
			res: testProfileDTOs,
			err: nil,
		},
		{
			name:     "database error",
			top:      5,
			skip:     0,
			tenantID: "tenant-id-456",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Get(context.Background(), 5, 0, "tenant-id-456").
					Return(nil, profiles.ErrDatabase)
			},
			res: []dto.Profile(nil),
			err: profiles.ErrDatabase,
		},
		{
			name:     "zero results",
			top:      10,
			skip:     20,
			tenantID: "tenant-id-456",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Get(context.Background(), 10, 20, "tenant-id-456").
					Return([]entity.Profile{}, nil)
			},
			res: []dto.Profile{},
			err: nil,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase, repo, wifiFeat, pwfFeat := profilesTest(t)

			tc.mock(repo, wifiFeat, pwfFeat)

			results, err := useCase.Get(context.Background(), tc.top, tc.skip, tc.tenantID)

			require.Equal(t, tc.res, results)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGetByName(t *testing.T) {
	t.Parallel()

	profile := &entity.Profile{
		ProfileName: "test-profile",
		TenantID:    "tenant-id-456",
		Version:     "1.0.0",
	}

	profileDTO := &dto.Profile{
		ProfileName: "test-profile",
		TenantID:    "tenant-id-456",
		Version:     "1.0.0",
		Tags:        []string{""},
	}

	tests := []test{
		{
			name: "successful retrieval",
			input: entity.Profile{
				ProfileName: "test-profile",
				TenantID:    "tenant-id-456",
			},
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, profilewificonfigfeat *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					GetByName(context.Background(), "test-profile", "tenant-id-456").
					Return(profile, nil)
				profilewificonfigfeat.EXPECT().
					GetByProfileName(context.Background(), "test-profile", "tenant-id-456").
					Return([]dto.ProfileWiFiConfigs{}, nil)
			},
			res: profileDTO,
			err: nil,
		},
		{
			name: "profile not found",
			input: entity.Profile{
				ProfileName: "unknown-profile",
				TenantID:    "tenant-id-456",
			},
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					GetByName(context.Background(), "unknown-profile", "tenant-id-456").
					Return(nil, nil)
			},
			res: (*dto.Profile)(nil),
			err: profiles.ErrNotFound,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase, repo, wifiFeat, pwfFeat := profilesTest(t)

			tc.mock(repo, wifiFeat, pwfFeat)

			res, err := useCase.GetByName(context.Background(), tc.input.ProfileName, tc.input.TenantID)

			require.Equal(t, tc.res, res)

			if tc.err != nil {
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDelete(t *testing.T) {
	t.Parallel()

	tests := []test{
		{
			name:        "successful deletion",
			profileName: "example-profile",
			tenantID:    "tenant-id-456",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, profilewificonfigfeat *mocks.MockProfileWiFiConfigsFeature) {
				profilewificonfigfeat.EXPECT().
					DeleteByProfileName(context.Background(), "example-profile", "tenant-id-456").
					Return(nil)
				repo.EXPECT().
					Delete(context.Background(), "example-profile", "tenant-id-456").
					Return(true, nil)
			},
			err: nil,
		},
		{
			name:        "deletion fails - profile not found",
			profileName: "nonexistent-profile",
			tenantID:    "tenant-id-456",
			mock: func(repo *mocks.MockProfilesRepository, _ *mocks.MockWiFiConfigsRepository, profilewificonfigfeat *mocks.MockProfileWiFiConfigsFeature) {
				profilewificonfigfeat.EXPECT().
					DeleteByProfileName(context.Background(), "nonexistent-profile", "tenant-id-456").
					Return(nil)
				repo.EXPECT().
					Delete(context.Background(), "nonexistent-profile", "tenant-id-456").
					Return(false, nil)
			},
			err: profiles.ErrNotFound,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase, repo, wifiFeat, pwfFeat := profilesTest(t)

			tc.mock(repo, wifiFeat, pwfFeat)

			err := useCase.Delete(context.Background(), tc.profileName, tc.tenantID)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()

	profile := &entity.Profile{
		ProfileName:  "example-profile",
		TenantID:     "tenant-id-456",
		Version:      "1.0.0",
		AMTPassword:  "encrypted",
		MEBXPassword: "encrypted",
	}

	profileDTO := &dto.Profile{
		ProfileName: "example-profile",
		TenantID:    "tenant-id-456",
		Version:     "1.0.0",
		Tags:        []string{""},
		WiFiConfigs: []dto.ProfileWiFiConfigs{
			{
				ProfileName:         "example-profile",
				WirelessProfileName: "wireless-profile-1",
			},
		},
	}

	tests := []test{
		{
			name: "successful update",
			mock: func(repo *mocks.MockProfilesRepository, wifiConfig *mocks.MockWiFiConfigsRepository, profilewificonfigfeat *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Update(context.Background(), profile).
					Return(true, nil)
				profilewificonfigfeat.EXPECT().
					DeleteByProfileName(context.Background(), profile.ProfileName, profile.TenantID).
					Return(nil)
				repo.EXPECT().
					GetByName(context.Background(), profile.ProfileName, profile.TenantID).
					Return(profile, nil)
				wifiConfig.EXPECT().
					CheckProfileExists(context.Background(), profileDTO.WiFiConfigs[0].WirelessProfileName, profileDTO.TenantID).
					Return(true, nil)
			},
			res: profileDTO,
			err: nil,
		},
		{
			name: "update fails - not found",
			mock: func(repo *mocks.MockProfilesRepository, wifiConfig *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Update(context.Background(), profile).
					Return(false, profiles.ErrNotFound)
				wifiConfig.EXPECT().
					CheckProfileExists(context.Background(), profileDTO.WiFiConfigs[0].WirelessProfileName, profileDTO.TenantID).
					Return(true, nil)
			},
			res: (*dto.Profile)(nil),
			err: profiles.ErrDatabase,
		},
		{
			name: "update fails - database error",
			mock: func(repo *mocks.MockProfilesRepository, wifiConfig *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Update(context.Background(), profile).
					Return(false, profiles.ErrDatabase)
				wifiConfig.EXPECT().
					CheckProfileExists(context.Background(), profileDTO.WiFiConfigs[0].WirelessProfileName, profileDTO.TenantID).
					Return(true, nil)
			},
			res: (*dto.Profile)(nil),
			err: profiles.ErrDatabase,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase, repo, wifiFeat, pwfFeat := profilesTest(t)

			tc.mock(repo, wifiFeat, pwfFeat)

			result, err := useCase.Update(context.Background(), profileDTO, nil)

			require.Equal(t, tc.res, result)
			require.IsType(t, err, tc.err)
		})
	}
}

func TestUpdateStoresWifiLinksUnderProfileTenant(t *testing.T) {
	t.Parallel()

	useCase, repo, wifiRepo, profileWifi := profilesTest(t)

	profile := &entity.Profile{
		ProfileName:  "example-profile",
		TenantID:     "tenant-id-456",
		Version:      "1.0.0",
		DHCPEnabled:  true,
		AMTPassword:  "encrypted",
		MEBXPassword: "encrypted",
	}

	profileDTO := &dto.Profile{
		ProfileName: "example-profile",
		TenantID:    "tenant-id-456",
		Version:     "1.0.0",
		Tags:        []string{""},
		DHCPEnabled: true,
		WiFiConfigs: []dto.ProfileWiFiConfigs{
			{WirelessProfileName: "wireless-profile-1", Priority: 1},
		},
	}

	stored := dto.ProfileWiFiConfigs{
		WirelessProfileName: "wireless-profile-1",
		ProfileName:         "example-profile",
		Priority:            1,
		TenantID:            "tenant-id-456",
	}

	wifiRepo.EXPECT().
		CheckProfileExists(context.Background(), "wireless-profile-1", "tenant-id-456").
		Return(true, nil)
	repo.EXPECT().
		Update(context.Background(), profile).
		Return(true, nil)
	profileWifi.EXPECT().
		DeleteByProfileName(context.Background(), "example-profile", "tenant-id-456").
		Return(nil)
	profileWifi.EXPECT().
		Insert(context.Background(), &stored).
		Return(nil)
	repo.EXPECT().
		GetByName(context.Background(), "example-profile", "tenant-id-456").
		Return(profile, nil)

	result, err := useCase.Update(context.Background(), profileDTO, nil)

	require.NoError(t, err)
	require.Equal(t, []dto.ProfileWiFiConfigs{stored}, result.WiFiConfigs)
}

func TestUpdatePartialPatchMergesWithExisting(t *testing.T) {
	t.Parallel()

	tenantID := "tenant-id-456"
	oldCira := "previous-cira"
	oldEntity := &entity.Profile{
		ProfileName:    "example-profile",
		TenantID:       tenantID,
		AMTPassword:    "old-encrypted-amt",
		MEBXPassword:   "old-encrypted-mebx",
		CIRAConfigName: &oldCira,
		Tags:           "alpha",
		Activation:     "acmactivate",
		DHCPEnabled:    true,
		KVMEnabled:     false,
	}

	payload := &dto.Profile{
		ProfileName: "example-profile",
		TenantID:    tenantID,
		KVMEnabled:  true,
	}

	fields := map[string]bool{
		"profilename": true,
		"kvmenabled":  true,
	}

	expected := &entity.Profile{
		ProfileName:    "example-profile",
		TenantID:       tenantID,
		Activation:     "acmactivate",
		AMTPassword:    "encrypted:P@ssw0rd",
		MEBXPassword:   "encrypted:P@ssw0rd",
		CIRAConfigName: &oldCira,
		Tags:           "alpha",
		DHCPEnabled:    true,
		KVMEnabled:     true,
	}

	wifiConfig := dto.ProfileWiFiConfigs{
		Priority:            1,
		ProfileName:         "example-profile",
		WirelessProfileName: "wireless-profile",
		TenantID:            tenantID,
	}
	useCase, repo, wifi, profilewifi := profilesTest(t, profilePatchCrypto{})

	repo.EXPECT().
		GetByName(context.Background(), "example-profile", tenantID).
		Return(oldEntity, nil)
	profilewifi.EXPECT().
		GetByProfileName(context.Background(), "example-profile", tenantID).
		Return([]dto.ProfileWiFiConfigs{wifiConfig}, nil)
	wifi.EXPECT().
		CheckProfileExists(context.Background(), "wireless-profile", tenantID).
		Return(true, nil)
	repo.EXPECT().
		Update(context.Background(), expected).
		Return(true, nil)
	profilewifi.EXPECT().
		DeleteByProfileName(context.Background(), "example-profile", tenantID).
		Return(nil)
	profilewifi.EXPECT().Insert(context.Background(), &wifiConfig).Return(nil)
	repo.EXPECT().
		GetByName(context.Background(), "example-profile", tenantID).
		Return(oldEntity, nil)

	_, err := useCase.Update(context.Background(), payload, fields)
	require.NoError(t, err)
}

func TestUpdatePartialPatchRejectsInvalidActivation(t *testing.T) {
	t.Parallel()

	useCase, repo, _, profileWiFi := profilesTest(t)
	repo.EXPECT().GetByName(context.Background(), "example-profile", "tenant-id").Return(&entity.Profile{
		ProfileName:            "example-profile",
		TenantID:               "tenant-id",
		Activation:             "ccmactivate",
		GenerateRandomPassword: true,
	}, nil)
	profileWiFi.EXPECT().GetByProfileName(context.Background(), "example-profile", "tenant-id").Return(nil, nil)

	_, err := useCase.Update(context.Background(), &dto.Profile{
		ProfileName: "example-profile",
		TenantID:    "tenant-id",
		Activation:  "activate",
	}, map[string]bool{"activation": true})

	require.Error(t, err)
}

func TestUpdatePartialPatchValidatesMergedProfile(t *testing.T) {
	t.Parallel()

	ciraName := "cira"
	ieeeName := "wired"
	authProtocol := 2
	wiredInterface := true
	tests := []struct {
		name   string
		stored func(*entity.Profile)
		wifi   []dto.ProfileWiFiConfigs
		patch  dto.Profile
		fields map[string]bool
		want   string
	}{
		{name: "weak AMT password", patch: dto.Profile{AMTPassword: "Intel123"}, fields: map[string]bool{"amtpassword": true}, want: "amtpasswordcomplexity"},
		{name: "weak MEBx password", patch: dto.Profile{MEBXPassword: "Intel123"}, fields: map[string]bool{"mebxpassword": true}, want: "amtpasswordcomplexity"},
		{name: "missing AMT password", stored: func(profile *entity.Profile) { profile.AMTPassword = "" }, patch: dto.Profile{KVMEnabled: true}, fields: map[string]bool{"kvmenabled": true}, want: "amtPassword is required"},
		{name: "missing MEBx password after ACM switch", patch: dto.Profile{Activation: "acmactivate"}, fields: map[string]bool{"activation": true}, want: "mebxPassword is required"},
		{name: "stored CIRA and TLS", stored: func(profile *entity.Profile) { profile.CIRAConfigName = &ciraName }, patch: dto.Profile{TLSMode: 1}, fields: map[string]bool{"tlsmode": true}, want: "ciraortls"},
		{name: "TLS above maximum", patch: dto.Profile{TLSMode: 5}, fields: map[string]bool{"tlsmode": true}, want: "max"},
		{name: "negative TLS", patch: dto.Profile{TLSMode: -1}, fields: map[string]bool{"tlsmode": true}, want: "min"},
		{name: "populated 802.1x is not PATCH input", stored: func(profile *entity.Profile) {
			profile.IEEE8021xProfileName = &ieeeName
			profile.AuthenticationProtocol = &authProtocol
			profile.WiredInterface = &wiredInterface
		}, patch: dto.Profile{Activation: "invalid"}, fields: map[string]bool{"activation": true}, want: "oneof"},
		{name: "DHCP disabled with stored WiFi", wifi: []dto.ProfileWiFiConfigs{{Priority: 1, WirelessProfileName: "office"}}, patch: dto.Profile{DHCPEnabled: false}, fields: map[string]bool{"dhcpenabled": true}, want: "wifidhcp"},
		{name: "WiFi added with DHCP disabled", stored: func(profile *entity.Profile) { profile.DHCPEnabled = false }, patch: dto.Profile{WiFiConfigs: []dto.ProfileWiFiConfigs{{Priority: 1, WirelessProfileName: "office"}}}, fields: map[string]bool{"wificonfigs": true}, want: "wifidhcp"},
		{name: "WiFi priority too low", patch: dto.Profile{WiFiConfigs: []dto.ProfileWiFiConfigs{{Priority: 0, WirelessProfileName: "office"}}}, fields: map[string]bool{"wificonfigs": true}, want: "min"},
		{name: "WiFi priority too high", patch: dto.Profile{WiFiConfigs: []dto.ProfileWiFiConfigs{{Priority: 256, WirelessProfileName: "office"}}}, fields: map[string]bool{"wificonfigs": true}, want: "max"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stored := &entity.Profile{
				ProfileName: "example-profile",
				TenantID:    "tenant-id",
				AMTPassword: "stored-password",
				Activation:  "ccmactivate",
				DHCPEnabled: true,
			}
			if tc.stored != nil {
				tc.stored(stored)
			}

			tc.patch.ProfileName = stored.ProfileName
			tc.patch.TenantID = stored.TenantID

			useCase, repo, _, profileWiFi := profilesTest(t, profilePatchCrypto{})
			repo.EXPECT().GetByName(context.Background(), stored.ProfileName, stored.TenantID).Return(stored, nil)
			profileWiFi.EXPECT().GetByProfileName(context.Background(), stored.ProfileName, stored.TenantID).Return(tc.wifi, nil)

			_, err := useCase.Update(context.Background(), &tc.patch, tc.fields)

			var invalid dto.NotValidError
			require.ErrorAs(t, err, &invalid)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestUpdateRejectsUnknownIEEE8021xProfile(t *testing.T) {
	t.Parallel()

	tenantID := "tenant-id-456"
	ieeeName := "missing-8021x-profile"

	payload := &dto.Profile{
		ProfileName:          "example-profile",
		TenantID:             tenantID,
		Version:              "1.0.0",
		Tags:                 []string{""},
		IEEE8021xProfileName: &ieeeName,
	}

	mockCtl := gomock.NewController(t)
	defer mockCtl.Finish()

	repo := mocks.NewMockProfilesRepository(mockCtl)
	wifiConfig := mocks.NewMockWiFiConfigsRepository(mockCtl)
	profileWifi := mocks.NewMockProfileWiFiConfigsFeature(mockCtl)
	ieeeMock := mocks.NewMockIEEE8021xConfigsFeature(mockCtl)
	domainsMock := mocks.NewMockDomainsFeature(mockCtl)
	ciraMock := mocks.NewMockCIRAConfigsRepository(mockCtl)
	useCase := profiles.New(repo, wifiConfig, profileWifi, ieeeMock, logger.New("error"), domainsMock, ciraMock, mocks.MockCrypto{}, false)

	ieeeMock.EXPECT().
		GetByName(context.Background(), ieeeName, tenantID).
		Return(nil, repoerrors.NotFoundError{Console: consoleerrors.CreateConsoleError("ieee not found")})

	_, err := useCase.Update(context.Background(), payload, nil)
	require.Error(t, err)
	require.IsType(t, dto.NotValidError{}, err)
}

func TestInsert(t *testing.T) {
	t.Parallel()

	profile := &entity.Profile{
		ProfileName:            "new-profile",
		TenantID:               "tenant-id-789",
		Version:                "1.0.0",
		Tags:                   "",
		DHCPEnabled:            true,
		AMTPassword:            "encrypted",
		MEBXPassword:           "encrypted",
		GenerateRandomPassword: true,
		Activation:             dto.ActivationCCM,
	}

	profileDTO := &dto.Profile{
		ProfileName:            "new-profile",
		TenantID:               "tenant-id-789",
		Version:                "1.0.0",
		Tags:                   []string{""},
		DHCPEnabled:            true,
		GenerateRandomPassword: true,
		Activation:             dto.ActivationCCM,
		WiFiConfigs: []dto.ProfileWiFiConfigs{
			{
				ProfileName:         "new-profile",
				WirelessProfileName: "wireless-profile-1",
			},
		},
	}

	// The stored and returned links carry the profile's tenant.
	storedProfileDTO := *profileDTO
	storedProfileDTO.WiFiConfigs = []dto.ProfileWiFiConfigs{
		{
			ProfileName:         "new-profile",
			WirelessProfileName: "wireless-profile-1",
			TenantID:            "tenant-id-789",
		},
	}

	tests := []test{
		{
			name: "successful insertion",
			mock: func(repo *mocks.MockProfilesRepository, wifiRepo *mocks.MockWiFiConfigsRepository, profilewificonfigfeat *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Insert(context.Background(), profile).
					Return("unique-profile-id", nil)
				profilewificonfigfeat.EXPECT().
					Insert(context.Background(), &storedProfileDTO.WiFiConfigs[0]).
					Return(nil)
				repo.EXPECT().
					GetByName(context.Background(), profile.ProfileName, profile.TenantID).
					Return(profile, nil)
				wifiRepo.EXPECT().
					CheckProfileExists(context.Background(), profileDTO.WiFiConfigs[0].WirelessProfileName, profileDTO.TenantID).
					Return(true, nil)
			},
			res: &storedProfileDTO,
			err: nil,
		},
		{
			name: "insertion fails - database error",
			mock: func(repo *mocks.MockProfilesRepository, wifiRepo *mocks.MockWiFiConfigsRepository, _ *mocks.MockProfileWiFiConfigsFeature) {
				repo.EXPECT().
					Insert(context.Background(), profile).
					Return("", profiles.ErrDatabase)
				wifiRepo.EXPECT().
					CheckProfileExists(context.Background(), profileDTO.WiFiConfigs[0].WirelessProfileName, profileDTO.TenantID).
					Return(true, nil)
			},
			res: (*dto.Profile)(nil),
			err: profiles.ErrDatabase,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase, repo, wifiFeat, pwfFeat := profilesTest(t)

			tc.mock(repo, wifiFeat, pwfFeat)

			id, err := useCase.Insert(context.Background(), profileDTO)

			require.Equal(t, tc.res, id)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestInsertValidationFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   dto.Profile
		wantErr error
	}{
		{
			name:    "ccm activation, no amtPassword and not generated",
			input:   dto.Profile{ProfileName: "p", Activation: dto.ActivationCCM},
			wantErr: profiles.ErrAMTPasswordRequired,
		},
		{
			name:    "acm activation, no mebxPassword and not generated",
			input:   dto.Profile{ProfileName: "p", Activation: dto.ActivationACM, AMTPassword: "P@ssw0rd"},
			wantErr: profiles.ErrMEBXPasswordRequired,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			useCase, _, _, _ := profilesTest(t)

			result, err := useCase.Insert(context.Background(), &tc.input)

			require.Nil(t, result)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestHandleIEEE8021xSettings(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tenantID := "tenant-id-4"
	ieeeProfileName := "test-8021x-profile"

	tests := []struct {
		name     string
		data     *entity.Profile
		mock     func(ieeeMock *mocks.MockIEEE8021xConfigsFeature)
		expected *config.IEEE8021x
		err      error
	}{
		{
			name: "with IEEE 802.1x profile",
			data: &entity.Profile{
				IEEE8021xProfileName: &ieeeProfileName,
			},
			mock: func(ieeeMock *mocks.MockIEEE8021xConfigsFeature) {
				ieeeMock.EXPECT().
					GetByName(ctx, ieeeProfileName, tenantID).
					Return(&dto.IEEE8021xConfig{
						AuthenticationProtocol: 0,
						PXETimeout:             func(i int) *int { return &i }(30),
					}, nil)
			},
			expected: &config.IEEE8021x{
				AuthenticationProtocol: 0,
				PXETimeout:             30,
			},
			err: nil,
		},
		{
			name:     "no IEEE 802.1x profile",
			data:     &entity.Profile{},
			mock:     func(_ *mocks.MockIEEE8021xConfigsFeature) {},
			expected: nil,
			err:      nil,
		},
		{
			name: "error retrieving IEEE 802.1x profile",
			data: &entity.Profile{
				IEEE8021xProfileName: &ieeeProfileName,
			},
			mock: func(ieeeMock *mocks.MockIEEE8021xConfigsFeature) {
				ieeeMock.EXPECT().
					GetByName(ctx, ieeeProfileName, tenantID).
					Return(nil, profiles.ErrDatabase)
			},
			expected: nil,
			err:      profiles.ErrDatabase,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ieeeMock := mocks.NewMockIEEE8021xConfigsFeature(gomock.NewController(t))
			configuration := &config.Configuration{}

			tc.mock(ieeeMock)

			useCase := profiles.New(nil, nil, nil, ieeeMock, nil, nil, nil, nil, false)

			err := useCase.HandleIEEE8021xSettings(ctx, tc.data, configuration, tenantID)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expected, configuration.Configuration.Network.Wired.IEEE8021x)
			}
		})
	}
}

func TestGetProfileData(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tenantID := "tenant-id-5"

	tests := []struct {
		name        string
		profileName string
		mock        func(repoMock *mocks.MockProfilesRepository)
		expected    *entity.Profile
		err         error
	}{
		{
			name:        "successful retrieval",
			profileName: "test-profile",
			mock: func(repoMock *mocks.MockProfilesRepository) {
				repoMock.EXPECT().
					GetByName(ctx, "test-profile", tenantID).
					Return(&entity.Profile{
						ProfileName: "test-profile",
					}, nil)
			},
			expected: &entity.Profile{
				ProfileName: "test-profile",
			},
			err: nil,
		},
		{
			name:        "profile not found",
			profileName: "unknown-profile",
			mock: func(repoMock *mocks.MockProfilesRepository) {
				repoMock.EXPECT().
					GetByName(ctx, "unknown-profile", tenantID).
					Return(nil, profiles.ErrNotFound)
			},
			expected: nil,
			err:      profiles.ErrNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repoMock := mocks.NewMockProfilesRepository(gomock.NewController(t))

			tc.mock(repoMock)

			useCase := profiles.New(repoMock, nil, nil, nil, nil, nil, nil, nil, false)

			data, err := useCase.GetProfileData(ctx, tc.profileName, tenantID)

			require.Equal(t, tc.expected, data)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGetDomainInformation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tenantID := "tenant-id-6"

	tests := []struct {
		name       string
		activation string
		domainName string
		mock       func(domainsMock *mocks.MockDomainsFeature)
		expected   *entity.Domain
		err        error
	}{
		{
			name:       "successful retrieval for acmactivate",
			activation: "acmactivate",
			domainName: "vpro",
			mock: func(domainsMock *mocks.MockDomainsFeature) {
				domainsMock.EXPECT().
					GetByNameWithCert(ctx, "vpro", tenantID).
					Return(&entity.Domain{
						ProvisioningCertPassword: "encryptedCert",
					}, nil)
			},
			expected: &entity.Domain{
				ProvisioningCertPassword: "decrypted",
			},
			err: nil,
		},
		{
			name:       "no domains found",
			activation: "acmactivate",
			domainName: "domainName",
			mock: func(domainsMock *mocks.MockDomainsFeature) {
				domainsMock.EXPECT().
					GetByNameWithCert(ctx, "domainName", tenantID).
					Return((*entity.Domain)(nil), nil)
			},
			expected: nil,
			err:      profiles.ErrNotFound.WrapWithMessage("Export", "uc.domains.Get", "No domains found"),
		},
		{
			name:       "on error",
			activation: "acmactivate",
			domainName: "badRequest",
			mock: func(domainsMock *mocks.MockDomainsFeature) {
				domainsMock.EXPECT().
					GetByNameWithCert(ctx, "badRequest", tenantID).
					Return(nil, profiles.ErrNotFound)
			},
			expected: nil,
			err:      profiles.ErrNotFound.WrapWithMessage("Export", "uc.domains.Get", "No domains found"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			domainsMock := mocks.NewMockDomainsFeature(gomock.NewController(t))
			cryptoMock := &mocks.MockCrypto{}

			tc.mock(domainsMock)

			useCase := profiles.New(nil, nil, nil, nil, nil, domainsMock, nil, cryptoMock, false)

			domain, err := useCase.GetDomainInformation(ctx, tc.activation, tc.domainName, tenantID)

			require.Equal(t, tc.expected, domain)

			if tc.err != nil || domain == nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDecryptPasswords(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		data     *entity.Profile
		expected *entity.Profile
		err      error
	}{
		{
			name: "successful decryption",
			data: &entity.Profile{
				AMTPassword:  "encryptedAMT",
				MEBXPassword: "encryptedMEBX",
			},
			expected: &entity.Profile{
				AMTPassword:  "decrypted",
				MEBXPassword: "decrypted",
			},
			err: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cryptoMock := &mocks.MockCrypto{}

			useCase := profiles.New(nil, nil, nil, nil, nil, nil, nil, cryptoMock, false)

			err := useCase.DecryptPasswords(tc.data)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expected.AMTPassword, tc.data.AMTPassword)
				require.Equal(t, tc.expected.MEBXPassword, tc.data.MEBXPassword)
			}
		})
	}
}

func TestBuildWirelessProfiles(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tenantID := "tenant-id-457"

	wifiConfigs := []dto.ProfileWiFiConfigs{
		{
			WirelessProfileName: "wifi-profile-1",
			Priority:            1,
		},
	}

	tests := []struct {
		name     string
		mock     func(wifiMock *mocks.MockWiFiConfigsRepository)
		expected []config.WirelessProfile
		err      error
	}{
		{
			name: "successful profile build",
			mock: func(wifiMock *mocks.MockWiFiConfigsRepository) {
				wifiMock.EXPECT().
					GetByName(ctx, "wifi-profile-1", tenantID).
					Return(&entity.WirelessConfig{
						ProfileName:          "wifi-profile-1",
						SSID:                 "wifi-ssid",
						AuthenticationMethod: 4,
						EncryptionMethod:     4,
						PSKPassphrase:        "encryptedPassphrase",
					}, nil)
			},
			expected: []config.WirelessProfile{
				{
					ProfileName:          "wifi-profile-1",
					SSID:                 "wifi-ssid",
					Priority:             1,
					Password:             "decrypted",
					AuthenticationMethod: "WPAPSK",
					EncryptionMethod:     "CCMP",
				},
			},
			err: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wifiMock := mocks.NewMockWiFiConfigsRepository(gomock.NewController(t))
			ieeeMock := mocks.NewMockIEEE8021xConfigsFeature(gomock.NewController(t))
			cryptoMock := &mocks.MockCrypto{}

			tc.mock(wifiMock)

			useCase := profiles.New(nil, wifiMock, nil, ieeeMock, nil, nil, nil, cryptoMock, false)

			wifiProfiles, err := useCase.BuildWirelessProfiles(ctx, wifiConfigs, tenantID)

			require.Equal(t, tc.expected, wifiProfiles)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestBuildConfigurationObject(t *testing.T) {
	t.Parallel()

	originalConfig := local.ConsoleConfig

	t.Cleanup(func() {
		local.ConsoleConfig = originalConfig
	})

	local.ConsoleConfig = &local.Config{
		EA: local.EA{
			URL:      "http://test.com:8080",
			Username: "username",
			Password: "password",
		},
	}

	tests := []struct {
		name     string
		profile  *entity.Profile
		domain   *entity.Domain
		wifi     []config.WirelessProfile
		cira     *entity.CIRAConfig
		expected config.Configuration
	}{
		{
			name: "successful configuration build",
			profile: &entity.Profile{
				ProfileName:   "test-profile",
				Tags:          "tag1,tag2,tag3",
				DHCPEnabled:   true,
				IPSyncEnabled: true,
				Activation:    "acmactivate",
				AMTPassword:   "testAMTPassword",
				MEBXPassword:  "testMEBXPassword",
				TLSMode:       2,
				KVMEnabled:    true,
				SOLEnabled:    true,
				IDEREnabled:   true,
				UserConsent:   "None",
			},
			domain: &entity.Domain{
				ProvisioningCert:         "testCert",
				ProvisioningCertPassword: "testCertPwd",
			},
			wifi: []config.WirelessProfile{
				{
					SSID:     "wifi-ssid",
					Priority: 1,
				},
			},
			expected: config.Configuration{
				Name: "test-profile",
				Tags: []string{"tag1", "tag2", "tag3"},
				Configuration: config.RemoteManagement{
					GeneralSettings: config.GeneralSettings{
						SharedFQDN:              false,
						NetworkInterfaceEnabled: 0,
						PingResponseEnabled:     false,
					},
					Network: config.Network{
						Wired: config.Wired{
							DHCPEnabled:    true,
							IPSyncEnabled:  true,
							SharedStaticIP: false,
						},
						Wireless: config.Wireless{
							Profiles: []config.WirelessProfile{
								{
									SSID:     "wifi-ssid",
									Priority: 1,
								},
							},
						},
					},
					Redirection: config.Redirection{
						Enabled: true,
						Services: config.Services{
							KVM:  true,
							SOL:  true,
							IDER: true,
						},
						UserConsent: "None",
					},
					TLS: config.TLS{
						MutualAuthentication: false,
						Enabled:              true,
						AllowNonTLS:          true,
					},
					EnterpriseAssistant: config.EnterpriseAssistant{
						URL:      "http://test.com:8080",
						Username: "username",
						Password: "password",
					},
					AMTSpecific: config.AMTSpecific{
						ControlMode:         "acmactivate",
						AdminPassword:       "testAMTPassword",
						MEBXPassword:        "testMEBXPassword",
						ProvisioningCert:    "testCert",
						ProvisioningCertPwd: "testCertPwd",
						CIRA: config.CIRA{
							EnvironmentDetection: []string{},
						},
					},
				},
			},
		},
		{
			name: "static IP mode sets SharedStaticIP to true",
			profile: &entity.Profile{
				ProfileName:   "test-profile-static",
				Tags:          "static",
				DHCPEnabled:   false,
				IPSyncEnabled: true,
				Activation:    "acmactivate",
				AMTPassword:   "testAMTPassword",
				MEBXPassword:  "testMEBXPassword",
				TLSMode:       0,
				KVMEnabled:    true,
				SOLEnabled:    false,
				IDEREnabled:   false,
				UserConsent:   "All",
			},
			domain: &entity.Domain{
				ProvisioningCert:         "testCert",
				ProvisioningCertPassword: "testCertPwd",
			},
			wifi: []config.WirelessProfile{},
			expected: config.Configuration{
				Name: "test-profile-static",
				Tags: []string{"static"},
				Configuration: config.RemoteManagement{
					GeneralSettings: config.GeneralSettings{
						SharedFQDN:              false,
						NetworkInterfaceEnabled: 0,
						PingResponseEnabled:     false,
					},
					Network: config.Network{
						Wired: config.Wired{
							DHCPEnabled:    false,
							IPSyncEnabled:  true,
							SharedStaticIP: true,
						},
						Wireless: config.Wireless{
							Profiles: []config.WirelessProfile{},
						},
					},
					Redirection: config.Redirection{
						Enabled: true,
						Services: config.Services{
							KVM:  true,
							SOL:  false,
							IDER: false,
						},
						UserConsent: "All",
					},
					TLS: config.TLS{
						MutualAuthentication: false,
						Enabled:              false,
						AllowNonTLS:          false,
					},
					EnterpriseAssistant: config.EnterpriseAssistant{
						URL:      "http://test.com:8080",
						Username: "username",
						Password: "password",
					},
					AMTSpecific: config.AMTSpecific{
						ControlMode:         "acmactivate",
						AdminPassword:       "testAMTPassword",
						MEBXPassword:        "testMEBXPassword",
						ProvisioningCert:    "testCert",
						ProvisioningCertPwd: "testCertPwd",
						CIRA: config.CIRA{
							EnvironmentDetection: []string{},
						},
					},
				},
			},
		},
	}

	ciraTests := []struct {
		name                   string
		generateRandomPassword bool
	}{
		{"cira config with generate random password true", true},
		{"cira config with generate random password false", false},
	}

	for _, ct := range ciraTests {
		ct := ct
		tests = append(tests, struct {
			name     string
			profile  *entity.Profile
			domain   *entity.Domain
			wifi     []config.WirelessProfile
			cira     *entity.CIRAConfig
			expected config.Configuration
		}{
			name: ct.name,
			profile: &entity.Profile{
				ProfileName:   "test-profile-cira",
				Tags:          "cira",
				DHCPEnabled:   true,
				IPSyncEnabled: true,
				Activation:    "acmactivate",
				AMTPassword:   "amtpw",
				MEBXPassword:  "mebxpw",
				TLSMode:       0,
				UserConsent:   "None",
			},
			domain: &entity.Domain{},
			wifi:   []config.WirelessProfile{},
			cira: &entity.CIRAConfig{
				Username:               "mpsuser",
				Password:               "mpspw",
				MPSAddress:             "mps.example.com",
				MPSRootCertificate:     "mpscert",
				GenerateRandomPassword: ct.generateRandomPassword,
			},
			expected: config.Configuration{
				Name: "test-profile-cira",
				Tags: []string{"cira"},
				Configuration: config.RemoteManagement{
					GeneralSettings: config.GeneralSettings{},
					Network: config.Network{
						Wired: config.Wired{
							DHCPEnabled:   true,
							IPSyncEnabled: true,
						},
						Wireless: config.Wireless{
							Profiles: []config.WirelessProfile{},
						},
					},
					Redirection: config.Redirection{
						UserConsent: "None",
					},
					TLS: config.TLS{},
					EnterpriseAssistant: config.EnterpriseAssistant{
						URL:      "http://test.com:8080",
						Username: "username",
						Password: "password",
					},
					AMTSpecific: config.AMTSpecific{
						ControlMode:   "acmactivate",
						AdminPassword: "amtpw",
						MEBXPassword:  "mebxpw",
						CIRA: config.CIRA{
							MPSUsername:            "mpsuser",
							MPSPassword:            "mpspw",
							MPSAddress:             "mps.example.com",
							MPSCert:                "mpscert",
							EnvironmentDetection:   []string{},
							GenerateRandomPassword: ct.generateRandomPassword,
						},
					},
				},
			},
		})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			useCase := profiles.New(nil, nil, nil, nil, nil, nil, nil, nil, false)

			result := useCase.BuildConfigurationObject(tc.profile.ProfileName, tc.profile, tc.domain, tc.wifi, tc.cira)

			require.Equal(t, tc.expected, result)
		})
	}
}

func TestGetWiFiConfigurations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	profileName := "test-profile"
	tenantID := "tenant-id-456"

	tests := []struct {
		name     string
		mock     func(profileWiFiMock *mocks.MockProfileWiFiConfigsFeature)
		expected []dto.ProfileWiFiConfigs
		err      error
	}{
		{
			name: "successful retrieval",
			mock: func(profileWiFiMock *mocks.MockProfileWiFiConfigsFeature) {
				profileWiFiMock.EXPECT().
					GetByProfileName(ctx, profileName, tenantID).
					Return([]dto.ProfileWiFiConfigs{
						{
							WirelessProfileName: "wifi-profile-1",
						},
					}, nil)
			},
			expected: []dto.ProfileWiFiConfigs{
				{
					WirelessProfileName: "wifi-profile-1",
				},
			},
			err: nil,
		},
		{
			name: "error during retrieval",
			mock: func(profileWiFiMock *mocks.MockProfileWiFiConfigsFeature) {
				profileWiFiMock.EXPECT().
					GetByProfileName(ctx, profileName, tenantID).
					Return(nil, profiles.ErrDatabase)
			},
			expected: nil,
			err:      profiles.ErrDatabase,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			profileWiFiMock := mocks.NewMockProfileWiFiConfigsFeature(gomock.NewController(t))

			tc.mock(profileWiFiMock)

			useCase := profiles.New(nil, nil, profileWiFiMock, nil, nil, nil, nil, nil, false)

			wifiConfigs, err := useCase.GetWiFiConfigurations(ctx, profileName, tenantID)

			require.Equal(t, tc.expected, wifiConfigs)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestSerializeAndEncryptYAML(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		configuration         config.Configuration
		expectedEncryptedData string
		expectedEncryptionKey string
		err                   error
	}{
		{
			name: "successful serialization and encryption",
			configuration: config.Configuration{
				Name: "test-config",
				Configuration: config.RemoteManagement{
					GeneralSettings: config.GeneralSettings{
						SharedFQDN: true,
					},
				},
			},
			expectedEncryptedData: "encrypted",
			expectedEncryptionKey: "key",
			err:                   nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cryptoMock := &mocks.MockCrypto{}

			useCase := profiles.New(nil, nil, nil, nil, nil, nil, nil, cryptoMock, false)

			encryptedData, encryptionKey, err := useCase.SerializeAndEncryptYAML(tc.configuration)

			require.Equal(t, tc.expectedEncryptedData, encryptedData)
			require.Equal(t, tc.expectedEncryptionKey, encryptionKey)

			if tc.err != nil {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestInsertRejectsCIRAProfileWhenCIRADisabled(t *testing.T) {
	t.Parallel()

	ciraName := "ciraconfig1"
	useCase := profiles.New(nil, nil, nil, nil, nil, nil, nil, nil, true)

	_, err := useCase.Insert(context.Background(), &dto.Profile{
		ProfileName:                "p1",
		GenerateRandomPassword:     true,
		GenerateRandomMEBxPassword: true,
		CIRAConfigName:             &ciraName,
	})

	require.ErrorIs(t, err, profiles.ErrCIRADisabled)
}

func TestUpdateRejectsCIRAProfileWhenCIRADisabled(t *testing.T) {
	t.Parallel()

	ciraName := "ciraconfig1"
	useCase := profiles.New(nil, nil, nil, nil, nil, nil, nil, nil, true)

	_, err := useCase.Update(context.Background(), &dto.Profile{
		ProfileName:    "p1",
		CIRAConfigName: &ciraName,
	}, nil)

	require.ErrorIs(t, err, profiles.ErrCIRADisabled)
}

func TestExportRejectsCIRAProfileWhenCIRADisabled(t *testing.T) {
	t.Parallel()

	ciraName := "ciraconfig1"
	useCase, repo, _, _ := newProfilesTest(t, true)

	repo.EXPECT().
		GetByName(context.Background(), "p1", "tenant-id-456").
		Return(&entity.Profile{ProfileName: "p1", TenantID: "tenant-id-456", CIRAConfigName: &ciraName}, nil)

	_, _, err := useCase.Export(context.Background(), "p1", "", "tenant-id-456")

	require.ErrorIs(t, err, profiles.ErrCIRADisabled)
}

// A profile that does not use CIRA must still work when CIRA is disabled.
func TestUpdateAllowsNonCIRAProfileWhenCIRADisabled(t *testing.T) {
	t.Parallel()

	profile := &entity.Profile{
		ProfileName:  "example-profile",
		TenantID:     "tenant-id-456",
		Version:      "1.0.0",
		AMTPassword:  "encrypted",
		MEBXPassword: "encrypted",
	}

	profileDTO := &dto.Profile{
		ProfileName: "example-profile",
		TenantID:    "tenant-id-456",
		Version:     "1.0.0",
		Tags:        []string{""},
		WiFiConfigs: []dto.ProfileWiFiConfigs{
			{
				ProfileName:         "example-profile",
				WirelessProfileName: "wireless-profile-1",
			},
		},
	}

	useCase, repo, wifiFeat, pwfFeat := newProfilesTest(t, true)

	repo.EXPECT().Update(context.Background(), profile).Return(true, nil)
	pwfFeat.EXPECT().DeleteByProfileName(context.Background(), profile.ProfileName, profile.TenantID).Return(nil)
	repo.EXPECT().GetByName(context.Background(), profile.ProfileName, profile.TenantID).Return(profile, nil)
	wifiFeat.EXPECT().
		CheckProfileExists(context.Background(), profileDTO.WiFiConfigs[0].WirelessProfileName, profileDTO.TenantID).
		Return(true, nil)

	result, err := useCase.Update(context.Background(), profileDTO, nil)

	require.NoError(t, err)
	require.Equal(t, profileDTO, result)
}
