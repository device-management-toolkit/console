package devices

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"

	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
)

const (
	HeaderByteSize             = 9
	ContentLengthPadding       = 8
	RedirectSessionLengthBytes = 13
	RedirectionSessionReply    = 4
	ConnectionTimeout          = 5 * time.Minute
	InactivityTimeout          = 90 * time.Second
	HeartbeatInterval          = 30 * time.Second // Check connection health every 30 seconds
	SlowReceiveThreshold       = 100              // Milliseconds threshold for slow device receive
	SlowWriteThreshold         = 50               // Milliseconds threshold for slow write operations
)

const (
	RedirectModeSOL  = "sol"
	RedirectModeIDER = "ider"
	RedirectModeKVM  = "kvm"
)

type DeviceConnection struct {
	Conn          WebSocketConn
	wsmanMessages wsman.Messages
	Device        entity.Device
	Direct        bool
	Mode          string
	connected     bool
	Challenge     client.AuthChallenge
	ctx           context.Context
	cancel        context.CancelFunc
	lastActivity  time.Time
	mu            sync.RWMutex
	closeOnce     sync.Once
	wsCloseOnce   sync.Once
	healthTicker  *time.Ticker
}

func (connection *DeviceConnection) stop() {
	connection.mu.Lock()
	connection.cancel()
	connection.mu.Unlock()
}

func (uc *UseCase) Redirect(c context.Context, conn *websocket.Conn, guid, mode string) error {
	// KVM_TIMING: Measure device lookup latency
	lookupStart := time.Now()
	device, err := uc.repo.GetByGUID(c, guid)

	RecordDeviceLookup(time.Since(lookupStart))
	uc.log.Debug("KVM_TIMING: Device lookup", "duration_ms", time.Since(lookupStart).Milliseconds(), "guid", guid)

	if err != nil {
		return err
	}

	if device == nil || device.GUID == "" {
		return ErrNotFound
	}

	key := device.GUID + "-" + mode

	deviceConnection, created, err := uc.getOrCreateConnection(c, conn, key, device)
	if err != nil {
		return err
	}

	if created {
		uc.updateConnectionActivity(deviceConnection)
		uc.startConnectionGoroutines(c, deviceConnection, key)
	}

	return nil
}

type RedirectStatus = dto.RedirectStatus

// GetRedirectStatus reports sessions on this Console instance only.
func (uc *UseCase) GetRedirectStatus(guid, tenantID string) RedirectStatus {
	uc.redirMutex.RLock()
	defer uc.redirMutex.RUnlock()

	var status RedirectStatus

	for _, connection := range uc.redirConnections {
		if !connection.connected || connection.ctx.Err() != nil || connection.Device.TenantID != tenantID || !strings.EqualFold(connection.Device.GUID, guid) {
			continue
		}

		switch {
		case strings.EqualFold(connection.Mode, RedirectModeSOL):
			status.IsSOLConnected = true
		case strings.EqualFold(connection.Mode, RedirectModeIDER):
			status.IsIDERConnected = true
		case strings.EqualFold(connection.Mode, RedirectModeKVM):
			status.IsKVMConnected = true
		}
	}

	return status
}

type redirectionReservation struct {
	existing  *DeviceConnection
	expired   bool
	waiting   <-chan struct{}
	completed chan struct{}
}

func (uc *UseCase) getOrCreateConnection(c context.Context, conn *websocket.Conn, key string, device *entity.Device) (*DeviceConnection, bool, error) {
	for {
		reservation := uc.reserveRedirectionLocked(key)

		if reservation.existing != nil && !reservation.expired {
			if uc.reuseRedirectionConnectionLocked(key, reservation.existing, conn) {
				return reservation.existing, false, nil
			}

			continue
		}

		if reservation.waiting != nil {
			if err := uc.waitForRedirectionReservation(c, reservation.waiting); err != nil {
				return nil, false, err
			}

			continue
		}

		uc.closeExpiredRedirection(c, reservation)

		return uc.initializeRedirection(c, conn, key, device, reservation.completed)
	}
}

