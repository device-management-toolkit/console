package v1

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"

	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/internal/repoerrors"
	"github.com/device-management-toolkit/console/internal/usecase/adminauth"
	"github.com/device-management-toolkit/console/internal/usecase/devices"
	wsmanAPI "github.com/device-management-toolkit/console/internal/usecase/devices/wsman"
	"github.com/device-management-toolkit/console/internal/usecase/domains"
	"github.com/device-management-toolkit/console/internal/usecase/packaging"
	"github.com/device-management-toolkit/console/internal/usecase/profiles"
	"github.com/device-management-toolkit/console/internal/usecase/sqldb"
)

// errorKey is the JSON field name used for error messages in gin.H responses.
// messageKey is the JSON field name used for human-readable messages in gin.H responses.
// tokenKey is the JSON field name used for issued tokens in gin.H responses.
// errTokenCreation is returned when a JWT cannot be signed.
const (
	errorKey         = "error"
	messageKey       = "message"
	tokenKey         = "token"
	errTokenCreation = "could not create token"
)

type response struct {
	Error   string `json:"error,omitempty" example:"message"`
	Message string `json:"message,omitempty" example:"message"`
}

// requestBindingError marks malformed REST API request bodies for HTTP 400
// responses. Do not use it for backend or WSMAN errors.
type requestBindingError struct {
	err error
}

func (e requestBindingError) Error() string {
	return e.err.Error()
}

func (e requestBindingError) Unwrap() error {
	return e.err
}

func wrapRequestBindingError(err error) error {
	return requestBindingError{err: err}
}

// BindJSON decodes the request body into target, tagging any failure as a
// request error so ErrorResponse answers 4xx rather than 5xx.
func BindJSON(c *gin.Context, target any) error {
	if err := c.ShouldBindJSON(target); err != nil {
		return wrapRequestBindingError(err)
	}

	return nil
}

// BindBodyJSON is BindJSON for handlers that need the body to stay readable by
// later binds.
func BindBodyJSON(c *gin.Context, target any) error {
	if err := c.ShouldBindBodyWithJSON(target); err != nil {
		return wrapRequestBindingError(err)
	}

	return nil
}

// handleValidationErrors handles all validation-related errors.
func handleValidationErrors(c *gin.Context, err error) bool {
	var (
		validatorErr  validator.ValidationErrors
		notValidErr   dto.NotValidError
		validationErr devices.ValidationError
	)

	if handleODataValidationErrors(c, err) {
		return true
	}

	switch {
	case errors.As(err, &validatorErr):
		validatorErrorHandle(c, validatorErr)

		return true

	case errors.As(err, &notValidErr):
		notValidErrorHandle(c, notValidErr)

		return true

	case errors.As(err, &validationErr):
		msg := validationErr.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return true
	}

	return handleJSONBindingErrors(c, err)
}

func handleODataValidationErrors(c *gin.Context, err error) bool {
	var odataValidationErr *ValidationError

	if !errors.As(err, &odataValidationErr) && !errors.Is(err, ErrInvalidInteger) &&
		!errors.Is(err, ErrExceedsMaxRange) && !errors.Is(err, ErrNegativeValue) && !errors.Is(err, ErrInvalidBoolean) &&
		!errors.Is(err, ErrInvalidOrderBy) && !errors.Is(err, ErrInvalidFilter) {
		return false
	}

	msg := err.Error()
	c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

	return true
}

func handleJSONBindingErrors(c *gin.Context, err error) bool {
	var bindingErr requestBindingError
	// Match provenance, not just the underlying error type: io.EOF and JSON
	// errors can also be returned by backend processing.
	if !errors.As(err, &bindingErr) {
		return false
	}

	// The body failed to bind, so this is a client error whatever the
	// underlying type is. The type only selects a friendlier message.
	msg := err.Error()

	switch {
	case errors.Is(err, io.EOF):
		msg = "request body is empty"
	case errors.Is(err, io.ErrUnexpectedEOF):
		msg = "request body is truncated"
	}

	c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

	return true
}

// handleDomainErrors handles domain-specific errors.
func handleDomainErrors(c *gin.Context, err error) bool {
	var (
		certExpErr       domains.CertExpirationError
		certFormatErr    domains.CertFormatError
		certPasswordErr  domains.CertPasswordError
		certDomainSuffix domains.CertDomainSuffixError
		notSupportedErr  devices.NotSupportedError
	)

	switch {
	case errors.As(err, &certExpErr):
		msg := certExpErr.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return true
	case errors.As(err, &certFormatErr):
		msg := certFormatErr.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return true
	case errors.As(err, &certDomainSuffix):
		msg := certDomainSuffix.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return true
	case errors.As(err, &certPasswordErr):
		msg := certPasswordErr.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return true
	case errors.As(err, &notSupportedErr):
		msg := notSupportedErr.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusNotImplemented, response{Error: msg, Message: msg})

		return true
	}

	return false
}

// handleTypedErrors handles remaining typed errors.
func handleTypedErrors(c *gin.Context, err error) {
	var (
		netErr       net.Error
		cancelledErr dto.CanceledError
		nfErr        repoerrors.NotFoundError
		dbErr        repoerrors.DatabaseError
		notUniqueErr repoerrors.NotUniqueError
		amtErr       devices.AMTError
	)

	switch {
	case errors.As(err, &netErr):
		netErrorHandle(c, netErr)
	case errors.As(err, &cancelledErr):
		cancelledErrorHandle(c, cancelledErr)
	case errors.As(err, &nfErr):
		notFoundErrorHandle(c, nfErr)
	case errors.As(err, &dbErr):
		dbErrorHandle(c, dbErr)
	case errors.As(err, &notUniqueErr):
		notUniqueErrorHandle(c, notUniqueErr)
	case errors.As(err, &amtErr):
		amtErrorHandle(c, amtErr)
	default:
		c.AbortWithStatusJSON(http.StatusInternalServerError, response{Error: "general error", Message: "general error"})
	}
}

