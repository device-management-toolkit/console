package packaging

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/pkg/logger"
)

func TestMintToken(t *testing.T) {
	t.Parallel()

	const key = "test-key"

	tokenString, err := mintToken(key, "", defaultTokenTTL)
	if err != nil {
		t.Fatal(err)
	}

	if tokenString == "" {
		t.Fatal("expected a non-empty token")
	}

	claims := &jwt.RegisteredClaims{}

	parsed, err := jwt.ParseWithClaims(tokenString, claims, func(tok *jwt.Token) (interface{}, error) {
		if _, ok := tok.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}

		return []byte(key), nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if !parsed.Valid {
		t.Fatal("expected a valid token")
	}

	if claims.ExpiresAt == nil || !claims.ExpiresAt.After(time.Now()) {
		t.Fatal("expected an expiry in the future")
	}
}

func TestResolveTokenTTL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		requested string
		maxTTL    time.Duration
		want      time.Duration
		wantErr   error
	}{
		{"empty falls back to the default", "", 24 * time.Hour, defaultTokenTTL, nil},
		{"honors a requested lifetime", "15m", 24 * time.Hour, 15 * time.Minute, nil},
		{"honors a lifetime equal to the cap", "24h", 24 * time.Hour, 24 * time.Hour, nil},
		{"zero cap falls back to the default cap", "24h", 0, 24 * time.Hour, nil},
		{"rejects a lifetime above the cap", "24h", time.Hour, 0, ErrTokenTTLTooLong},
		{"rejects an unparseable lifetime", "fortnight", 24 * time.Hour, 0, ErrTokenTTLInvalid},
		{"rejects a non-positive lifetime", "0s", 24 * time.Hour, 0, ErrTokenTTLInvalid},
	}

	for _, tt := range tests {
		tt := tt

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := resolveTokenTTL(tt.requested, tt.maxTTL)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}

			if got != tt.want {
				t.Errorf("ttl = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMintTokenUsesRequestedTTL(t *testing.T) {
	t.Parallel()

	const key = "test-key"

	tokenString, err := mintToken(key, "", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	claims := &jwt.RegisteredClaims{}

	if _, err := jwt.ParseWithClaims(tokenString, claims, func(_ *jwt.Token) (interface{}, error) {
		return []byte(key), nil
	}); err != nil {
		t.Fatal(err)
	}

	got := time.Until(claims.ExpiresAt.Time)
	if got < 14*time.Minute || got > 15*time.Minute+time.Minute {
		t.Errorf("expiry in %v, want roughly 15m", got)
	}
}

type stubTagger struct {
	tag string
	err error
}

func (s stubTagger) Tag() (string, error) { return s.tag, s.err }

var errTagUnavailable = errors.New("keyring locked")

func claimsOf(t *testing.T, tokenString string) jwt.MapClaims {
	t.Helper()

	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(tokenString, claims); err != nil {
		t.Fatalf("parse token: %v", err)
	}

	return claims
}

func TestMintTokenCarriesCredentialTag(t *testing.T) {
	t.Parallel()

	tagged, err := mintToken("key", "tag", time.Minute)
	if err != nil {
		t.Fatalf("mintToken: %v", err)
	}

	if got := claimsOf(t, tagged)["cred"]; got != "tag" {
		t.Errorf("cred = %v, want tag", got)
	}

	plain, err := mintToken("key", "", time.Minute)
	if err != nil {
		t.Fatalf("mintToken: %v", err)
	}

	if _, ok := claimsOf(t, plain)["cred"]; ok {
		t.Error("non-keyring tokens must keep their original claims")
	}
}

func TestServiceBindsPackageTokensToCredentialTag(t *testing.T) {
	t.Parallel()

	req := dto.PackageRequest{Auth: dto.PackageAuth{Mode: "token"}}
	cfg := &config.Config{Auth: config.Auth{JWTKey: "key"}}

	in, err := New(cfg, logger.New("error")).WithCredentialTags(stubTagger{tag: "keyring-tag"}).
		buildConfigInputs(req, "tenant")
	if err != nil {
		t.Fatalf("buildConfigInputs: %v", err)
	}

	if got := claimsOf(t, in.AuthToken)["cred"]; got != "keyring-tag" {
		t.Errorf("cred = %v, want keyring-tag", got)
	}

	_, err = New(cfg, logger.New("error")).WithCredentialTags(stubTagger{err: errTagUnavailable}).
		buildConfigInputs(req, "tenant")
	if !errors.Is(err, errTagUnavailable) {
		t.Errorf("err = %v, want %v", err, errTagUnavailable)
	}
}
