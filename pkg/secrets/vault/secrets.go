package secrets

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"path"
	"strings"
	"time"

	"github.com/hashicorp/vault/api"
)

// Vault KV v2 field name constants.
const (
	vaultDataField  = "data"
	vaultValueField = "value"
)

// Sentinel errors for secret operations.
var (
	ErrSecretNotFound       = errors.New("secret not found")
	ErrUnexpectedDataFormat = errors.New("unexpected secret data format")
	ErrKeyNotFound          = errors.New("key not found in secret")
	ErrValueNotString       = errors.New("value is not a string")
	ErrInvalidPathKey       = errors.New("invalid path-based secret key")
	ErrKeyInitialization    = errors.New("secret key initialization failed after repeated write attempts")
	ErrSecretUpdate         = errors.New("secret update failed after repeated write attempts")
)

// validatePathKey ensures path-based secret keys stay inside the configured namespace.
func validatePathKey(key string) error {
	// Keep this guard as a defensive invariant for direct/helper usage and
	// future call sites, even though current public methods usually reject
	// empty keys before calling validatePathKey.
	if key == "" {
		return fmt.Errorf("%w: empty key", ErrInvalidPathKey)
	}

	// Vault paths are URL-style logical paths and must always use '/'
	// separators, even on Windows hosts.
	if strings.Contains(key, "\\") {
		return fmt.Errorf("%w: backslash is not allowed: %q", ErrInvalidPathKey, key)
	}

	if strings.HasPrefix(key, "/") {
		return fmt.Errorf("%w: absolute path not allowed: %q", ErrInvalidPathKey, key)
	}

	if path.Clean(key) == "." {
		return fmt.Errorf("%w: key resolves to current directory: %q", ErrInvalidPathKey, key)
	}

	segments := strings.Split(key, "/")
	for _, segment := range segments {
		if segment == ".." {
			return fmt.Errorf("%w: invalid path segment in key: %q", ErrInvalidPathKey, key)
		}
	}

	return nil
}

// buildScopedSecretPath joins a validated key under the configured base path and
// enforces that the normalized result stays inside the same namespace.
func buildScopedSecretPath(basePath, key string) (string, error) {
	if err := validatePathKey(key); err != nil {
		return "", err
	}

	base := path.Clean("/" + basePath)
	joined := path.Join(base, key)
	prefix := base + "/"

	if !strings.HasPrefix(joined, prefix) {
		return "", fmt.Errorf("%w: path escapes base namespace: %q", ErrInvalidPathKey, key)
	}

	return strings.TrimPrefix(joined, "/"), nil
}

// GetKeyValue reads a value from Vault.
// If the key contains "/", it's treated as a separate path: {basePath}/{key} with data stored under "value".
// Otherwise, it's stored in {basePath}/keys with the key as a field name.
func (c *Client) GetKeyValue(key string) (string, error) {
	ctx := context.Background()

	var (
		secretPath string
		dataKey    string
		err        error
	)

	if strings.Contains(key, "/") {
		secretPath, err = buildScopedSecretPath(c.path, key)
		if err != nil {
			return "", err
		}

		// Path-based storage: {basePath}/{key} with "value" field
		dataKey = vaultValueField
	} else {
		// Key-based storage: {basePath}/keys with key as field name
		secretPath = strings.TrimPrefix(path.Join("/", c.path, "keys"), "/")
		dataKey = key
	}

	secret, err := c.client.Logical().ReadWithContext(ctx, secretPath)
	if err != nil {
		return "", err
	}

	if secret == nil {
		return "", fmt.Errorf("%w at path: %s", ErrSecretNotFound, secretPath)
	}

	if raw, found := secret.Data[vaultDataField]; found && raw == nil {
		if _, err := secretVersion(secret, secretPath); err != nil {
			return "", err
		}

		return "", fmt.Errorf("%w at path: %s", ErrSecretNotFound, secretPath)
	}

	// Extract data from KV v2 response
	data, ok := secret.Data[vaultDataField].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("%w at %s", ErrUnexpectedDataFormat, secretPath)
	}

	value, ok := data[dataKey]
	if !ok {
		return "", fmt.Errorf("%w: %s at path %s", ErrKeyNotFound, dataKey, secretPath)
	}

	strValue, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%w: key %s", ErrValueNotString, dataKey)
	}

	return strValue, nil
}

// SetKeyValue writes a value to Vault.
// If the key contains "/", it's treated as a separate path: {basePath}/{key} with data stored under "value".
// Otherwise, it's stored in {basePath}/keys with the key as a field name.
func (c *Client) SetKeyValue(key, value string) error {
	ctx := context.Background()
	if strings.Contains(key, "/") {
		return c.setPathBasedKeyValue(ctx, key, value)
	}

	return c.setFieldKeyValue(ctx, key, value)
}

type keyInitializationState struct {
	data    map[string]interface{}
	version int
	value   string
	found   bool
}

