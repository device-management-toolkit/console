//nolint:mnd // APF protocol message sizes are defined by the specification
package cira

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/apf"
	wsman2 "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"

	"github.com/device-management-toolkit/console/internal/usecase/devices"
	"github.com/device-management-toolkit/console/internal/usecase/devices/wsman"
	"github.com/device-management-toolkit/console/pkg/logger"
)

const (
	maxIdleTime           = 300 * time.Second
	port                  = "4433"
	readBufferSize        = 4096
	weakCipherSuiteCount  = 3
	keepAliveInterval     = 30
	keepAliveTimeout      = 90
	apfSessionTimeout     = 3 * time.Second
	ownershipWriteTimeout = 5 * time.Second
)

// ErrChannelOpenFailed is returned when an APF channel open request fails.
var ErrChannelOpenFailed = errors.New("channel open failed")

var ownershipLocks [64]sync.Mutex

func ownershipLock(deviceID string) *sync.Mutex {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(deviceID))

	return &ownershipLocks[hash.Sum32()%uint32(len(ownershipLocks))]
}

type Server struct {
	certificates tls.Certificate
	leafKeySize  int
	notify       chan error
	listener     net.Listener
	devices      devices.Feature
	log          logger.Interface
	instanceName string
	mu           sync.RWMutex
	shuttingDown bool
}

func NewServer(certFile, keyFile, instanceName string, d devices.Feature, l logger.Interface) (*Server, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(instanceName) == "" {
		hostname, err := os.Hostname()
		if err == nil && strings.TrimSpace(hostname) != "" {
			instanceName = hostname
		} else {
			instanceName = "console"
		}
	}

	s := &Server{
		certificates: cert,
		leafKeySize:  leafKeySize(cert.Leaf), // tls.LoadX509KeyPair sets Leaf
		notify:       make(chan error, 1),
		devices:      d,
		log:          l,
		instanceName: instanceName,
	}

	s.start()

	return s, nil
}

// leafKeySize returns the RSA modulus size of cert in bits, or 0 if cert is missing or is not an RSA certificate.
func leafKeySize(cert *x509.Certificate) int {
	if cert == nil {
		return 0
	}

	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || pub == nil || pub.N == nil {
		return 0
	}

	return pub.N.BitLen()
}

// keySizeLabel formats the served leaf size for logs.
func (s *Server) keySizeLabel() string {
	if s.leafKeySize > 0 {
		return fmt.Sprintf("%d-bit", s.leafKeySize)
	}

	return "unknown"
}

func (s *Server) start() {
	go func() {
		s.notify <- s.ListenAndServe()

		close(s.notify)
	}()
}

// Notify returns the error channel for server notifications.
func (s *Server) Notify() <-chan error {
	return s.notify
}

func (s *Server) ListenAndServe() error {
	config := &tls.Config{
		Certificates: []tls.Certificate{s.certificates},
		// No ClientAuth/ClientCAs: client certificates are never requested from AMT
		// devices — device authentication happens at the APF USERAUTH layer instead.
		MinVersion: tls.VersionTLS12,
	}

	defaultCipherSuites := tls.CipherSuites()
	config.CipherSuites = make([]uint16, 0, len(defaultCipherSuites)+weakCipherSuiteCount)

	for _, suite := range defaultCipherSuites {
		config.CipherSuites = append(config.CipherSuites, suite.ID)
	}
	// add the weak cipher suites for AMT device compatibility
	config.CipherSuites = append(
		config.CipherSuites,
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	)

	listener, err := tls.Listen("tcp", net.JoinHostPort("", port), config)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()

		_ = listener.Close()

		return net.ErrClosed
	}

	s.listener = listener
	s.mu.Unlock()

	s.log.Info("CIRA server running on port %s", port)

	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}

		go s.handleConnection(conn)
	}
}