func (uc *UseCase) reuseRedirectionConnectionLocked(key string, existing *DeviceConnection, conn *websocket.Conn) bool {
	uc.redirMutex.Lock()
	defer uc.redirMutex.Unlock()

	current, ok := uc.redirConnections[key]
	if !ok || current != existing {
		return false
	}

	existing.mu.Lock()
	if !existing.connected || existing.ctx.Err() != nil || time.Since(existing.lastActivity) > ConnectionTimeout {
		existing.mu.Unlock()

		return false
	}

	oldConn := existing.Conn
	existing.Conn = conn
	existing.mu.Unlock()

	if oldConn != nil && oldConn != conn {
		go oldConn.Close()
	}

	return true
}

func (uc *UseCase) closeExpiredRedirection(c context.Context, reservation redirectionReservation) {
	if !reservation.expired {
		return
	}

	if reservation.existing.cancel != nil {
		reservation.existing.stop()
	}

	if uc.redirection != nil {
		uc.closeRedirection(c, reservation.existing)
	}
}

func (uc *UseCase) closeRedirection(c context.Context, connection *DeviceConnection) {
	connection.closeOnce.Do(func() {
		uc.redirection.RedirectClose(c, connection)
	})
}

func (uc *UseCase) reserveRedirectionLocked(key string) redirectionReservation {
	uc.redirMutex.Lock()
	defer uc.redirMutex.Unlock()

	if uc.redirInitializing == nil {
		uc.redirInitializing = make(map[string]chan struct{})
	}

	if waiting, initializing := uc.redirInitializing[key]; initializing {
		return redirectionReservation{waiting: waiting}
	}

	if existing, ok := uc.redirConnections[key]; ok {
		existing.mu.RLock()
		expired := time.Since(existing.lastActivity) > ConnectionTimeout
		connected := existing.connected
		existing.mu.RUnlock()

		if !expired && connected && existing.ctx.Err() == nil {
			return redirectionReservation{existing: existing}
		}

		delete(uc.redirConnections, key)

		completed := make(chan struct{})
		uc.redirInitializing[key] = completed

		return redirectionReservation{existing: existing, expired: true, completed: completed}
	}

	completed := make(chan struct{})
	uc.redirInitializing[key] = completed

	return redirectionReservation{completed: completed}
}

func (uc *UseCase) waitForRedirectionReservation(c context.Context, waiting <-chan struct{}) error {
	select {
	case <-waiting:
		return nil
	case <-c.Done():
		return c.Err()
	}
}

func (uc *UseCase) initializeRedirection(c context.Context, conn *websocket.Conn, key string, device *entity.Device, completed chan struct{}) (*DeviceConnection, bool, error) {
	connectStart := time.Now()

	deviceConnection, err := uc.createNewConnection(c, conn, key, device)
	if err == nil {
		err = uc.redirection.RedirectConnect(c, deviceConnection)
	}

	mode := key[len(device.GUID)+1:]
	RecordConnectionSetup(time.Since(connectStart), mode)
	uc.log.Debug("KVM_TIMING: Connection setup", "duration_ms", time.Since(connectStart).Milliseconds(), "mode", mode, "guid", device.GUID)

	if err != nil {
		if deviceConnection != nil {
			deviceConnection.stop()
		}

		uc.commitRedirectionReservation(key, completed)

		return nil, false, err
	}

	deviceConnection.healthTicker = time.NewTicker(HeartbeatInterval)

	uc.redirMutex.Lock()
	deviceConnection.connected = true
	uc.commitRedirectionReservationLocked(key, completed, deviceConnection)
	uc.redirMutex.Unlock()

	return deviceConnection, true, nil
}

func (uc *UseCase) commitRedirectionReservation(key string, completed chan struct{}) {
	uc.redirMutex.Lock()
	defer uc.redirMutex.Unlock()

	delete(uc.redirInitializing, key)
	close(completed)
}

func (uc *UseCase) commitRedirectionReservationLocked(key string, completed chan struct{}, connection *DeviceConnection) {
	delete(uc.redirInitializing, key)
	uc.redirConnections[key] = connection

	close(completed)
}