func (c *Client) readKeyInitializationState(ctx context.Context, secretPath, key string) (keyInitializationState, error) {
	secret, err := c.client.Logical().ReadWithContext(ctx, secretPath)
	if err != nil {
		return keyInitializationState{}, fmt.Errorf("read secret: %w", err)
	}

	if secret == nil {
		return keyInitializationState{data: make(map[string]interface{})}, nil
	}

	raw, found := secret.Data[vaultDataField]
	if !found {
		return keyInitializationState{}, fmt.Errorf("%w at %s", ErrUnexpectedDataFormat, secretPath)
	}

	data, ok := raw.(map[string]interface{})
	if raw == nil {
		data = make(map[string]interface{})
	} else if !ok {
		return keyInitializationState{}, fmt.Errorf("%w at %s", ErrUnexpectedDataFormat, secretPath)
	}

	if existing, found := data[key]; found {
		stored, ok := existing.(string)
		if !ok {
			return keyInitializationState{}, fmt.Errorf("%w: key %s", ErrValueNotString, key)
		}

		return keyInitializationState{value: stored, found: true}, nil
	}

	version, err := secretVersion(secret, secretPath)
	if err != nil {
		return keyInitializationState{}, err
	}

	return keyInitializationState{data: data, version: version}, nil
}

func secretVersion(secret *api.Secret, secretPath string) (int, error) {
	metadata, ok := secret.Data["metadata"].(map[string]interface{})
	if !ok {
		return 0, fmt.Errorf("%w: missing metadata at %s", ErrUnexpectedDataFormat, secretPath)
	}

	number, ok := metadata["version"].(json.Number)
	if !ok {
		return 0, fmt.Errorf("%w: invalid version at %s", ErrUnexpectedDataFormat, secretPath)
	}

	version, err := number.Int64()
	if err != nil || version <= 0 || int64(int(version)) != version {
		return 0, fmt.Errorf("%w: invalid version at %s", ErrUnexpectedDataFormat, secretPath)
	}

	return int(version), nil
}

func (c *Client) GetOrCreateKeyValue(key, value string) (string, error) {
	const initializationTimeout = 15 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), initializationTimeout)
	defer cancel()

	return c.getOrCreateKeyValue(ctx, key, value)
}

func (c *Client) getOrCreateKeyValue(ctx context.Context, key, value string) (string, error) {
	const maxWriteAttempts = 5

	if key == "" || strings.Contains(key, "/") {
		return "", fmt.Errorf("%w: expected a field key", ErrInvalidPathKey)
	}

	secretPath := strings.TrimPrefix(path.Join("/", c.path, "keys"), "/")

	var lastWriteErr error

	for attempt := 0; ; attempt++ {
		state, err := c.readKeyInitializationState(ctx, secretPath, key)
		if err != nil {
			return "", err
		}

		if state.found {
			return state.value, nil
		}

		if attempt == maxWriteAttempts {
			return "", fmt.Errorf("%w: %w", ErrKeyInitialization, lastWriteErr)
		}

		state.data[key] = value

		_, err = c.client.Logical().WriteWithContext(ctx, secretPath, map[string]interface{}{
			vaultDataField: state.data,
			"options":      map[string]interface{}{"cas": state.version},
		})
		if err == nil {
			return value, nil
		}

		// Vault has no typed CAS conflict, so retry all 400s within the bounded
		// attempt limit and return the last error if they persist.
		var responseErr *api.ResponseError
		if !errors.As(err, &responseErr) || responseErr.StatusCode != 400 {
			return "", fmt.Errorf("write secret: %w", err)
		}

		lastWriteErr = err
		if err := waitForSecretWriteRetry(ctx); err != nil {
			return "", fmt.Errorf("wait to retry key initialization: %w", err)
		}
	}
}

func waitForSecretWriteRetry(ctx context.Context) error {
	const (
		minimumDelay = 10 * time.Millisecond
		jitterRange  = 40 * time.Millisecond
	)

	jitter, err := rand.Int(rand.Reader, big.NewInt(int64(jitterRange)))
	if err != nil {
		return fmt.Errorf("generate retry delay: %w", err)
	}

	timer := time.NewTimer(minimumDelay + time.Duration(jitter.Int64()))
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) setPathBasedKeyValue(ctx context.Context, key, value string) error {
	secretPath, err := buildScopedSecretPath(c.path, key)
	if err != nil {
		return err
	}

	// Path-based storage: {basePath}/{key} with "value" field
	secretData := map[string]interface{}{
		vaultDataField: map[string]interface{}{
			vaultValueField: value,
		},
	}

	_, err = c.client.Logical().WriteWithContext(ctx, secretPath, secretData)

	return err
}

func (c *Client) setFieldKeyValue(ctx context.Context, key, value string) error {
	return c.updateFieldKeyValue(ctx, key, value, false)
}

// DeleteKeyValue deletes a value from Vault.
// If the key contains "/", it deletes the entire secret at {basePath}/{key}.
// Otherwise, it removes the key from {basePath}/keys.
func (c *Client) DeleteKeyValue(key string) error {
	ctx := context.Background()

	if strings.Contains(key, "/") {
		metadataBasePath := strings.Replace(c.path, "/data/", "/metadata/", 1)

		metadataPath, err := buildScopedSecretPath(metadataBasePath, key)
		if err != nil {
			return err
		}

		// Path-based storage: permanently delete the secret at {basePath}/{key}
		// For KV v2, we need to delete metadata to permanently remove (not just soft delete)
		// Convert secret/data/console/... to secret/metadata/console/...
		_, err = c.client.Logical().DeleteWithContext(ctx, metadataPath)

		return err
	}

	return c.updateFieldKeyValue(ctx, key, "", true)
}