// handshake completes the TLS handshake now, rather than on the first read, so the negotiated cipher is logged
// and a device that aborts it (e.g. AMT 12 refusing a 3072-bit server certificate) leaves a trace.
func (s *Server) handshake(conn *tls.Conn) bool {
	// Same bound the first read had, which used to run the handshake implicitly.
	ctx, cancel := context.WithTimeout(context.Background(), maxIdleTime)
	defer cancel()

	if err := conn.HandshakeContext(ctx); err != nil {
		s.logHandshakeFailure(conn, err)

		return false
	}

	state := conn.ConnectionState()

	// pkg/logger appends args instead of interpolating them, so the message is formatted here.
	s.log.Info(fmt.Sprintf(
		"CIRA TLS connection: device=%s, server certificate=%s, protocol=%s, cipher=%s",
		conn.RemoteAddr(), s.keySizeLabel(), tls.VersionName(state.Version), tls.CipherSuiteName(state.CipherSuite),
	))

	return true
}

// logHandshakeFailure warns with the TLS alert a device sent when it rejects the handshake. A bare TCP
// connect/close (port scan, load balancer health check) sends no alert and is only logged at debug.
func (s *Server) logHandshakeFailure(conn *tls.Conn, err error) {
	alertField := ""
	if code, description, ok := remoteAlert(err); ok {
		alertField = fmt.Sprintf(", alert=%d (%s)", code, description)
	}

	message := fmt.Sprintf("CIRA TLS handshake failed: device=%s, server certificate=%s%s, error=%v",
		conn.RemoteAddr(), s.keySizeLabel(), alertField, err)

	if errors.Is(err, io.EOF) || isConnReset(err) {
		s.log.Debug(message)

		return
	}

	s.log.Warn(message)
}

// remoteAlert returns the TLS alert (RFC 8446 section 6) the device sent to abort the handshake, e.g. 42 bad_certificate.
// crypto/tls reports it as a *net.OpError with Op "remote error" wrapping its unexported uint8 alert type.
func remoteAlert(err error) (code uint8, description string, ok bool) {
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Op != "remote error" || opErr.Err == nil {
		return 0, "", false
	}

	value := reflect.ValueOf(opErr.Err)
	if value.Kind() != reflect.Uint8 {
		return 0, "", false
	}

	return uint8(value.Uint()), strings.TrimPrefix(opErr.Err.Error(), "tls: "), true //nolint:gosec // G115: Kind is checked to be Uint8 above, so the value fits
}

type connectionContext struct {
	conn          net.Conn
	tlsConn       *tls.Conn
	handler       *APFHandler
	processor     *apf.Processor
	session       *apf.Session
	authenticated bool
	device        *wsman.ConnectionEntry
	instanceName  string
	server        *Server
	devices       devices.Feature
	log           logger.Interface
}

func (s *Server) handleConnection(conn net.Conn) {
	defer conn.Close()

	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		s.log.Error("Failed to cast connection to TLS connection")

		return
	}

	s.log.Debug(fmt.Sprintf("New TLS connection from %s", conn.RemoteAddr()))

	if !s.handshake(tlsConn) {
		return
	}

	ctx := &connectionContext{
		conn:         conn,
		tlsConn:      tlsConn,
		handler:      NewAPFHandler(s.devices, s.log),
		devices:      s.devices,
		instanceName: s.instanceName,
		server:       s,
		session: &apf.Session{
			Timer: time.NewTimer(apfSessionTimeout),
		},
		log: s.log,
	}
	ctx.processor = apf.NewProcessor(ctx.handler)

	defer ctx.cleanup()

	s.processConnection(ctx)
}

func (ctx *connectionContext) resolveInstanceName() string {
	if strings.TrimSpace(ctx.instanceName) != "" {
		return ctx.instanceName
	}

	hostname, err := os.Hostname()
	if err == nil && strings.TrimSpace(hostname) != "" {
		return hostname
	}

	return "console"
}

func (ctx *connectionContext) cleanup() {
	deviceID := ctx.handler.DeviceID()
	if ctx.authenticated && deviceID != "" {
		ctx.clearOwnership(deviceID)
	}

	ctx.stopSessionTimer()
}

