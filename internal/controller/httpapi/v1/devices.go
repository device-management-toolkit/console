package v1

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/controller/httpapi/middleware"
	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/usecase/adminauth"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
	"github.com/device-management-toolkit/console/pkg/logger"
)

// authDisabledRedirectionToken is a non-JWT placeholder that never verifies once auth is enabled.
const authDisabledRedirectionToken = "direct"

type deviceRoutes struct {
	t devices.Feature
	l logger.Interface
	// a is nil unless the standalone keyring backend is active.
	a adminauth.Feature
}

var ErrValidationDevices = dto.NotValidError{Console: consoleerrors.CreateConsoleError("ProfileAPI")}

func NewDeviceRoutes(handler *gin.RouterGroup, t devices.Feature, l logger.Interface, a adminauth.Feature) {
	r := &deviceRoutes{t, l, a}

	handler.GET("authorize/redirection/:id", r.LoginRedirection)

	h := handler.Group("/devices")
	{
		h.GET("", r.get)
		h.GET("export", r.export)
		h.GET("stats", r.getStats)
		h.GET("redirectstatus/:guid", r.redirectStatus)
		h.GET("cert/:guid", r.getDeviceCertificate)
		h.POST("cert/:guid", r.pinDeviceCertificate)
		h.DELETE("cert/:guid", r.deleteDeviceCertificate)
		h.GET(":guid", r.getByID)
		h.GET("tags", r.getTags)
		h.POST("", r.insert)
		h.POST("resolve/:guid", r.resolveGUID)
		h.PATCH("", r.update)
		h.DELETE(":guid", r.delete)
	}
}

func (dr *deviceRoutes) getStats(c *gin.Context) {
	tenantID := middleware.TenantID(c)

	count, err := dr.t.GetCount(c.Request.Context(), tenantID)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - getCount")
		ErrorResponse(c, err)

		return
	}

	activated, discovered, err := dr.t.GetDeviceStateCounts(c.Request.Context(), tenantID)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - getStats")
		ErrorResponse(c, err)

		return
	}

	countResponse := dto.DeviceStatResponse{
		TotalCount:      count,
		ActivatedCount:  activated,
		DiscoveredCount: discovered,
	}

	c.JSON(http.StatusOK, countResponse)
}

func (dr *deviceRoutes) LoginRedirection(c *gin.Context) {
	deviceID := c.Param("id")
	tenantID := middleware.TenantID(c)

	_, err := dr.t.GetByID(c.Request.Context(), deviceID, tenantID, false)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - LoginRedirection")
		ErrorResponse(c, err)

		return
	}

	// Browsers reject an empty WebSocket subprotocol, so auth-off mode returns an unsigned placeholder.
	if config.ConsoleConfig.Disabled {
		c.JSON(http.StatusOK, gin.H{tokenKey: authDisabledRedirectionToken})

		return
	}

	// Short-lived token (5 minutes) bound to the AMT GUID (deviceId).
	// GUIDs are stored and matched lowercase, so the claim is normalized to match.
	expirationTime := time.Now().Add(config.ConsoleConfig.RedirectionJWTExpiration)
	claims := jwt.MapClaims{
		"exp":      expirationTime.Unix(),
		"iss":      config.ConsoleConfig.Issuer,
		"deviceId": strings.ToLower(deviceID),
	}

	// Keyring mode: bind the token to the stored password hash so a password
	// change also revokes redirection tokens issued before it.
	if dr.a != nil {
		tag, tagErr := dr.a.Tag()
		if tagErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{errorKey: errTokenCreation})

			return
		}

		claims[adminauth.CredentialClaim] = tag
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)

	tokenString, err := token.SignedString([]byte(config.ConsoleConfig.JWTKey))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{errorKey: errTokenCreation})

		return
	}

	c.JSON(http.StatusOK, gin.H{tokenKey: tokenString})
}