// handleSentinelErrors handles well-known sentinel errors that are checked with
// errors.Is before the typed-error switch. Returns true if the error was handled.
func handleSentinelErrors(c *gin.Context, err error) bool {
	if handleAdminAuthErrors(c, err) {
		return true
	}

	switch {
	case errors.Is(err, profiles.ErrCIRADisabled):
		c.AbortWithStatusJSON(http.StatusBadRequest, response{
			Error:   profiles.ErrCIRADisabled.Error(),
			Message: profiles.CIRADisabledHint,
		})

		return true
	case errors.Is(err, wsmanAPI.ErrCIRADeviceNotConnected):
		msg := wsmanAPI.ErrCIRADeviceNotConnected.Error()
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, response{Error: msg, Message: msg})

		return true
	case errors.Is(err, packaging.ErrAssetNotFound):
		msg := err.Error()
		c.AbortWithStatusJSON(http.StatusNotFound, response{Error: msg, Message: msg})

		return true
	case errors.Is(err, packaging.ErrUnsafeVersion):
		msg := err.Error()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return true
	}

	return false
}

// handleAdminAuthErrors maps the keyring administrator credential errors.
func handleAdminAuthErrors(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, adminauth.ErrInvalidCredentials):
		c.AbortWithStatusJSON(http.StatusUnauthorized, response{Error: loginFailureError, Message: incorrectCredentialsMessage})
	case errors.Is(err, adminauth.ErrStorageUnavailable):
		c.AbortWithStatusJSON(http.StatusInternalServerError, response{Error: storageUnavailableMessage, Message: storageUnavailableMessage})
	case errors.Is(err, adminauth.ErrFieldsRequired), errors.Is(err, adminauth.ErrConfirmationMismatch),
		errors.Is(err, adminauth.ErrWeakPassword), errors.Is(err, adminauth.ErrSamePassword):
		msg := err.Error()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})
	default:
		return false
	}

	return true
}

// ErrorResponse is the central error handler for the v1 API. It processes an
// error through a series of specialized handlers in a specific order of
// precedence. New error types should be added to the appropriate handler below.
// The order is:
// 1. Sentinel errors (exact matches, e.g., profiles.ErrCIRADisabled) in handleSentinelErrors
// 2. Validation errors (input validation, JSON binding, OData) in handleValidationErrors
// 3. Domain-specific errors (custom error types for business logic) in handleDomainErrors
// 4. General typed errors (database, network, not found, etc.) in handleTypedErrors
func ErrorResponse(c *gin.Context, err error) {
	if handleSentinelErrors(c, err) {
		return
	}

	if handleValidationErrors(c, err) {
		return
	}

	if handleDomainErrors(c, err) {
		return
	}

	handleTypedErrors(c, err)
}

func netErrorHandle(c *gin.Context, netErr net.Error) {
	msg := netErr.Error()
	c.AbortWithStatusJSON(http.StatusGatewayTimeout, response{Error: msg, Message: msg})
}

func cancelledErrorHandle(c *gin.Context, cancelError dto.CanceledError) {
	msg := cancelError.Console.FriendlyMessage()
	if msg == "" {
		msg = "request canceled"
	}

	c.AbortWithStatusJSON(http.StatusRequestTimeout, response{Error: msg, Message: msg})
}

func notValidErrorHandle(c *gin.Context, err dto.NotValidError) {
	var validatorErr validator.ValidationErrors
	// If the original error is a validation error, use its message
	// to preserve the detailed validation failure information.
	if errors.As(err.Console.OriginalError, &validatorErr) {
		msg := "Invalid input: " + validatorErr.Error()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return
	}

	msg := err.Console.FriendlyMessage()
	c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})
}

func validatorErrorHandle(c *gin.Context, err validator.ValidationErrors) {
	msg := err.Error()
	c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})
}

func notFoundErrorHandle(c *gin.Context, err repoerrors.NotFoundError) {
	message := "Error not found"
	if err.Console.FriendlyMessage() != "" {
		message = err.Console.FriendlyMessage()
	}

	c.AbortWithStatusJSON(http.StatusNotFound, response{Error: message, Message: message})
}

func dbErrorHandle(c *gin.Context, err repoerrors.DatabaseError) {
	var notUniqueErr repoerrors.NotUniqueError

	var foreignKeyViolationErr sqldb.ForeignKeyViolationError

	if errors.As(err.Console.OriginalError, &notUniqueErr) {
		notUniqueErrorHandle(c, notUniqueErr)

		return
	}

	if errors.As(err.Console.OriginalError, &foreignKeyViolationErr) {
		msg := foreignKeyViolationErr.Console.FriendlyMessage()
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})

		return
	}

	msg := err.Console.FriendlyMessage()
	c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})
}

func amtErrorHandle(c *gin.Context, err devices.AMTError) {
	msg := err.Console.FriendlyMessage()
	if strings.Contains(err.Console.Error(), "400 Bad Request") {
		c.AbortWithStatusJSON(http.StatusBadRequest, response{Error: msg, Message: msg})
	} else {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response{Error: msg, Message: msg})
	}
}

func notUniqueErrorHandle(c *gin.Context, err repoerrors.NotUniqueError) {
	msg := err.Console.FriendlyMessage()
	if msg == "" {
		msg = "resource already exists"
	}

	c.AbortWithStatusJSON(http.StatusConflict, response{Error: msg, Message: msg})
}