func (c *Client) updateFieldKeyValue(ctx context.Context, key, value string, remove bool) error {
	const (
		updateTimeout    = 15 * time.Second
		maxWriteAttempts = 5
	)

	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()

	secretPath := strings.TrimPrefix(path.Join("/", c.path, "keys"), "/")

	var lastWriteErr error

	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		data, version, err := c.readFieldKeyValueState(ctx, secretPath, remove)
		if err != nil {
			return err
		}

		if !applyFieldKeyValueUpdate(data, key, value, remove) {
			return nil
		}

		err = c.writeFieldKeyValue(ctx, secretPath, data, version)
		if err == nil {
			return nil
		}

		if !isSecretUpdateConflict(err) {
			return fmt.Errorf("write secret: %w", err)
		}

		lastWriteErr = err
		if attempt+1 < maxWriteAttempts {
			if err := waitForSecretWriteRetry(ctx); err != nil {
				return fmt.Errorf("wait to retry secret update: %w", err)
			}
		}
	}

	return fmt.Errorf("%w: %w", ErrSecretUpdate, lastWriteErr)
}

func applyFieldKeyValueUpdate(data map[string]interface{}, key, value string, remove bool) bool {
	if remove {
		if _, found := data[key]; !found {
			return false
		}

		delete(data, key)

		return true
	}

	data[key] = value

	return true
}

func (c *Client) writeFieldKeyValue(ctx context.Context, secretPath string, data map[string]interface{}, version int) error {
	_, err := c.client.Logical().WriteWithContext(ctx, secretPath, map[string]interface{}{
		vaultDataField: data,
		"options":      map[string]interface{}{"cas": version},
	})

	return err
}

func isSecretUpdateConflict(err error) bool {
	var responseErr *api.ResponseError

	return errors.As(err, &responseErr) && responseErr.StatusCode == 400
}

func (c *Client) readFieldKeyValueState(ctx context.Context, secretPath string, remove bool) (data map[string]interface{}, version int, err error) {
	secret, err := c.client.Logical().ReadWithContext(ctx, secretPath)
	if err != nil {
		return nil, 0, err
	}

	if secret == nil {
		if remove {
			return nil, 0, fmt.Errorf("%w at path: %s", ErrSecretNotFound, secretPath)
		}

		return make(map[string]interface{}), 0, nil
	}

	raw, found := secret.Data[vaultDataField]
	if !found || (raw == nil && remove) {
		return nil, 0, fmt.Errorf("%w at %s", ErrUnexpectedDataFormat, secretPath)
	}

	data = make(map[string]interface{})

	if raw != nil {
		var ok bool

		data, ok = raw.(map[string]interface{})
		if !ok {
			return nil, 0, fmt.Errorf("%w at %s", ErrUnexpectedDataFormat, secretPath)
		}
	}

	version, err = secretVersion(secret, secretPath)
	if err != nil {
		return nil, 0, err
	}

	return data, version, nil
}

// GetObject retrieves a map of string values from a path-based secret.
// The key must contain "/" to specify the path: {basePath}/{key}.
func (c *Client) GetObject(key string) (map[string]string, error) {
	if !strings.Contains(key, "/") {
		return nil, fmt.Errorf("%w: object key must contain '/': %q", ErrInvalidPathKey, key)
	}

	secretPath, err := buildScopedSecretPath(c.path, key)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()

	secret, err := c.client.Logical().ReadWithContext(ctx, secretPath)
	if err != nil {
		return nil, err
	}

	if secret == nil {
		return nil, fmt.Errorf("%w at path: %s", ErrSecretNotFound, secretPath)
	}

	// Extract data from KV v2 response
	data, ok := secret.Data[vaultDataField].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%w at %s", ErrUnexpectedDataFormat, secretPath)
	}

	result := make(map[string]string)

	for k, v := range data {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}

	return result, nil
}

// SetObject stores a map of string values at a path-based secret.
// The key must contain "/" to specify the path: {basePath}/{key}.
func (c *Client) SetObject(key string, data map[string]string) error {
	if !strings.Contains(key, "/") {
		return fmt.Errorf("%w: object key must contain '/': %q", ErrInvalidPathKey, key)
	}

	secretPath, err := buildScopedSecretPath(c.path, key)
	if err != nil {
		return err
	}

	ctx := context.Background()

	// Convert map[string]string to map[string]interface{}
	dataInterface := make(map[string]interface{})
	for k, v := range data {
		dataInterface[k] = v
	}

	secretData := map[string]interface{}{
		vaultDataField: dataInterface,
	}

	_, err = c.client.Logical().WriteWithContext(ctx, secretPath, secretData)

	return err
}