func (uc *UseCase) createNewConnection(c context.Context, conn *websocket.Conn, key string, device *entity.Device) (*DeviceConnection, error) {
	wsmanConnection, err := uc.redirection.SetupWsmanClient(c, *device, true, true)
	if err != nil {
		return nil, err
	}

	connectionDevice := *device

	decryptedPassword, err := uc.safeRequirements.Decrypt(connectionDevice.Password)
	if err != nil {
		return nil, err
	}

	connectionDevice.Password = decryptedPassword

	ctx, cancel := context.WithCancel(c)
	now := time.Now()
	deviceConnection := &DeviceConnection{
		Conn:          conn,
		wsmanMessages: wsmanConnection,
		Device:        connectionDevice,
		Direct:        false,
		Mode:          key[len(device.GUID)+1:], // Extract mode from key
		Challenge: client.AuthChallenge{
			Username: connectionDevice.Username,
			Password: connectionDevice.Password,
		},
		ctx:          ctx,
		cancel:       cancel,
		lastActivity: now,
	}

	return deviceConnection, nil
}

func (uc *UseCase) updateConnectionActivity(deviceConnection *DeviceConnection) {
	deviceConnection.mu.Lock()
	deviceConnection.lastActivity = time.Now()
	deviceConnection.mu.Unlock()
}

func (uc *UseCase) startConnectionGoroutines(c context.Context, deviceConnection *DeviceConnection, key string) {
	var wg sync.WaitGroup

	const numGoroutines = 3 // Device listener, Browser listener, Health monitor

	wg.Add(numGoroutines)

	go func() {
		defer wg.Done()

		uc.ListenToDevice(deviceConnection)
	}()

	go func() {
		defer wg.Done()

		uc.ListenToBrowser(deviceConnection)
	}()

	go func() {
		defer wg.Done()

		uc.MonitorConnectionHealth(deviceConnection, key)
	}()

	go func() {
		<-deviceConnection.ctx.Done()
		uc.closeDeviceWebSocket(deviceConnection)
		uc.closeRedirection(c, deviceConnection)
	}()

	// Start cleanup goroutine
	go func() {
		wg.Wait()
		// All goroutines finished, clean up
		if deviceConnection.healthTicker != nil {
			deviceConnection.healthTicker.Stop()
		}

		deviceConnection.stop()
		uc.closeRedirection(c, deviceConnection)

		uc.redirMutex.Lock()
		if uc.redirConnections[key] == deviceConnection {
			delete(uc.redirConnections, key)
		}
		uc.redirMutex.Unlock()
	}()
}

func (uc *UseCase) closeDeviceWebSocket(deviceConnection *DeviceConnection) {
	deviceConnection.mu.Lock()
	deviceConnection.cancel()
	conn := deviceConnection.Conn
	deviceConnection.mu.Unlock()

	deviceConnection.wsCloseOnce.Do(func() {
		uc.log.Debug("Redirection session closing browser websocket", "guid", deviceConnection.Device.GUID, "mode", deviceConnection.Mode)

		if conn == nil {
			return
		}

		if control, ok := conn.(interface {
			WriteControl(int, []byte, time.Time) error
		}); ok {
			_ = control.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "AMT session ended"),
				time.Now().Add(time.Second),
			)
		}

		_ = conn.Close()
	})
}

func (uc *UseCase) observeDeviceReceive(deviceConnection *DeviceConnection, duration time.Duration) {
	kvmDeviceReceiveBlockSeconds.WithLabelValues(deviceConnection.Mode).Observe(duration.Seconds())

	if duration.Milliseconds() > SlowReceiveThreshold {
		uc.log.Debug("KVM_TIMING: Device receive blocked", "duration_ms", duration.Milliseconds(), "mode", deviceConnection.Mode)
	}
}

func (uc *UseCase) observeDeviceToBrowserWrite(deviceConnection *DeviceConnection, duration time.Duration, size int) {
	kvmDeviceToBrowserWriteSeconds.WithLabelValues(deviceConnection.Mode).Observe(duration.Seconds())

	if duration.Milliseconds() > SlowWriteThreshold {
		uc.log.Debug("KVM_TIMING: Device to browser write slow", "duration_ms", duration.Milliseconds(), "mode", deviceConnection.Mode, "bytes", size)
	}
}