func (ctx *connectionContext) clearOwnership(deviceID string) {
	lock := ownershipLock(deviceID)
	lock.Lock()
	defer lock.Unlock()

	current := wsman.GetConnectionEntry(deviceID)
	if ctx.device != nil && current != nil && current != ctx.device {
		return
	}

	instanceName := ctx.resolveInstanceName()

	ownershipCtx, cancel := ownershipContext()
	if err := ctx.devices.ClearConnectionInstance(ownershipCtx, deviceID, instanceName); err != nil {
		ctx.log.Error("Failed to clear device ownership for device %s: %v", deviceID, err)
	}

	cancel()

	if ctx.device == nil {
		wsman.RemoveConnection(deviceID)

		return
	}

	wsman.RemoveConnectionIfCurrent(deviceID, ctx.device)
}

func (ctx *connectionContext) stopSessionTimer() {
	if ctx.session == nil || ctx.session.Timer == nil {
		return
	}

	if ctx.session.Timer.Stop() {
		return
	}

	select {
	case <-ctx.session.Timer.C:
	default:
	}
}

func (s *Server) processConnection(ctx *connectionContext) {
	for {
		if shouldReturn := ctx.processNextMessage(); shouldReturn {
			return
		}
	}
}

// processNextMessage handles the next message from the connection.
// Returns true if the connection should be closed.
func (ctx *connectionContext) processNextMessage() (shouldReturn bool) {
	if err := ctx.conn.SetDeadline(time.Now().Add(maxIdleTime)); err != nil {
		ctx.log.Error("Failed to set deadline: %v", err)

		return true
	}

	data, err := ctx.readData()
	if err != nil {
		return true
	}

	messageType := ctx.getMessageType(data)

	// Route APF channel messages to registered channels
	if ctx.authenticated && ctx.device != nil && ctx.handleAPFChannelMessage(messageType, data) {
		return false // Message was handled by channel routing, continue loop
	}

	response := ctx.processor.Process(data, ctx.session)

	if !ctx.handleAuthFlow(messageType, response) {
		return true
	}

	if err := ctx.writeResponse(response); err != nil {
		return true
	}

	if err := ctx.sendKeepAliveIfNeeded(messageType); err != nil {
		ctx.log.Error("Keep-alive failed for device %s: %v", ctx.handler.DeviceID(), err)

		return true
	}

	ctx.updateLastSeenIfKeepAlive(messageType)

	return false
}

func (ctx *connectionContext) updateLastSeenIfKeepAlive(messageType byte) {
	if !ctx.authenticated || messageType != apf.APF_KEEPALIVE_REQUEST {
		return
	}

	deviceID := ctx.handler.DeviceID()

	if err := ctx.devices.UpdateLastSeen(context.Background(), deviceID); err != nil {
		ctx.log.Error("Failed to update last seen for device %s: %v", deviceID, err)
	}
}

func (ctx *connectionContext) readData() ([]byte, error) {
	buf := make([]byte, readBufferSize)

	n, err := ctx.tlsConn.Read(buf)
	if err != nil && n == 0 {
		deviceID := ctx.handler.DeviceID()
		if errors.Is(err, net.ErrClosed) {
			ctx.log.Info("Connection closed for device %s", deviceID)
		} else {
			ctx.log.Warn("Read error for device %s: %v", deviceID, err)
		}

		return nil, err
	}

	data := buf[:n]
	ctx.log.Debug("Received data from device", "device_id", ctx.handler.DeviceID(), "bytes_received", len(data))

	return data, nil
}

func (ctx *connectionContext) getMessageType(data []byte) byte {
	if len(data) > 0 {
		return data[0]
	}

	return 0
}

