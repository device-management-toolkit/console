package v2

import "time"

type (
	ProfileExportV2Response struct {
		Content      string    `json:"content"`
		Filename     string    `json:"filename"`
		KeyID        string    `json:"keyId"`
		KeyExpiresAt time.Time `json:"keyExpiresAt"`
	}

	ProfileExportKeyResponse struct {
		Key string `json:"key"`
	}
)