func (dr *deviceRoutes) get(c *gin.Context) {
	var odata OData
	if err := odata.BindAndValidate(c); err != nil {
		ErrorResponse(c, err)

		return
	}

	orderBy, err := parseDeviceOrderBy(c.Query("$orderby"))
	if err != nil {
		ErrorResponse(c, err)

		return
	}

	tags := c.Query("tags")
	hostname := c.Query("hostname")
	friendlyName := c.Query("friendlyName")
	activated := c.Query("activated")
	discovered := c.Query("discovered")

	var items []dto.Device

	ctx := c.Request.Context()
	tenantID := middleware.TenantID(c)

	switch {
	case hostname != "":
		items, err = dr.getByColumnOrTags(c, "HostName", hostname, odata.Top, odata.Skip, orderBy, tenantID)

	case friendlyName != "":
		items, err = dr.getByColumnOrTags(c, "FriendlyName", friendlyName, odata.Top, odata.Skip, orderBy, tenantID)

	case tags != "":
		items, err = dr.getByColumnOrTags(c, "Tags", tags, odata.Top, odata.Skip, orderBy, tenantID)

	// "activated" means managed: any device not left in Discovered, including
	// legacy devices with no discovery information.
	case activated == "true":
		items, err = dr.t.GetActivated(ctx, odata.Top, odata.Skip, orderBy, tenantID)

	case discovered == "true":
		items, err = dr.t.GetDiscovered(ctx, odata.Top, odata.Skip, orderBy, tenantID)

	default:
		items, err = dr.t.Get(ctx, odata.Top, odata.Skip, orderBy, tenantID)
	}

	if err != nil {
		dr.l.Error(err, "http - devices - v1 - get")
		ErrorResponse(c, err)

		return
	}

	if odata.Count {
		count, err := dr.t.GetCount(c.Request.Context(), tenantID)
		if err != nil {
			dr.l.Error(err, "http - devices - v1 - get")
			ErrorResponse(c, err)

			return
		}

		countResponse := dto.DeviceCountResponse{
			Count: count,
			Data:  items,
		}

		c.JSON(http.StatusOK, countResponse)
	} else {
		c.JSON(http.StatusOK, items)
	}
}

// getByColumnOrTags looks devices up by tags (paged and ordered) or by an exact
// host or friendly name match, which returns the few matching rows unordered.
func (dr *deviceRoutes) getByColumnOrTags(c *gin.Context, column, value string, limit, skip int, orderBy entity.DeviceOrderBy, tenantID string) ([]dto.Device, error) {
	var items []dto.Device

	var err error

	ctx := c.Request.Context()
	if column == "Tags" {
		items, err = dr.t.GetByTags(ctx, value, c.Query("method"), limit, skip, orderBy, tenantID)
	} else {
		items, err = dr.t.GetByColumn(ctx, column, value, tenantID)
	}

	if err != nil {
		return nil, err
	}

	return items, nil
}

func (dr *deviceRoutes) getByID(c *gin.Context) {
	var odata OData
	if err := odata.BindAndValidate(c); err != nil {
		ErrorResponse(c, err)

		return
	}

	guid := c.Param("guid")

	tenantID := middleware.TenantID(c)

	item, err := dr.t.GetByID(c.Request.Context(), guid, tenantID, false)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - get")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusOK, item)
}

func (dr *deviceRoutes) insert(c *gin.Context) {
	body, err := readJSONBody(c)
	if err != nil {
		validationErr := ErrValidationDevices.Wrap("insert", "readJSONBody", err)
		ErrorResponse(c, validationErr)

		return
	}

	var device dto.Device
	if err := json.Unmarshal(body, &device); err != nil {
		validationErr := ErrValidationDevices.Wrap("insert", "json.Unmarshal", err)
		ErrorResponse(c, validationErr)

		return
	}

	device.TenantID = middleware.TenantID(c)
	// Opt-in: save under a placeholder guid when the AMT UUID lookup fails.
	// Anything strconv does not read as true, a missing value included, is false.
	device.AllowUnresolved, _ = strconv.ParseBool(c.Query("allowUnresolved"))

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		validationErr := ErrValidationDevices.Wrap("insert", "json.Unmarshal", err)
		ErrorResponse(c, validationErr)

		return
	}

	hasUseTLS := hasJSONKey(raw, "usetls")
	hasAllowSelfSigned := hasJSONKey(raw, "allowselfsigned")

	// Security defaults: if these flags are omitted on create, default to secure values.
	if !hasUseTLS {
		device.UseTLS = true
	}

	if !hasAllowSelfSigned {
		device.AllowSelfSigned = true
	}

	newDevice, err := dr.t.Insert(c.Request.Context(), &device)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - insert")

		// Name the existing record so the UI can offer to move a Discovered
		// device to Managed. error and message keep their usual shape.
		var exists devices.ExistsError
		if errors.As(err, &exists) {
			msg := exists.FriendlyMessage()
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{
				"error":      msg,
				"message":    msg,
				"guid":       exists.GUID,
				"discovered": exists.Discovered,
			})

			return
		}

		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusCreated, newDevice)
}

func readJSONBody(c *gin.Context) ([]byte, error) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil, err
	}

	c.Request.Body = io.NopCloser(bytes.NewReader(body))

	return body, nil
}

func hasJSONKey(raw map[string]json.RawMessage, field string) bool {
	needle := strings.ToLower(field)
	for k := range raw {
		if strings.EqualFold(k, needle) {
			return true
		}
	}

	return false
}

// Keys are lowercased so callers can match against setter maps regardless of
// client casing (encoding/json unmarshals case-insensitively).
// Nested objects are flattened with dot notation (for example,
// "deviceinfo.fwversion") so PATCH handlers can deep-merge object fields.
func providedJSONFieldsFromBody(body []byte) (map[string]bool, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	fields := make(map[string]bool, len(raw))
	for k, v := range raw {
		key := strings.ToLower(k)
		fields[key] = true
		collectNestedJSONFields(key, v, fields, 0)
	}

	return fields, nil
}