func (ctx *connectionContext) handleAuthFlow(messageType byte, response bytes.Buffer) bool {
	if messageType != apf.APF_USERAUTH_REQUEST || ctx.authenticated {
		return true
	}

	responseBytes := response.Bytes()
	if len(responseBytes) > 0 && responseBytes[0] == apf.APF_USERAUTH_SUCCESS {
		return ctx.registerDevice()
	}

	// Authentication failed - send response and close connection
	_, _ = ctx.conn.Write(responseBytes)

	ctx.log.Warn("Authentication failed for device, closing connection")

	return false
}

func (ctx *connectionContext) registerDevice() bool {
	deviceID := ctx.handler.DeviceID()
	lock := ownershipLock(deviceID)
	lock.Lock()
	defer lock.Unlock()

	if ctx.server != nil {
		ctx.server.mu.RLock()
		defer ctx.server.mu.RUnlock()

		if ctx.server.shuttingDown {
			return false
		}
	}

	ownershipCtx, cancel := ownershipContext()
	if err := ctx.devices.SetConnectionInstance(ownershipCtx, deviceID, ctx.resolveInstanceName()); err != nil {
		ctx.log.Error("Failed to update device ownership for device %s: %v", deviceID, err)

		cancel()

		return false
	}

	cancel()

	ctx.authenticated = true

	ctx.device = &wsman.ConnectionEntry{
		IsCIRA:        true,
		Conny:         ctx.conn,
		Timer:         time.NewTimer(maxIdleTime),
		WsmanMessages: wsman2.NewMessages(client.Parameters{}),
	}

	wsman.SetConnectionEntry(deviceID, ctx.device)

	ctx.log.Info("Device authenticated and registered", "device_id", deviceID)

	return true
}

func (ctx *connectionContext) writeResponse(response bytes.Buffer) error {
	if _, err := ctx.conn.Write(response.Bytes()); err != nil {
		ctx.log.Error("Write error for device %s: %v", ctx.handler.DeviceID(), err)

		return err
	}

	return nil
}

func (ctx *connectionContext) sendKeepAliveIfNeeded(messageType byte) error {
	if !ctx.authenticated || messageType != apf.APF_GLOBAL_REQUEST || !ctx.handler.ShouldSendKeepAlive() {
		return nil
	}

	var binBuf bytes.Buffer

	keepAliveOptionsRequest := apf.KeepAliveOptionsRequest(keepAliveInterval, keepAliveTimeout)

	if err := binary.Write(&binBuf, binary.BigEndian, keepAliveOptionsRequest); err != nil {
		ctx.log.Error("Error creating keep-alive request: %v", err)

		return nil // Continue processing, don't break connection
	}

	if _, err := ctx.conn.Write(binBuf.Bytes()); err != nil {
		ctx.log.Error("Error sending keep-alive request: %v", err)

		return err
	}

	ctx.log.Debug("Sent keep-alive options request for device %s", ctx.handler.DeviceID())

	return nil
}

// handleAPFChannelMessage routes APF channel messages to registered channels.
// Returns true if the message was handled by channel routing.
func (ctx *connectionContext) handleAPFChannelMessage(messageType byte, data []byte) bool {
	switch messageType {
	case apf.APF_CHANNEL_OPEN_CONFIRMATION:
		return ctx.handleChannelOpenConfirmation(data)
	case apf.APF_CHANNEL_OPEN_FAILURE:
		return ctx.handleChannelOpenFailure(data)
	case apf.APF_CHANNEL_DATA:
		return ctx.handleChannelData(data)
	case apf.APF_CHANNEL_WINDOW_ADJUST:
		return ctx.handleChannelWindowAdjust(data)
	case apf.APF_CHANNEL_CLOSE:
		return ctx.handleChannelClose(data)
	default:
		return false
	}
}