func (uc *UseCase) ListenToDevice(deviceConnection *DeviceConnection) {
	defer uc.closeDeviceWebSocket(deviceConnection)

	for {
		select {
		case <-deviceConnection.ctx.Done():
			return
		default:
		}

		// Measure time blocked waiting for device data
		recvStart := time.Now()

		data, err := uc.redirection.RedirectListen(deviceConnection.ctx, deviceConnection)
		if err != nil {
			deviceConnection.stop()
		}

		uc.observeDeviceReceive(deviceConnection, time.Since(recvStart))

		if err != nil {
			uc.log.Debug("KVM device listener stopped", "guid", deviceConnection.Device.GUID, "error", err)

			break
		}

		if len(data) == 0 {
			continue
		}

		uc.updateConnectionActivity(deviceConnection)

		toSend := data
		if !deviceConnection.Direct {
			toSend, deviceConnection.Direct = processDeviceData(toSend, &deviceConnection.Challenge)
		}

		// metrics: device -> browser
		start := time.Now()

		kvmDevicePayloadBytes.WithLabelValues(deviceConnection.Mode).Observe(float64(len(toSend)))
		kvmDeviceToBrowserBytes.WithLabelValues(deviceConnection.Mode).Add(float64(len(toSend)))
		kvmDeviceToBrowserMessages.WithLabelValues(deviceConnection.Mode).Inc()

		deviceConnection.mu.RLock()
		conn := deviceConnection.Conn
		deviceConnection.mu.RUnlock()

		err = conn.WriteMessage(websocket.BinaryMessage, toSend)
		uc.observeDeviceToBrowserWrite(deviceConnection, time.Since(start), len(toSend))

		if uc.handleBrowserWriteError(deviceConnection, conn, err) {
			return
		}
	}
}

func (uc *UseCase) handleBrowserWriteError(deviceConnection *DeviceConnection, conn WebSocketConn, err error) bool {
	if err == nil {
		return false
	}

	deviceConnection.mu.Lock()

	isCurrent := deviceConnection.Conn == conn
	if isCurrent {
		deviceConnection.cancel()
	}
	deviceConnection.mu.Unlock()

	if !isCurrent {
		return false
	}

	if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
		_ = fmt.Errorf("interceptor - listenToDevice - websocket closed unexpectedly (writing to browser): %w", err)
	}

	return true
}

func (uc *UseCase) observeBrowserRead(deviceConnection *DeviceConnection, duration time.Duration) {
	kvmBrowserReadBlockSeconds.WithLabelValues(deviceConnection.Mode).Observe(duration.Seconds())

	if duration.Milliseconds() > SlowReceiveThreshold {
		uc.log.Debug("KVM_TIMING: Browser read blocked", "duration_ms", duration.Milliseconds(), "mode", deviceConnection.Mode)
	}
}

func (uc *UseCase) observeBrowserToDeviceSend(deviceConnection *DeviceConnection, duration time.Duration, size int) {
	kvmBrowserToDeviceSendSeconds.WithLabelValues(deviceConnection.Mode).Observe(duration.Seconds())

	if duration.Milliseconds() > SlowWriteThreshold {
		uc.log.Debug("KVM_TIMING: Browser to device send slow", "duration_ms", duration.Milliseconds(), "mode", deviceConnection.Mode, "bytes", size)
	}
}

func (uc *UseCase) ListenToBrowser(deviceConnection *DeviceConnection) {
	defer deviceConnection.stop()

	for {
		if deviceConnection.ctx.Err() != nil {
			return
		}

		deviceConnection.mu.Lock()
		conn := deviceConnection.Conn
		deviceConnection.mu.Unlock()

		readStart := time.Now()
		_, msg, err := conn.ReadMessage()

		uc.observeBrowserRead(deviceConnection, time.Since(readStart))

		if uc.handleBrowserReadError(deviceConnection, conn, err) {
			return
		}

		if err != nil {
			continue
		}

		uc.updateConnectionActivity(deviceConnection)
		uc.forwardBrowserMessage(deviceConnection, msg)
	}
}

