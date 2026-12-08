package certificates

import (
	"errors"
	"fmt"
	"log"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"

	secrets "github.com/device-management-toolkit/console/pkg/secrets/vault"
)

const (
	initializedStoreName  = "initialized"
	initializedMarkerPath = "config/cira_initialized"
)

// installInitialized reports whether this installation has already created its CIRA root.
// Unlike the leaf, the marker does not depend on the current common name, which defaults to the host IP.
func installInitialized(store security.Storager) (bool, error) {
	if objStore, ok := store.(ObjectStorager); ok {
		_, err := objStore.GetObject("certs/" + initializedStoreName)

		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, secrets.ErrSecretNotFound):
			// Not stored there: fall through to the local file.
		default:
			return false, fmt.Errorf("reading the initialization marker from the secret store: %w", err)
		}
	}

	return fileExists(initializedMarkerPath)
}

// recordInitialized stores the marker in the secret store and on disk. A failure only warns: a missing marker
// leaves the leaf check as the only protection, and the next start tries again.
func recordInitialized(store security.Storager) {
	if objStore, ok := store.(ObjectStorager); ok {
		if _, err := objStore.GetObject("certs/" + initializedStoreName); err != nil {
			if setErr := objStore.SetObject("certs/"+initializedStoreName, map[string]string{"root_created": "true"}); setErr != nil {
				log.Printf("Warning: Failed to store the CIRA initialization marker in the secret store: %v", setErr)
			}
		}
	}

	if exists, err := fileExists(initializedMarkerPath); err == nil && exists {
		return
	}

	if err := writeSynced(initializedMarkerPath, []byte("root created\n"), keyFilePerm); err != nil {
		log.Printf("Warning: Failed to write the CIRA initialization marker %s: %v", initializedMarkerPath, err)
	}
}