func (ctx *connectionContext) handleChannelOpenConfirmation(data []byte) bool {
	if len(data) < 17 {
		return false
	}

	// Parse: [type(1)][recipient(4)][sender(4)][window(4)][reserved(4)]
	recipientChannel := binary.BigEndian.Uint32(data[1:5])
	senderChannel := binary.BigEndian.Uint32(data[5:9])
	initialWindow := binary.BigEndian.Uint32(data[9:13])

	if ctx.device == nil {
		return false
	}

	channel := ctx.device.GetAPFChannel(recipientChannel)
	if channel == nil {
		ctx.log.Debug("No registered channel for recipient %d", recipientChannel)

		return false
	}

	// Use thread-safe setters
	channel.SetRecipientChannel(senderChannel)
	channel.SetTXWindow(initialWindow)

	// Signal success
	channel.SignalOpen(nil)

	ctx.log.Debug("APF channel opened: our=%d, device=%d, window=%d",
		channel.GetSenderChannel(), channel.GetRecipientChannel(), channel.GetTXWindow())

	return true
}

func (ctx *connectionContext) handleChannelOpenFailure(data []byte) bool {
	if len(data) < 9 {
		return false
	}

	recipientChannel := binary.BigEndian.Uint32(data[1:5])
	reasonCode := binary.BigEndian.Uint32(data[5:9])

	channel := ctx.device.GetAPFChannel(recipientChannel)
	if channel == nil {
		return false
	}

	// Signal failure
	channel.SignalOpen(fmt.Errorf("%w: reason code %d", ErrChannelOpenFailed, reasonCode))

	ctx.device.UnregisterAPFChannel(recipientChannel)

	return true
}

func (ctx *connectionContext) handleChannelData(data []byte) bool {
	if len(data) < 9 {
		return false
	}

	// recipientChannel in the message is OUR sender channel ID
	ourChannel := binary.BigEndian.Uint32(data[1:5])
	dataLen := binary.BigEndian.Uint32(data[5:9])

	if len(data) < int(9+dataLen) {
		return false
	}

	if ctx.device == nil {
		return false
	}

	channelData := data[9 : 9+dataLen]

	// Look up by our sender channel ID (not by recipient)
	channel := ctx.device.GetAPFChannel(ourChannel)
	if channel == nil {
		return false
	}

	// Send data to the channel
	channel.SendData(channelData)

	return true
}

func (ctx *connectionContext) handleChannelWindowAdjust(data []byte) bool {
	if len(data) < 9 {
		return false
	}

	// recipientChannel in the message is OUR sender channel ID
	ourChannel := binary.BigEndian.Uint32(data[1:5])
	bytesToAdd := binary.BigEndian.Uint32(data[5:9])

	if ctx.device == nil {
		return false
	}

	// Look up by our sender channel ID (not by recipient)
	channel := ctx.device.GetAPFChannel(ourChannel)
	if channel == nil {
		return false
	}

	// Send window adjust to the channel
	channel.SendWindowAdjust(bytesToAdd)

	return true
}

func (ctx *connectionContext) handleChannelClose(data []byte) bool {
	if len(data) < 5 {
		return false
	}

	// recipientChannel in the message is OUR sender channel ID
	ourChannel := binary.BigEndian.Uint32(data[1:5])

	// Look up by our sender channel ID (not by recipient)
	channel := ctx.device.GetAPFChannel(ourChannel)
	if channel == nil {
		return false
	}

	ctx.log.Info("AMT closed APF channel", "device_id", ctx.handler.DeviceID(), "channel_id", ourChannel)
	ctx.device.UnregisterAPFChannel(ourChannel)

	return true
}

// Shutdown gracefully shuts down the CIRA server.
func (s *Server) Shutdown() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.shuttingDown {
		return nil
	}

	s.shuttingDown = true

	var listenerErr error
	if s.listener != nil {
		listenerErr = s.listener.Close()
	}

	if s.listener != nil && s.instanceName != "" {
		ownershipCtx, cancel := ownershipContext()
		if err := s.devices.ClearInstanceStatus(ownershipCtx, s.instanceName); err != nil {
			s.log.Error("Failed to clear Console instance ownership: %v", err)

			cancel()

			return errors.Join(listenerErr, err)
		}

		cancel()
	}

	return listenerErr
}

func ownershipContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), ownershipWriteTimeout)
}