func (uc *UseCase) handleBrowserReadError(deviceConnection *DeviceConnection, conn WebSocketConn, err error) bool {
	if err == nil {
		return false
	}

	deviceConnection.mu.Lock()

	currentConn := deviceConnection.Conn
	if currentConn == conn {
		deviceConnection.cancel()
	}
	deviceConnection.mu.Unlock()

	if currentConn != conn {
		return false
	}

	uc.log.Debug("KVM browser listener stopped", "guid", deviceConnection.Device.GUID, "error", err)

	if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
		_ = fmt.Errorf("interceptor - listenToBrowser - websocket closed unexpectedly (reading from browser): %w", err)
	}

	return true
}

func (uc *UseCase) forwardBrowserMessage(deviceConnection *DeviceConnection, msg []byte) {
	toSend := msg
	if !deviceConnection.Direct {
		toSend = processBrowserData(msg, &deviceConnection.Challenge)
	}

	if len(toSend) == 0 {
		return
	}

	start := time.Now()

	kvmBrowserPayloadBytes.WithLabelValues(deviceConnection.Mode).Observe(float64(len(toSend)))
	kvmBrowserToDeviceBytes.WithLabelValues(deviceConnection.Mode).Add(float64(len(toSend)))
	kvmBrowserToDeviceMessages.WithLabelValues(deviceConnection.Mode).Inc()

	err := uc.redirection.RedirectSend(deviceConnection.ctx, deviceConnection, toSend)
	uc.observeBrowserToDeviceSend(deviceConnection, time.Since(start), len(toSend))

	if err != nil {
		_ = fmt.Errorf("interceptor - listenToBrowser - error sending message to device: %w", err)

		deviceConnection.stop()
	}
}

func (uc *UseCase) MonitorConnectionHealth(deviceConnection *DeviceConnection, key string) {
	defer func() {
		// Clean up on exit
		deviceConnection.stop()
	}()

	for {
		select {
		case <-deviceConnection.ctx.Done():
			return
		case <-deviceConnection.healthTicker.C:
			deviceConnection.mu.Lock()

			expired := time.Since(deviceConnection.lastActivity) > InactivityTimeout
			if expired {
				deviceConnection.cancel()
			}
			deviceConnection.mu.Unlock()

			if expired {
				uc.redirMutex.Lock()
				if uc.redirConnections[key] == deviceConnection {
					delete(uc.redirConnections, key)
				}
				uc.redirMutex.Unlock()

				return
			}
		}
	}
}

func processBrowserData(msg []byte, challenge *client.AuthChallenge) []byte {
	switch msg[0] {
	case RedirectionCommandsStartRedirectionSession:
		return msg[0:8]
	case RedirectionCommandsEndRedirectionSession:
		return msg[0:4]
	case RedirectionCommandsAuthenticateSession:
		return handleAuthenticationSession(msg, challenge)
	default:
	}

	return nil
}

func processDeviceData(msg []byte, challenge *client.AuthChallenge) ([]byte, bool) {
	switch msg[0] {
	case RedirectionCommandsStartRedirectionSessionReply:
		return handleStartRedirectionSessionReply(msg), false
	case RedirectionCommandsAuthenticateSessionReply:
		return handleAuthenticateSessionReply(msg, challenge)
	default:
	}

	return nil, false
}

func handleStartRedirectionSessionReply(msg []byte) []byte {
	if len(msg) < RedirectionSessionReply {
		return []byte("")
	}

	if msg[1:2][0] == uint8(0) {
		if len(msg) < RedirectSessionLengthBytes {
			return []byte("")
		}

		oemLen := int(msg[12:13][0])
		if len(msg) < RedirectSessionLengthBytes+oemLen {
			return []byte("")
		}

		r := msg[0 : RedirectSessionLengthBytes+oemLen]

		return r
	}

	return []byte("")
}

func allZero(data []byte) bool {
	for _, b := range data {
		if b != 0 {
			return false
		}
	}

	return true
}