const maxNestedJSONFieldDepth = 16

func collectNestedJSONFields(prefix string, raw json.RawMessage, fields map[string]bool, depth int) {
	if depth >= maxNestedJSONFieldDepth {
		return
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}

	for k, v := range obj {
		path := prefix + "." + strings.ToLower(k)
		fields[path] = true
		collectNestedJSONFields(path, v, fields, depth+1)
	}
}

func (dr *deviceRoutes) update(c *gin.Context) {
	body, err := readJSONBody(c)
	if err != nil {
		ErrorResponse(c, wrapRequestBindingError(err))

		return
	}

	var device dto.Device
	if err := json.Unmarshal(body, &device); err != nil {
		ErrorResponse(c, wrapRequestBindingError(err))

		return
	}

	device.TenantID = middleware.TenantID(c)

	fields, err := providedJSONFieldsFromBody(body)
	if err != nil {
		ErrorResponse(c, wrapRequestBindingError(err))

		return
	}

	updatedDevice, err := dr.t.Update(c.Request.Context(), &device, fields)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - update")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusOK, updatedDevice)
}

func (dr *deviceRoutes) delete(c *gin.Context) {
	guid := c.Param("guid")
	tenantID := middleware.TenantID(c)

	err := dr.t.Delete(c.Request.Context(), guid, tenantID)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - delete")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusNoContent, nil)
}

func (dr *deviceRoutes) redirectStatus(c *gin.Context) {
	_ = c.Param("guid")
	result := map[string]bool{
		"isSOLConnected":  false, // device.solConnect,
		"isIDERConnected": false, // device.iderConnect,
	}
	c.JSON(http.StatusOK, result)
}

func (dr *deviceRoutes) getTags(c *gin.Context) {
	tenantID := middleware.TenantID(c)

	tags, err := dr.t.GetDistinctTags(c.Request.Context(), tenantID)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - tags")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusOK, tags)
}

func (dr *deviceRoutes) getDeviceCertificate(c *gin.Context) {
	var odata OData
	if err := odata.BindAndValidate(c); err != nil {
		ErrorResponse(c, err)

		return
	}

	guid := c.Param("guid")

	tenantID := middleware.TenantID(c)

	item, err := dr.t.GetByID(c.Request.Context(), guid, tenantID, false)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - cert")
		ErrorResponse(c, err)

		return
	}

	cert, err := dr.t.GetDeviceCertificate(c.Request.Context(), item.GUID, tenantID)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - cert")
		ErrorResponse(c, err)

		return
	}

	cert.GUID = item.GUID

	c.JSON(http.StatusOK, cert)
}

func (dr *deviceRoutes) pinDeviceCertificate(c *gin.Context) {
	var certToPin dto.PinCertificate
	if err := BindBodyJSON(c, &certToPin); err != nil {
		ErrorResponse(c, err)

		return
	}

	guid := c.Param("guid")

	tenantID := middleware.TenantID(c)

	item, err := dr.t.GetByID(c.Request.Context(), guid, tenantID, true)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - deleteDeviceCertificate - getById")
		ErrorResponse(c, err)

		return
	}

	item.CertHash = certToPin.SHA256Fingerprint

	item, err = dr.t.Update(c.Request.Context(), item, map[string]bool{"certhash": true})
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - deleteDeviceCertificate - update")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusOK, item)
}

func (dr *deviceRoutes) deleteDeviceCertificate(c *gin.Context) {
	var odata OData
	if err := odata.BindAndValidate(c); err != nil {
		ErrorResponse(c, err)

		return
	}

	guid := c.Param("guid")

	tenantID := middleware.TenantID(c)

	item, err := dr.t.GetByID(c.Request.Context(), guid, tenantID, true)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - deleteDeviceCertificate - getById")
		ErrorResponse(c, err)

		return
	}

	item.CertHash = ""

	item, err = dr.t.Update(c.Request.Context(), item, map[string]bool{"certhash": true})
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - deleteDeviceCertificate - update")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusOK, item)
}

// resolveGUID retries the AMT UUID lookup for a device that was added under a
// placeholder guid and returns the device as it stands afterwards.
func (dr *deviceRoutes) resolveGUID(c *gin.Context) {
	guid := c.Param("guid")
	tenantID := middleware.TenantID(c)

	device, err := dr.t.ResolveGUID(c.Request.Context(), guid, tenantID)
	if err != nil {
		dr.l.Error(err, "http - devices - v1 - resolveGUID")
		ErrorResponse(c, err)

		return
	}

	c.JSON(http.StatusOK, device)
}