func handleAuthenticateSessionReply(msg []byte, challenge *client.AuthChallenge) ([]byte, bool) {
	if len(msg) < HeaderByteSize {
		return []byte(""), false
	}

	buf := bytes.NewReader(msg[1:HeaderByteSize])

	var authStatus, authType uint8

	var unknown uint16

	var num uint32

	_ = binary.Read(buf, binary.LittleEndian, &authStatus)
	_ = binary.Read(buf, binary.LittleEndian, &unknown)
	_ = binary.Read(buf, binary.LittleEndian, &authType)
	_ = binary.Read(buf, binary.LittleEndian, &num)

	if len(msg) < HeaderByteSize+int(num) {
		return []byte(""), false
	}

	if authType == AuthenticationTypeDigest && authStatus == AuthenticationStatusFail {
		var realmLength, nonceLength, qopLength uint8

		buf2 := bytes.NewReader(msg[9:])

		_ = binary.Read(buf2, binary.LittleEndian, &realmLength)

		realm := make([]byte, realmLength)
		_ = binary.Read(buf2, binary.LittleEndian, &realm)
		_ = binary.Read(buf2, binary.LittleEndian, &nonceLength)

		nonce := make([]byte, nonceLength)
		_ = binary.Read(buf2, binary.LittleEndian, &nonce)

		_ = binary.Read(buf2, binary.LittleEndian, &qopLength)

		qop := make([]byte, qopLength)
		_ = binary.Read(buf2, binary.LittleEndian, &qop)

		challenge.Realm = string(realm)
		challenge.Nonce = string(nonce)
		challenge.Qop = string(qop)
	} else if authType != AuthenticationTypeQuery && authStatus == AuthenticationStatusSuccess {
		// Intel AMT relayed that authentication was successful, go to direct relay mode in both directions.
		return msg, true
	}

	return msg, false
}

func RandomValueHex(length int) (string, error) {
	divideByHalf := 2
	n := (length + 1) / divideByHalf // Calculate the number of bytes needed

	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err // Return the error if random byte generation fails
	}

	hexStr := hex.EncodeToString(b) // Convert bytes to a hexadecimal string

	return hexStr[:length], nil // Slice the string to the desired length and return it
}

// Helper function to write length and bytes.
func writeField(buf io.Writer, field string) error {
	// Check for potential overflow
	var fieldLen uint8
	if len(field) <= math.MaxUint8 {
		fieldLen = uint8(len(field)) //nolint:gosec // Ignore potential overflow here as overflow validated earlier in code
	} else {
		return ErrLengthLimit
	}

	if err := binary.Write(buf, binary.BigEndian, fieldLen); err != nil {
		return err
	}

	if err := binary.Write(buf, binary.BigEndian, []byte(field)); err != nil {
		return err
	}

	return nil
}

func handleAuthenticationSession(msg []byte, challenge *client.AuthChallenge) []byte {
	if len(msg) < HeaderByteSize {
		return []byte("")
	}

	if len(msg) == 9 && allZero(msg[1:]) {
		return msg
	}

	return processAuthChallenge(msg[1:9], challenge)
}

func processAuthChallenge(data []byte, challenge *client.AuthChallenge) []byte {
	buf := bytes.NewReader(data)

	var status uint8

	var unknown uint16

	var authType uint8

	if err := readBinaryData(buf, &status, &unknown, &authType); err != nil {
		log.Printf("Error reading binary data: %v", err)

		return nil
	}

	if authType == AuthenticationTypeDigest {
		return handleDigestAuthentication(challenge)
	}

	return []byte("")
}

func readBinaryData(buf *bytes.Reader, status *uint8, unknown *uint16, authType *uint8) error {
	if err := binary.Read(buf, binary.BigEndian, status); err != nil {
		return err
	}

	if err := binary.Read(buf, binary.BigEndian, unknown); err != nil {
		return err
	}

	return binary.Read(buf, binary.BigEndian, authType)
}

func handleDigestAuthentication(challenge *client.AuthChallenge) []byte {
	if challenge.Realm != "" {
		cnonce, err := generateCNonce(challenge)
		if err != nil {
			log.Printf("Error generating CNonce: %v", err)

			return nil
		}

		challenge.CNonce = cnonce
		response := computeDigestResponse(challenge)

		return buildAuthReply(challenge, response)
	}

	return generateEmptyAuth(challenge, "/RedirectionService")
}

func generateCNonce(challenge *client.AuthChallenge) (string, error) {
	randomByteCount := 10

	cnonce, err := RandomValueHex(randomByteCount)
	if err != nil { //nolint:wsl // ignoring cuddle assignment rule for this line due to linter conflicts
		return "", err
	}

	challenge.NonceCount++

	return cnonce, nil
}

func computeDigestResponse(challenge *client.AuthChallenge) string {
	nonceData := challenge.GetFormattedNonceData(challenge.Nonce)

	return challenge.ComputeDigestHash("POST", "/RedirectionService", nonceData)
}

func buildAuthReply(challenge *client.AuthChallenge, response string) []byte {
	var replyBuf bytes.Buffer

	if err := writeHeader(&replyBuf); err != nil {
		log.Printf("Error writing header: %v", err)

		return nil
	}

	if err := writeLength(&replyBuf, challenge, response); err != nil {
		log.Printf("Error writing length: %v", err)

		return nil
	}

	if err := writeFields(&replyBuf, challenge, response); err != nil {
		log.Printf("Error writing fields: %v", err)

		return nil
	}

	return replyBuf.Bytes()
}

func writeHeader(buf *bytes.Buffer) error {
	return binary.Write(buf, binary.BigEndian, [5]byte{0x13, 0x00, 0x00, 0x00, 0x04})
}

var ErrLengthLimit = errors.New("calculated length exceeds uint32 limit")

func writeLength(buf *bytes.Buffer, challenge *client.AuthChallenge, response string) error {
	totalLength := len(challenge.Username) + len(challenge.Realm) + len(challenge.Nonce) + len("/RedirectionService") +
		len(challenge.CNonce) + len(fmt.Sprintf("%08x", challenge.NonceCount)) + len(response) + len(challenge.Qop) +
		ContentLengthPadding

	if totalLength > math.MaxUint32 {
		return ErrLengthLimit // If total length is too large, throws an error and stops here
	}

	length := uint32(totalLength)

	return binary.Write(buf, binary.LittleEndian, length)
}

func writeFields(buf *bytes.Buffer, challenge *client.AuthChallenge, response string) error {
	if err := writeField(buf, challenge.Username); err != nil {
		return err
	}

	if err := writeField(buf, challenge.Realm); err != nil {
		return err
	}

	if err := writeField(buf, challenge.Nonce); err != nil {
		return err
	}

	if err := writeField(buf, "/RedirectionService"); err != nil {
		return err
	}

	if err := writeField(buf, challenge.CNonce); err != nil {
		return err
	}

	if err := writeField(buf, fmt.Sprintf("%08x", challenge.NonceCount)); err != nil {
		return err
	}

	if err := writeField(buf, response); err != nil {
		return err
	}

	return writeField(buf, challenge.Qop)
}

func generateEmptyAuth(challenge *client.AuthChallenge, authURL string) []byte {
	var buf bytes.Buffer

	lenChallengeUsername := uint8(0)
	lenAuthURL := uint8(0)

	// If challenge has values that will cause overflow, stop them here
	lenChallengeUsername = uint8(len(challenge.Username)) //nolint:gosec // Ignore potential integer overflow here as overflow is being validated
	lenAuthURL = uint8(len(authURL))                      //nolint:gosec // Ignore potential integer overflow here as overflow is being validated

	emptyAuth := emptyAuth{
		usernameLength: lenChallengeUsername, // Use calculated safe value
		authURLPadding: [2]byte{0x00, 0x00},
		authURLLength:  lenAuthURL, // Use calculated safe value
		endPadding:     [4]byte{0x00, 0x00, 0x00, 0x00},
	}

	copy(emptyAuth.username[:], challenge.Username)
	copy(emptyAuth.authURL[:], authURL)

	_ = binary.Write(&buf, binary.BigEndian, [5]byte{0x13, 0x00, 0x00, 0x00, 0x04})                           // header
	_ = binary.Write(&buf, binary.LittleEndian, uint32(lenChallengeUsername+lenAuthURL)+ContentLengthPadding) // flip flop endian for content length
	_ = binary.Write(&buf, binary.BigEndian, emptyAuth)

	return buf.Bytes()
}

type emptyAuth struct {
	usernameLength uint8
	username       [5]byte
	authURLPadding [2]byte
	authURLLength  uint8
	authURL        [19]byte
	endPadding     [4]byte
}
