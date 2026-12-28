package wsman

import (
	"context"
	gotls "crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/security"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman"
	amtAlarmClock "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/alarmclock"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/auditlog"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/authorization"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/boot"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/environmentdetection"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/ethernetport"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/general"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/ieee8021x"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/kerberos"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/managementpresence"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/messagelog"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/mps"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/publickey"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/publicprivate"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/redirection"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/remoteaccess"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/setupandconfiguration"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/timesynchronization"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/tls"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/userinitiatedconnection"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/amt/wifiportconfiguration"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/bios"
	cimBoot "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/boot"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/card"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/chassis"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/chip"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/computer"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/concrete"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/credential"
	cimIEEE8021x "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/ieee8021x"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/kvm"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/mediaaccess"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/models"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/physical"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/power"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/processor"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/service"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/software"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/system"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/wifi"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"
	ipsAlarmClock "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/alarmclock"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/hostbasedsetup"
	ipsIEEE8021x "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/ieee8021x"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/kvmredirection"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/optin"
	ipspower "github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/power"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/ips/screensetting"

	"github.com/device-management-toolkit/console/config"
	"github.com/device-management-toolkit/console/internal/entity"
	"github.com/device-management-toolkit/console/internal/entity/dto/v1"
	"github.com/device-management-toolkit/console/pkg/consoleerrors"
	"github.com/device-management-toolkit/console/pkg/logger"
)

const (
	deviceCallBuffer = 100
	maxReadRecords   = 390

	// The queued closure is sub-millisecond now that the authentication wait
	// runs on the caller's goroutine, so logging every one of them would bury
	// the case worth seeing: the Worker being held after all.
	workerStallThreshold = 20 * time.Millisecond
)

var (
	connections         = make(map[string]*ConnectionEntry)
	connectionsMu       sync.RWMutex
	waitForAuthTickTime = 1 * time.Second
	queueTickTime       = 500 * time.Millisecond
	expireAfter         = 90 * time.Second                    // expire the stored connection after 90 seconds
	waitForAuth         = 30 * time.Second                    // wait for 30 seconds for the connection to authenticate, prevents multiple api calls trying to auth at the same time
	requestQueue        = make(chan func(), deviceCallBuffer) // Buffered channel to queue requests
	shutdownSignal      = make(chan struct{})

	// ErrCIRADeviceNotConnected is returned when a CIRA device is not connected or not found.
	ErrCIRADeviceNotConnected = errors.New("CIRA device not connected/not found")
	// ErrInvalidAMTUUID is returned when AMT answers GetUuid with something
	// other than a 16-byte UUID.
	ErrInvalidAMTUUID = errors.New("the device did not return a valid AMT UUID")
	// ErrNoWiFiPort is returned when no WiFi interface is found on the device.
	ErrNoWiFiPort = errors.New("no WiFi interface found (InstanceID == Intel(r) AMT Ethernet Port Settings 1)")

	ErrCancelled = dto.CanceledError{Console: consoleerrors.CreateConsoleError("WsmanMessages")}
)

type ConnectionEntry struct {
	WsmanMessages wsman.Messages
	IsCIRA        bool
	Conny         net.Conn
	Timer         *time.Timer

	// APF channel management for CIRA connections (uses types from go-wsman-messages)
	APFChannelStore *client.APFChannelStore
	apfOnce         sync.Once
}

type GoWSMANMessages struct {
	log              logger.Interface
	safeRequirements security.Cryptor
}

func NewGoWSMANMessages(log logger.Interface, safeRequirements security.Cryptor) *GoWSMANMessages {
	return &GoWSMANMessages{
		log:              log,
		safeRequirements: safeRequirements,
	}
}

func (g GoWSMANMessages) DestroyWsmanClient(device dto.Device) {
	destroyWsmanClientEntry(device.GUID, GetConnectionEntry(device.GUID))
}

func destroyWsmanClientEntry(guid string, entry *ConnectionEntry) {
	if entry == nil {
		return
	}

	// CIRA entries are owned by the TCP tunnel and re-registered only on a fresh
	// APF auth. Removing here would orphan the live socket — the device sees no
	// error and never reconnects, but every SetupWsmanClient returns not-connected.
	if entry.IsCIRA {
		return
	}

	entry.Timer.Stop()
	RemoveConnectionIfCurrent(guid, entry)
}

func (g GoWSMANMessages) Worker() {
	for {
		select {
		case request := <-requestQueue:
			start := time.Now()

			request()

			// The closure must never block: anything slow (the authentication
			// wait) is handed back to the caller instead. Only report a request
			// that held the Worker anyway, or that left work queued behind it.
			if held := time.Since(start); held >= workerStallThreshold || len(requestQueue) > 0 {
				g.log.Debug(fmt.Sprintf("WSMAN_QUEUE: request held the worker for %s, %d still queued", held, len(requestQueue)))
			}

			time.Sleep(queueTickTime)
		case <-shutdownSignal:
			return
		}
	}
}

// setupResult carries the connection entry off the Worker goroutine. awaitAuth
// is non-nil when the entry still has to finish authenticating; the caller runs
// it on its own goroutine so the Worker is free for the next device.
type setupResult struct {
	entry     *ConnectionEntry
	awaitAuth func(context.Context) (*ConnectionEntry, error)
}

func (g GoWSMANMessages) SetupWsmanClient(ctx context.Context, device entity.Device, isRedirection, logAMTMessages bool) (Management, error) {
	resultChan := make(chan setupResult, 1)
	errChan := make(chan error, 1)
	// Queue the request
	requestQueue <- func() {
		decryptedPassword, err := g.safeRequirements.Decrypt(device.Password)
		if err != nil {
			errChan <- err

			return
		}

		device.Password = decryptedPassword

		if device.MPSUsername != "" {
			connection, err := ciraTunnel(device.GUID)
			if err != nil {
				errChan <- err

				return
			}

			cp := client.Parameters{
				Target:            device.GUID, // Use GUID as Host for CIRA connections
				IsRedirection:     false,
				Username:          device.Username,
				Password:          device.Password,
				SelfSignedAllowed: true,
				UseDigest:         true,
				LogAMTMessages:    logAMTMessages,
				IsCIRA:            true,
				CIRAManager:       connection,
			}

			connection.WsmanMessages = wsman.NewMessages(cp)
			resultChan <- setupResult{entry: connection}

			return
		}

		entry, awaitAuth := g.setupWsmanClientInternal(device, isRedirection, logAMTMessages)
		resultChan <- setupResult{entry: entry, awaitAuth: awaitAuth}
	}

	select {
	case err := <-errChan:
		return nil, err
	case result := <-resultChan:
		if result.awaitAuth != nil {
			entry, err := result.awaitAuth(ctx)
			if err != nil {
				return nil, err
			}

			return entry, nil
		}

		return result.entry, nil
	case <-ctx.Done():
		return nil, ErrCancelled.Wrap("SetupWsmanClient", "ctx.Done", ctx.Err())
	}
}

// ciraTunnel returns the CIRA tunnel cached for the device. Only a CIRA entry is a tunnel: a direct
// connection cached from before the device was given the CIRA profile has no network connection to
// write to, and using it as one panics on the first write.
func ciraTunnel(guid string) (*ConnectionEntry, error) {
	if !HasConnections() {
		return nil, ErrCIRADeviceNotConnected
	}

	connection := GetConnectionEntry(guid)
	if connection == nil || !connection.IsCIRA {
		return nil, ErrCIRADeviceNotConnected
	}

	return connection, nil
}

func (g GoWSMANMessages) setupWsmanClientInternal(device entity.Device, isRedirection, logAMTMessages bool) (conn *ConnectionEntry, awaitAuth func(context.Context) (*ConnectionEntry, error)) {
	clientParams := client.Parameters{
		Target:                    device.Hostname,
		Username:                  device.Username,
		Password:                  device.Password,
		UseDigest:                 true,
		UseTLS:                    device.UseTLS,
		SelfSignedAllowed:         device.AllowSelfSigned,
		LogAMTMessages:            logAMTMessages,
		IsRedirection:             isRedirection,
		AllowInsecureCipherSuites: config.ConsoleConfig.AllowInsecureCiphers,
	}

	if device.CertHash != nil && *device.CertHash != "" {
		clientParams.PinnedCert = *device.CertHash
	}

	if entry := GetConnectionEntry(device.GUID); entry != nil {
		if !entry.IsCIRA && entry.WsmanMessages.Client.IsAuthenticated() {
			entry.Timer.Stop() // Stop the previous timer
			entry.Timer = expiryTimer(device.GUID, entry)

			return entry, nil
		} else if entry.IsCIRA {
			entry.WsmanMessages = wsman.NewMessages(clientParams)

			return entry, nil
		}

		// Hand the wait back to the caller instead of running it here. Capture
		// the client now, on the Worker goroutine: entry.WsmanMessages is
		// assigned without a lock elsewhere, so the caller must not re-read it.
		pending := entry.WsmanMessages.Client

		// The one line that evidences the handoff: paired with WSMAN_QUEUE
		// reporting a sub-millisecond hold, it shows the device is being waited
		// on without the Worker being held for it.
		g.log.Debug("WSMAN_SETUP: cached connection not authenticated yet, deferring the wait to the caller for guid " + device.GUID)

		return entry, func(ctx context.Context) (*ConnectionEntry, error) {
			return waitForAuthentication(ctx, device.GUID, entry, pending, clientParams)
		}
	}

	newEntry := newExpiringEntry(device.GUID, clientParams)
	newEntry.WsmanMessages.Client.IsAuthenticated()

	cached, requestEntry := publishDirectConnection(device.GUID, newEntry)
	if cached != newEntry {
		newEntry.Timer.Stop()
	}

	return requestEntry, nil
}

// waitForAuthentication polls until an in-flight request finishes the device
// handshake, falling back to a fresh client if it never does. It runs on the
// caller's goroutine rather than inside the queued closure, so a device that is
// slow to authenticate no longer delays every other device's setup (#1247).
func waitForAuthentication(ctx context.Context, guid string, entry *ConnectionEntry, pending client.WSMan, clientParams client.Parameters) (*ConnectionEntry, error) {
	ticker := time.NewTicker(waitForAuthTickTime)
	defer ticker.Stop()

	timeout := time.After(waitForAuth)

	for {
		select {
		case <-ticker.C:
			if pending.IsAuthenticated() {
				return entry, nil
			}
		case <-timeout:
			newEntry := newExpiringEntry(guid, clientParams)

			cached := replaceConnectionEntry(guid, entry, newEntry)
			if cached != newEntry {
				// Another waiter replaced the entry first; ours was never cached.
				newEntry.Timer.Stop()
			}

			return cached, nil
		case <-ctx.Done():
			return nil, ErrCancelled.Wrap("SetupWsmanClient", "ctx.Done", ctx.Err())
		}
	}
}

// newExpiringEntry builds a direct connection entry that expires on its own.
func newExpiringEntry(guid string, clientParams client.Parameters) *ConnectionEntry {
	entry := &ConnectionEntry{WsmanMessages: wsman.NewMessages(clientParams)}
	entry.Timer = expiryTimer(guid, entry)

	return entry
}

// expiryTimer removes entry from the cache after expireAfter, and only that
// entry: a connection cached for the device since then (the device connected
// over CIRA, or the entry was replaced) is left alone.
func expiryTimer(guid string, entry *ConnectionEntry) *time.Timer {
	return time.AfterFunc(expireAfter, func() {
		RemoveConnectionIfCurrent(guid, entry)
	})
}

// RemoveConnectionIfCurrent removes guid only if it still points to currentEntry.
func RemoveConnectionIfCurrent(guid string, currentEntry *ConnectionEntry) bool {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	entry, ok := connections[guid]
	if !ok || entry != currentEntry {
		return false
	}

	delete(connections, guid)

	return true
}

// RemoveConnection safely deletes a connection entry from the global map.
func RemoveConnection(guid string) {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	delete(connections, guid)
}

// GetConnectionEntry safely retrieves a connection entry from the global map.
func GetConnectionEntry(guid string) *ConnectionEntry {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()

	return connections[guid]
}

// SetConnectionEntry safely stores a connection entry in the global map.
func SetConnectionEntry(guid string, entry *ConnectionEntry) {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	connections[guid] = entry
}

func publishDirectConnection(guid string, entry *ConnectionEntry) (cached, request *ConnectionEntry) {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	if current := connections[guid]; current != nil {
		return current, entry
	}

	connections[guid] = entry

	return entry, entry
}

// replaceConnectionEntry swaps stale for replacement under the map lock and
// returns the entry that is actually cached. Waiters on the same unauthenticated
// device all time out together; the first one installs its entry and the rest
// get it back, so a burst of requests shares one client instead of each caching
// its own.
func replaceConnectionEntry(guid string, stale, replacement *ConnectionEntry) *ConnectionEntry {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	if current, ok := connections[guid]; ok && current != stale {
		return current
	}

	connections[guid] = replacement

	return replacement
}

// HasConnections safely checks whether any connections exist.
func HasConnections() bool {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()

	return len(connections) > 0
}

func (c *ConnectionEntry) ensureAPFChannelStore() {
	c.apfOnce.Do(func() {
		c.APFChannelStore = client.NewAPFChannelStore(c.Conny)
	})
}

// RegisterAPFChannel creates and registers a new APF channel for this connection.
// Implements client.CIRAChannelManager interface.
func (c *ConnectionEntry) RegisterAPFChannel() client.CIRAChannel {
	c.ensureAPFChannelStore()

	return c.APFChannelStore.RegisterAPFChannel()
}

// GetConnection returns the underlying network connection for writes.
// Implements client.CIRAChannelManager interface.
func (c *ConnectionEntry) GetConnection() net.Conn {
	return c.Conny
}

// GetAPFChannel retrieves an APF channel by sender channel ID.
func (c *ConnectionEntry) GetAPFChannel(senderChannel uint32) *client.APFChannel {
	if c.APFChannelStore == nil {
		return nil
	}

	return c.APFChannelStore.GetChannel(senderChannel)
}

// UnregisterAPFChannel removes an APF channel from this connection.
func (c *ConnectionEntry) UnregisterAPFChannel(senderChannel uint32) {
	if c.APFChannelStore != nil {
		c.APFChannelStore.UnregisterAPFChannel(senderChannel)
	}
}

// WriteToConnection writes data to the underlying connection with serialized access.
// Implements client.CIRAChannelManager interface.
func (c *ConnectionEntry) WriteToConnection(data []byte) error {
	c.ensureAPFChannelStore()

	return c.APFChannelStore.WriteToConnection(data)
}

func (c *ConnectionEntry) GetAMTVersion() ([]software.SoftwareIdentity, error) {
	response, err := c.WsmanMessages.CIM.SoftwareIdentity.Enumerate()
	if err != nil {
		return []software.SoftwareIdentity{}, err
	}

	response, err = c.WsmanMessages.CIM.SoftwareIdentity.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return []software.SoftwareIdentity{}, err
	}

	return response.Body.PullResponse.SoftwareIdentityItems, nil
}

func (c *ConnectionEntry) GetSetupAndConfiguration() ([]setupandconfiguration.SetupAndConfigurationServiceResponse, error) {
	response, err := c.WsmanMessages.AMT.SetupAndConfigurationService.Enumerate()
	if err != nil {
		return []setupandconfiguration.SetupAndConfigurationServiceResponse{}, err
	}

	response, err = c.WsmanMessages.AMT.SetupAndConfigurationService.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return []setupandconfiguration.SetupAndConfigurationServiceResponse{}, err
	}

	return response.Body.PullResponse.SetupAndConfigurationServiceItems, nil
}

func (c *ConnectionEntry) GetDeviceCertificate() (*gotls.Certificate, error) {
	return c.WsmanMessages.Client.GetServerCertificate()
}

func (c *ConnectionEntry) RequestAMTRedirectionServiceStateChange(ider, sol bool) (redirection.RequestedState, int, error) {
	requestedState := redirection.DisableIDERAndSOL
	listenerEnabled := 0

	if ider {
		requestedState++
		listenerEnabled = 1
	}

	if sol {
		requestedState += 2
		listenerEnabled = 1
	}

	_, err := c.WsmanMessages.AMT.RedirectionService.RequestStateChange(requestedState)
	if err != nil {
		return 0, 0, err
	}

	return requestedState, listenerEnabled, nil
}

func (c *ConnectionEntry) GetKVMRedirection() (kvm.Response, error) {
	response, err := c.WsmanMessages.CIM.KVMRedirectionSAP.Get()
	if err != nil {
		return kvm.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) SetKVMRedirection(enable bool) (int, error) {
	requestedState := kvm.RedirectionSAPDisable
	listenerEnabled := 0

	if enable {
		requestedState = kvm.RedirectionSAPEnable
		listenerEnabled = 1
	}

	_, err := c.WsmanMessages.CIM.KVMRedirectionSAP.RequestStateChange(requestedState)
	if err != nil {
		return 0, err
	}

	return listenerEnabled, nil
}

func (c *ConnectionEntry) GetAlarmOccurrences() ([]ipsAlarmClock.AlarmClockOccurrence, error) {
	response, err := c.WsmanMessages.IPS.AlarmClockOccurrence.Enumerate()
	if err != nil {
		return []ipsAlarmClock.AlarmClockOccurrence{}, err
	}

	response, err = c.WsmanMessages.IPS.AlarmClockOccurrence.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return []ipsAlarmClock.AlarmClockOccurrence{}, err
	}

	return response.Body.PullResponse.Items, nil
}

func (c *ConnectionEntry) CreateAlarmOccurrences(name string, startTime time.Time, interval int, deleteOnCompletion bool) (amtAlarmClock.AddAlarmOutput, error) {
	alarmOccurrence := amtAlarmClock.AlarmClockOccurrence{
		InstanceID:         name,
		ElementName:        name,
		StartTime:          startTime,
		Interval:           interval,
		DeleteOnCompletion: deleteOnCompletion,
	}

	response, err := c.WsmanMessages.AMT.AlarmClockService.AddAlarm(alarmOccurrence)
	if err != nil {
		return amtAlarmClock.AddAlarmOutput{}, err
	}

	return response.Body.AddAlarmOutput, nil
}

func (c *ConnectionEntry) DeleteAlarmOccurrences(instanceID string) error {
	_, err := c.WsmanMessages.IPS.AlarmClockOccurrence.Delete(instanceID)
	if err != nil {
		return err
	}

	return nil
}

func (c *ConnectionEntry) hardwareGets() (GetHWResults, error) {
	results := GetHWResults{}

	var err error

	results.ChassisResult, err = c.WsmanMessages.CIM.Chassis.Get()
	if err != nil {
		return results, err
	}

	results.CardResult, err = c.WsmanMessages.CIM.Card.Get()
	if err != nil {
		return results, err
	}

	results.BiosResult, err = c.WsmanMessages.CIM.BIOSElement.Get()
	if err != nil {
		return results, err
	}

	return results, nil
}

func (c *ConnectionEntry) hardwarePulls() (PullHWResults, error) {
	results := PullHWResults{}

	var err error

	pmEnumerateResult, err := c.WsmanMessages.CIM.PhysicalMemory.Enumerate()
	if err != nil {
		return results, err
	}

	results.PhysicalMemoryResult, err = c.WsmanMessages.CIM.PhysicalMemory.Pull(pmEnumerateResult.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return results, err
	}

	chipEnumerateResult, err := c.WsmanMessages.CIM.Chip.Enumerate()
	if err != nil {
		return results, err
	}

	results.ChipResult, err = c.WsmanMessages.CIM.Chip.Pull(chipEnumerateResult.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return results, err
	}

	// Processor is fetched via Enumerate/Pull rather than Get: on some platforms
	// (e.g. AMT 21) the device reports zero CIM_Processor instances, and a
	// WS-Transfer Get against a resource with no instance faults with
	// b:DestinationUnreachable. Enumerate/Pull returns an empty set instead.
	processorEnumerateResult, err := c.WsmanMessages.CIM.Processor.Enumerate()
	if err != nil {
		return results, err
	}

	results.ProcessorResult, err = c.WsmanMessages.CIM.Processor.Pull(processorEnumerateResult.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return results, err
	}

	return results, nil
}

func (c *ConnectionEntry) GetHardwareInfo() (HWResults, error) {
	getHWResults, err := c.hardwareGets()
	if err != nil {
		return HWResults{}, err
	}

	pullHWResults, err := c.hardwarePulls()
	if err != nil {
		return HWResults{}, err
	}

	return HWResults{
		ChassisResult:        getHWResults.ChassisResult,
		ChipResult:           pullHWResults.ChipResult,
		CardResult:           getHWResults.CardResult,
		PhysicalMemoryResult: pullHWResults.PhysicalMemoryResult,
		BiosResult:           getHWResults.BiosResult,
		ProcessorResult:      pullHWResults.ProcessorResult,
	}, nil
}

type GetHWResults struct {
	ChassisResult chassis.Response
	CardResult    card.Response
	BiosResult    bios.Response
}
type PullHWResults struct {
	PhysicalMemoryResult physical.Response
	ChipResult           chip.Response
	ProcessorResult      processor.Response
}
type HWResults struct {
	ChassisResult        chassis.Response
	ChipResult           chip.Response
	CardResult           card.Response
	PhysicalMemoryResult physical.Response
	BiosResult           bios.Response
	ProcessorResult      processor.Response
}

type DiskResults struct {
	MediaAccessPullResult mediaaccess.Response
	PPPullResult          physical.Response
}

func (c *ConnectionEntry) GetDiskInfo() (DiskResults, error) {
	results := DiskResults{}

	var err error

	maEnumerateResult, err := c.WsmanMessages.CIM.MediaAccessDevice.Enumerate()
	if err != nil {
		return results, err
	}

	results.MediaAccessPullResult, err = c.WsmanMessages.CIM.MediaAccessDevice.Pull(maEnumerateResult.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return results, err
	}

	ppEnumerateResult, err := c.WsmanMessages.CIM.PhysicalPackage.Enumerate()
	if err != nil {
		return results, err
	}

	results.PPPullResult, err = c.WsmanMessages.CIM.PhysicalPackage.Pull(ppEnumerateResult.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return results, err
	}

	return results, nil
}

func (c *ConnectionEntry) GetPowerState() ([]service.CIM_AssociatedPowerManagementService, error) {
	response, err := c.WsmanMessages.CIM.ServiceAvailableToElement.Enumerate()
	if err != nil {
		return []service.CIM_AssociatedPowerManagementService{}, err
	}

	response, err = c.WsmanMessages.CIM.ServiceAvailableToElement.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return []service.CIM_AssociatedPowerManagementService{}, err
	}

	return response.Body.PullResponse.AssociatedPowerManagementService, nil
}

func (c *ConnectionEntry) GetOSPowerSavingState() (ipspower.OSPowerSavingState, error) {
	response, err := c.GetIPSPowerManagementService()
	if err != nil {
		return 0, err
	}

	return response.OSPowerSavingState, nil
}

func (c *ConnectionEntry) GetIPSPowerManagementService() (ipspower.PowerManagementService, error) {
	response, err := c.WsmanMessages.IPS.PowerManagementService.Get()
	if err != nil {
		return ipspower.PowerManagementService{}, err
	}

	return response.Body.GetResponse, nil
}

func (c *ConnectionEntry) RequestOSPowerSavingStateChange(newOSPowerStavingState ipspower.OSPowerSavingState) (ipspower.PowerActionResponse, error) {
	response, err := c.WsmanMessages.IPS.PowerManagementService.RequestOSPowerSavingStateChange(newOSPowerStavingState)
	if err != nil {
		return ipspower.PowerActionResponse{}, err
	}

	return response.Body.RequestOSPowerSavingStateChangeResponse, nil
}

func (c *ConnectionEntry) GetPowerCapabilities() (boot.BootCapabilitiesResponse, error) {
	response, err := c.WsmanMessages.AMT.BootCapabilities.Get()
	if err != nil {
		return boot.BootCapabilitiesResponse{}, err
	}

	return response.Body.BootCapabilitiesGetResponse, nil
}

func (c *ConnectionEntry) GetGeneralSettings() (interface{}, error) {
	response, err := c.WsmanMessages.AMT.GeneralSettings.Get()
	if err != nil {
		return nil, err
	}

	return response.Body.GetResponse, nil
}

func (c *ConnectionEntry) CancelUserConsentRequest() (optin.Response, error) {
	response, err := c.WsmanMessages.IPS.OptInService.CancelOptIn()
	if err != nil {
		return optin.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) GetUserConsentCode() (optin.Response, error) {
	response, err := c.WsmanMessages.IPS.OptInService.StartOptIn()
	if err != nil {
		return optin.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) SendConsentCode(code int) (optin.Response, error) {
	response, err := c.WsmanMessages.IPS.OptInService.SendOptInCode(code)
	if err != nil {
		return optin.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) GetBootData() (boot.BootSettingDataResponse, error) {
	bootSettingData, err := c.WsmanMessages.AMT.BootSettingData.Get()
	if err != nil {
		return boot.BootSettingDataResponse{}, err
	}

	return bootSettingData.Body.BootSettingDataGetResponse, nil
}

func (c *ConnectionEntry) SetBootData(data boot.BootSettingDataRequest) (interface{}, error) {
	bootSettingData, err := c.WsmanMessages.AMT.BootSettingData.Put(data)
	if err != nil {
		return nil, err
	}

	return bootSettingData.Body, nil
}

func (c *ConnectionEntry) GetBootService() (cimBoot.BootService, error) {
	bootService, err := c.WsmanMessages.CIM.BootService.Get()
	if err != nil {
		return cimBoot.BootService{}, err
	}

	return bootService.Body.ServiceGetResponse, nil
}

func (c *ConnectionEntry) BootServiceStateChange(requestedState int) (cimBoot.BootService, error) {
	bootService, err := c.WsmanMessages.CIM.BootService.RequestStateChange(requestedState)
	if err != nil {
		return cimBoot.BootService{}, err
	}

	return bootService.Body.ServiceGetResponse, nil
}

func (c *ConnectionEntry) SetBootConfigRole(role int) (interface{}, error) {
	response, err := c.WsmanMessages.CIM.BootService.SetBootConfigRole("Intel(r) AMT: Boot Configuration 0", role)
	if err != nil {
		return cimBoot.ChangeBootOrder_OUTPUT{}, err
	}

	return response.Body.ChangeBootOrder_OUTPUT, nil
}

func (c *ConnectionEntry) ChangeBootOrder(bootSource string) (cimBoot.ChangeBootOrder_OUTPUT, error) {
	response, err := c.WsmanMessages.CIM.BootConfigSetting.ChangeBootOrder(cimBoot.Source(bootSource))
	if err != nil {
		return cimBoot.ChangeBootOrder_OUTPUT{}, err
	}

	return response.Body.ChangeBootOrder_OUTPUT, nil
}

func (c *ConnectionEntry) GetAuditLog(startIndex int) (auditlog.Response, error) {
	response, err := c.WsmanMessages.AMT.AuditLog.ReadRecords(startIndex)
	if err != nil {
		return auditlog.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) GetEventLog(startIndex, maxReadRecords int) (messagelog.GetRecordsResponse, error) {
	response, err := c.WsmanMessages.AMT.MessageLog.GetRecords(startIndex, maxReadRecords)
	if err != nil {
		return messagelog.GetRecordsResponse{}, err
	}

	return response.Body.GetRecordsResponse, nil
}

func (c *ConnectionEntry) SendPowerAction(action int) (power.PowerActionResponse, error) {
	response, err := c.WsmanMessages.CIM.PowerManagementService.RequestPowerStateChange(power.PowerState(action))
	if err != nil {
		return power.PowerActionResponse{}, err
	}

	return response.Body.RequestPowerStateChangeResponse, nil
}

func (c *ConnectionEntry) GetPublicKeyCerts() ([]publickey.PublicKeyCertificateResponse, error) {
	response, err := c.WsmanMessages.AMT.PublicKeyCertificate.Enumerate()
	if err != nil {
		return nil, err
	}

	response, err = c.WsmanMessages.AMT.PublicKeyCertificate.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	return response.Body.PullResponse.PublicKeyCertificateItems, nil
}

func (c *ConnectionEntry) GenerateKeyPair(keyAlgorithm publickey.KeyAlgorithm, keyLength publickey.KeyLength) (response publickey.Response, err error) {
	return c.WsmanMessages.AMT.PublicKeyManagementService.GenerateKeyPair(keyAlgorithm, keyLength)
}

func (c *ConnectionEntry) UpdateAMTPassword(digestPassword string) (authorization.Response, error) {
	return c.WsmanMessages.AMT.AuthorizationService.SetAdminAclEntryEx("admin", digestPassword)
}

func (c *ConnectionEntry) CreateTLSCredentialContext(certHandle string) (response tls.Response, err error) {
	return c.WsmanMessages.AMT.TLSCredentialContext.Create(certHandle)
}

// GetPublicPrivateKeyPairs

// NOTE: RSA Key encoded as DES PKCS#1. The Exponent (E) is 65537 (0x010001).

// When this structure is used as an output parameter (GET or PULL method),

// only the public section of the key is exported.

func (c *ConnectionEntry) GetPublicPrivateKeyPairs() ([]publicprivate.PublicPrivateKeyPair, error) {
	response, err := c.WsmanMessages.AMT.PublicPrivateKeyPair.Enumerate()
	if err != nil {
		return nil, err
	}

	response, err = c.WsmanMessages.AMT.PublicPrivateKeyPair.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	return response.Body.PullResponse.PublicPrivateKeyPairItems, nil
}

func (c *ConnectionEntry) GetWiFiSettings() ([]wifi.WiFiEndpointSettingsResponse, error) {
	response, err := c.WsmanMessages.CIM.WiFiEndpointSettings.Enumerate()
	if err != nil {
		return nil, err
	}

	response, err = c.WsmanMessages.CIM.WiFiEndpointSettings.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	return response.Body.PullResponse.EndpointSettingsItems, nil
}

func (c *ConnectionEntry) GetEthernetPortSettings() ([]ethernetport.SettingsResponse, error) {
	response, err := c.WsmanMessages.AMT.EthernetPortSettings.Enumerate()
	if err != nil {
		return nil, err
	}

	response, err = c.WsmanMessages.AMT.EthernetPortSettings.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	return response.Body.PullResponse.EthernetPortItems, nil
}

func (c *ConnectionEntry) PutEthernetPortSettings(ethernetPortSettings ethernetport.SettingsRequest, instanceID string) (ethernetport.Response, error) {
	return c.WsmanMessages.AMT.EthernetPortSettings.Put(instanceID, ethernetPortSettings)
}

func (c *ConnectionEntry) DeletePublicPrivateKeyPair(instanceID string) error {
	_, err := c.WsmanMessages.AMT.PublicPrivateKeyPair.Delete(instanceID)

	return err
}

func (c *ConnectionEntry) DeleteCertificate(instanceID string) error {
	_, err := c.WsmanMessages.AMT.PublicKeyCertificate.Delete(instanceID)

	return err
}

func (c *ConnectionEntry) GetCredentialRelationships() (credential.Items, error) {
	response, err := c.WsmanMessages.CIM.CredentialContext.Enumerate()
	if err != nil {
		return credential.Items{}, err
	}

	response, err = c.WsmanMessages.CIM.CredentialContext.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return credential.Items{}, err
	}

	return response.Body.PullResponse.Items, nil
}

func (c *ConnectionEntry) GetConcreteDependencies() ([]concrete.ConcreteDependency, error) {
	response, err := c.WsmanMessages.CIM.ConcreteDependency.Enumerate()
	if err != nil {
		return nil, err
	}

	response, err = c.WsmanMessages.CIM.ConcreteDependency.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	return response.Body.PullResponse.Items, nil
}

func (c *ConnectionEntry) DeleteWiFiSetting(instanceID string) error {
	_, err := c.WsmanMessages.CIM.WiFiEndpointSettings.Delete(instanceID)

	return err
}

func (c *ConnectionEntry) AddTrustedRootCert(caCert string) (handle string, err error) {
	response, err := c.WsmanMessages.AMT.PublicKeyManagementService.AddTrustedRootCertificate(caCert)
	if err != nil {
		return "", err
	}

	if len(response.Body.AddTrustedRootCertificate_OUTPUT.CreatedCertificate.ReferenceParameters.SelectorSet.Selectors) > 0 {
		handle = response.Body.AddTrustedRootCertificate_OUTPUT.CreatedCertificate.ReferenceParameters.SelectorSet.Selectors[0].Text
	}

	return handle, nil
}

func (c *ConnectionEntry) AddClientCert(clientCert string) (handle string, err error) {
	response, err := c.WsmanMessages.AMT.PublicKeyManagementService.AddCertificate(clientCert)
	if err != nil {
		return "", err
	}

	if len(response.Body.AddCertificate_OUTPUT.CreatedCertificate.ReferenceParameters.SelectorSet.Selectors) > 0 {
		handle = response.Body.AddCertificate_OUTPUT.CreatedCertificate.ReferenceParameters.SelectorSet.Selectors[0].Text
	}

	return handle, nil
}

func (c *ConnectionEntry) AddPrivateKey(privateKey string) (handle string, err error) {
	response, err := c.WsmanMessages.AMT.PublicKeyManagementService.AddKey(privateKey)
	if err != nil {
		return "", err
	}

	if len(response.Body.AddKey_OUTPUT.CreatedKey.ReferenceParameters.SelectorSet.Selectors) > 0 {
		handle = response.Body.AddKey_OUTPUT.CreatedKey.ReferenceParameters.SelectorSet.Selectors[0].Text
	}

	return handle, nil
}

func (c *ConnectionEntry) DeleteKeyPair(instanceID string) error {
	_, err := c.WsmanMessages.AMT.PublicKeyManagementService.Delete(instanceID)

	return err
}

func (c *ConnectionEntry) GetWiFiPortConfigurationService() (wifiportconfiguration.WiFiPortConfigurationServiceResponse, error) {
	response, err := c.WsmanMessages.AMT.WiFiPortConfigurationService.Get()
	if err != nil {
		return wifiportconfiguration.WiFiPortConfigurationServiceResponse{}, err
	}

	return response.Body.WiFiPortConfigurationService, nil
}

func (c *ConnectionEntry) EnumerateWiFiPort() (response wifi.Response, err error) {
	return c.WsmanMessages.CIM.WiFiPort.Enumerate()
}

func (c *ConnectionEntry) PullWiFiPort(enumerationContext string) (response wifi.Response, err error) {
	return c.WsmanMessages.CIM.WiFiPort.Pull(enumerationContext)
}

// GetWiFiPorts enumerates and pulls the device's WiFi ports. It returns
// ErrNoWiFiPort when the device exposes no WiFi interface, so callers across
// WiFi-related flows get a consistent signal instead of a downstream AMT fault.
func (c *ConnectionEntry) GetWiFiPorts() ([]wifi.WiFiPort, error) {
	enumerateResponse, err := c.EnumerateWiFiPort()
	if err != nil {
		return nil, err
	}

	pullResponse, err := c.PullWiFiPort(enumerateResponse.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	if len(pullResponse.Body.PullResponse.WiFiPortItems) == 0 {
		return nil, ErrNoWiFiPort
	}

	return pullResponse.Body.PullResponse.WiFiPortItems, nil
}

func (c *ConnectionEntry) PutWiFiPortConfigurationService(request wifiportconfiguration.WiFiPortConfigurationServiceRequest) (wifiportconfiguration.WiFiPortConfigurationServiceResponse, error) {
	// if local sync not enable, enable it
	// if response.Body.WiFiPortConfigurationService.LocalProfileSynchronizationEnabled == wifiportconfiguration.LocalSyncDisabled {
	// 	putRequest := wifiportconfiguration.WiFiPortConfigurationServiceRequest{
	// 		RequestedState:                     response.Body.WiFiPortConfigurationService.RequestedState,
	// 		EnabledState:                       response.Body.WiFiPortConfigurationService.EnabledState,
	// 		HealthState:                        response.Body.WiFiPortConfigurationService.HealthState,
	// 		ElementName:                        response.Body.WiFiPortConfigurationService.ElementName,
	// 		SystemCreationClassName:            response.Body.WiFiPortConfigurationService.SystemCreationClassName,
	// 		SystemName:                         response.Body.WiFiPortConfigurationService.SystemName,
	// 		CreationClassName:                  response.Body.WiFiPortConfigurationService.CreationClassName,
	// 		Name:                               response.Body.WiFiPortConfigurationService.Name,
	// 		LocalProfileSynchronizationEnabled: wifiportconfiguration.UnrestrictedSync,
	// 		LastConnectedSsidUnderMeControl:    response.Body.WiFiPortConfigurationService.LastConnectedSsidUnderMeControl,
	// 		NoHostCsmeSoftwarePolicy:           response.Body.WiFiPortConfigurationService.NoHostCsmeSoftwarePolicy,
	// 		UEFIWiFiProfileShareEnabled:        response.Body.WiFiPortConfigurationService.UEFIWiFiProfileShareEnabled,
	// 	}
	response, err := c.WsmanMessages.AMT.WiFiPortConfigurationService.Put(request)
	if err != nil {
		return wifiportconfiguration.WiFiPortConfigurationServiceResponse{}, err
	}

	return response.Body.WiFiPortConfigurationService, nil
}

func (c *ConnectionEntry) WiFiRequestStateChange(requestedState wifi.RequestedState) (err error) {
	_, err = c.WsmanMessages.CIM.WiFiPort.RequestStateChange(int(requestedState))
	if err != nil {
		return err // utils.WSMANMessageError
	}

	return nil
}

func (c *ConnectionEntry) AddWiFiSettings(wifiEndpointSettings wifi.WiFiEndpointSettingsRequest, ieee8021xSettings models.IEEE8021xSettings, wifiEndpoint, clientCredential, caCredential string) (response wifiportconfiguration.Response, err error) {
	return c.WsmanMessages.AMT.WiFiPortConfigurationService.AddWiFiSettings(wifiEndpointSettings, ieee8021xSettings, wifiEndpoint, clientCredential, caCredential)
}

func (c *ConnectionEntry) UpdateWiFiSettings(wifiEndpointSettings wifi.WiFiEndpointSettingsRequest, ieee8021xSettings models.IEEE8021xSettings, clientCredential, caCredential string) (response wifiportconfiguration.Response, err error) {
	return c.WsmanMessages.AMT.WiFiPortConfigurationService.UpdateWiFiSettings(wifiEndpointSettings, ieee8021xSettings, clientCredential, caCredential)
}

func (c *ConnectionEntry) PUTTLSSettings(instanceID string, tlsSettingData tls.SettingDataRequest) (response tls.Response, err error) {
	return c.WsmanMessages.AMT.TLSSettingData.Put(instanceID, tlsSettingData)
}

func (c *ConnectionEntry) GetLowAccuracyTimeSynch() (response timesynchronization.Response, err error) {
	return c.WsmanMessages.AMT.TimeSynchronizationService.GetLowAccuracyTimeSynch()
}

func (c *ConnectionEntry) SetHighAccuracyTimeSynch(ta0, tm1, tm2 int64) (response timesynchronization.Response, err error) {
	return c.WsmanMessages.AMT.TimeSynchronizationService.SetHighAccuracyTimeSynch(ta0, tm1, tm2)
}

func (c *ConnectionEntry) EnumerateTLSSettingData() (response tls.Response, err error) {
	return c.WsmanMessages.AMT.TLSSettingData.Enumerate()
}

func (c *ConnectionEntry) PullTLSSettingData(enumerationContext string) (response tls.Response, err error) {
	return c.WsmanMessages.AMT.TLSSettingData.Pull(enumerationContext)
}

func (c *ConnectionEntry) CommitChanges() (response setupandconfiguration.Response, err error) {
	return c.WsmanMessages.AMT.SetupAndConfigurationService.CommitChanges()
}

func (c *ConnectionEntry) GeneratePKCS10RequestEx(keyPair, nullSignedCertificateRequest string, signingAlgorithm publickey.SigningAlgorithm) (response publickey.Response, err error) {
	return c.WsmanMessages.AMT.PublicKeyManagementService.GeneratePKCS10RequestEx(keyPair, nullSignedCertificateRequest, signingAlgorithm)
}

func (c *ConnectionEntry) RequestRedirectionStateChange(requestedState redirection.RequestedState) (response redirection.Response, err error) {
	return c.WsmanMessages.AMT.RedirectionService.RequestStateChange(requestedState)
}

func (c *ConnectionEntry) RequestKVMStateChange(requestedState kvm.KVMRedirectionSAPRequestStateChangeInput) (response kvm.Response, err error) {
	return c.WsmanMessages.CIM.KVMRedirectionSAP.RequestStateChange(requestedState)
}

func (c *ConnectionEntry) GetRedirectionService() (response redirection.Response, err error) {
	return c.WsmanMessages.AMT.RedirectionService.Get()
}

func (c *ConnectionEntry) GetIpsOptInService() (response optin.Response, err error) {
	return c.WsmanMessages.IPS.OptInService.Get()
}

func (c *ConnectionEntry) GetIPSIEEE8021xSettings() (response ipsIEEE8021x.Response, err error) {
	return c.WsmanMessages.IPS.IEEE8021xSettings.Get()
}

type NetworkResults struct {
	EthernetPortSettingsResult  []ethernetport.SettingsResponse
	IPSIEEE8021xSettingsResult  ipsIEEE8021x.IEEE8021xSettingsResponse
	WiFiSettingsResult          []wifi.WiFiEndpointSettingsResponse
	CIMIEEE8021xSettingsResult  cimIEEE8021x.PullResponse
	WiFiPortConfigServiceResult wifiportconfiguration.WiFiPortConfigurationServiceResponse
	NetworkInterfaces           InterfaceTypes
}

type InterfaceTypes struct {
	hasWired    bool
	hasWireless bool
}

func (c *ConnectionEntry) GetCIMIEEE8021xSettings() (response cimIEEE8021x.Response, err error) {
	response, err = c.WsmanMessages.CIM.IEEE8021xSettings.Enumerate()
	if err != nil {
		return cimIEEE8021x.Response{}, err
	}

	response, err = c.WsmanMessages.CIM.IEEE8021xSettings.Pull(response.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return cimIEEE8021x.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) GetNetworkSettings() (NetworkResults, error) {
	networkResults := NetworkResults{}

	var err error

	networkResults.EthernetPortSettingsResult, err = c.GetEthernetPortSettings()
	if err != nil {
		return networkResults, err
	}

	networkResults.NetworkInterfaces = c.determineInterfaceTypes(networkResults.EthernetPortSettingsResult)

	if networkResults.NetworkInterfaces.hasWired {
		response, err := c.GetIPSIEEE8021xSettings()
		if err != nil {
			return networkResults, err
		}

		networkResults.IPSIEEE8021xSettingsResult = response.Body.IEEE8021xSettingsResponse
	}

	if networkResults.NetworkInterfaces.hasWireless {
		networkResults.WiFiSettingsResult, err = c.GetWiFiSettings()
		if err != nil {
			return networkResults, err
		}

		cimResponse, err := c.GetCIMIEEE8021xSettings()
		if err != nil {
			return networkResults, err
		}

		networkResults.CIMIEEE8021xSettingsResult = cimResponse.Body.PullResponse

		wifiPortConfigService, err := c.WsmanMessages.AMT.WiFiPortConfigurationService.Get()
		if err != nil {
			return networkResults, err
		}

		networkResults.WiFiPortConfigServiceResult = wifiPortConfigService.Body.WiFiPortConfigurationService
	}

	return networkResults, nil
}

func (c *ConnectionEntry) determineInterfaceTypes(ethernetSettings []ethernetport.SettingsResponse) InterfaceTypes {
	types := InterfaceTypes{}

	for i := range ethernetSettings {
		switch ethernetSettings[i].InstanceID {
		case "Intel(r) AMT Ethernet Port Settings 0":
			types.hasWired = true
		case "Intel(r) AMT Ethernet Port Settings 1":
			types.hasWireless = true
		}
	}

	return types
}

// AMT Explorer Functions.
func (c *ConnectionEntry) GetAMT8021xCredentialContext() (ieee8021x.Response, error) {
	enum, err := c.WsmanMessages.AMT.IEEE8021xCredentialContext.Enumerate()
	if err != nil {
		return ieee8021x.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.IEEE8021xCredentialContext.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return ieee8021x.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMT8021xProfile() (ieee8021x.Response, error) {
	enum, err := c.WsmanMessages.AMT.IEEE8021xProfile.Enumerate()
	if err != nil {
		return ieee8021x.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.IEEE8021xProfile.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return ieee8021x.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTAlarmClockService() (amtAlarmClock.Response, error) {
	enum, err := c.WsmanMessages.AMT.AlarmClockService.Enumerate()
	if err != nil {
		return amtAlarmClock.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.AlarmClockService.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return amtAlarmClock.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTAuditLog() (auditlog.Response, error) {
	readrecords, err := c.WsmanMessages.AMT.AuditLog.ReadRecords(1)
	if err != nil {
		return auditlog.Response{}, err
	}

	return readrecords, nil
}

func (c *ConnectionEntry) GetAMTAuthorizationService() (authorization.Response, error) {
	enum, err := c.WsmanMessages.AMT.AuthorizationService.Enumerate()
	if err != nil {
		return authorization.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.AuthorizationService.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return authorization.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTBootCapabilities() (boot.Response, error) {
	enum, err := c.WsmanMessages.AMT.BootCapabilities.Enumerate()
	if err != nil {
		return boot.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.BootCapabilities.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return boot.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTBootSettingData() (boot.Response, error) {
	enum, err := c.WsmanMessages.AMT.BootSettingData.Enumerate()
	if err != nil {
		return boot.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.BootSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return boot.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTEnvironmentDetectionSettingData() (environmentdetection.Response, error) {
	enum, err := c.WsmanMessages.AMT.EnvironmentDetectionSettingData.Enumerate()
	if err != nil {
		return environmentdetection.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.EnvironmentDetectionSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return environmentdetection.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTEthernetPortSettings() (ethernetport.Response, error) {
	enum, err := c.WsmanMessages.AMT.EthernetPortSettings.Enumerate()
	if err != nil {
		return ethernetport.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.EthernetPortSettings.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return ethernetport.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTGeneralSettings() (general.Response, error) {
	get, err := c.WsmanMessages.AMT.GeneralSettings.Get()
	if err != nil {
		return general.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTKerberosSettingData() (kerberos.Response, error) {
	enum, err := c.WsmanMessages.AMT.KerberosSettingData.Enumerate()
	if err != nil {
		return kerberos.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.KerberosSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return kerberos.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTManagementPresenceRemoteSAP() (managementpresence.Response, error) {
	enum, err := c.WsmanMessages.AMT.ManagementPresenceRemoteSAP.Enumerate()
	if err != nil {
		return managementpresence.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.ManagementPresenceRemoteSAP.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return managementpresence.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTMessageLog() (messagelog.Response, error) {
	get, err := c.WsmanMessages.AMT.MessageLog.GetRecords(1, maxReadRecords)
	if err != nil {
		return messagelog.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTMPSUsernamePassword() (mps.Response, error) {
	enum, err := c.WsmanMessages.AMT.MPSUsernamePassword.Enumerate()
	if err != nil {
		return mps.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.MPSUsernamePassword.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return mps.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTPublicKeyCertificate() (publickey.Response, error) {
	enum, err := c.WsmanMessages.AMT.PublicKeyCertificate.Enumerate()
	if err != nil {
		return publickey.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.PublicKeyCertificate.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return publickey.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTPublicKeyManagementService() (publickey.Response, error) {
	get, err := c.WsmanMessages.AMT.PublicKeyManagementService.Get()
	if err != nil {
		return publickey.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTPublicPrivateKeyPair() (publicprivate.Response, error) {
	enum, err := c.WsmanMessages.AMT.PublicPrivateKeyPair.Enumerate()
	if err != nil {
		return publicprivate.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.PublicPrivateKeyPair.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return publicprivate.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTRedirectionService() (redirection.Response, error) {
	get, err := c.WsmanMessages.AMT.RedirectionService.Get()
	if err != nil {
		return redirection.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) SetAMTRedirectionService(request *redirection.RedirectionRequest) (redirection.Response, error) {
	response, err := c.WsmanMessages.AMT.RedirectionService.Put(request)
	if err != nil {
		return redirection.Response{}, err
	}

	return response, nil
}

func (c *ConnectionEntry) GetAMTRemoteAccessPolicyAppliesToMPS() (remoteaccess.Response, error) {
	enum, err := c.WsmanMessages.AMT.RemoteAccessPolicyAppliesToMPS.Enumerate()
	if err != nil {
		return remoteaccess.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.RemoteAccessPolicyAppliesToMPS.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return remoteaccess.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTRemoteAccessPolicyRule() (remoteaccess.Response, error) {
	enum, err := c.WsmanMessages.AMT.RemoteAccessPolicyRule.Enumerate()
	if err != nil {
		return remoteaccess.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.RemoteAccessPolicyRule.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return remoteaccess.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTRemoteAccessService() (remoteaccess.Response, error) {
	get, err := c.WsmanMessages.AMT.RemoteAccessService.Get()
	if err != nil {
		return remoteaccess.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTSetupAndConfigurationService() (setupandconfiguration.Response, error) {
	get, err := c.WsmanMessages.AMT.SetupAndConfigurationService.Get()
	if err != nil {
		return setupandconfiguration.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTTimeSynchronizationService() (timesynchronization.Response, error) {
	get, err := c.WsmanMessages.AMT.TimeSynchronizationService.Get()
	if err != nil {
		return timesynchronization.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTTLSCredentialContext() (tls.Response, error) {
	enum, err := c.WsmanMessages.AMT.TLSCredentialContext.Enumerate()
	if err != nil {
		return tls.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.TLSCredentialContext.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return tls.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTTLSProtocolEndpointCollection() (tls.Response, error) {
	enum, err := c.WsmanMessages.AMT.TLSProtocolEndpointCollection.Enumerate()
	if err != nil {
		return tls.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.TLSProtocolEndpointCollection.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return tls.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTTLSSettingData() (tls.Response, error) {
	enum, err := c.WsmanMessages.AMT.TLSSettingData.Enumerate()
	if err != nil {
		return tls.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.TLSSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return tls.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetAMTUserInitiatedConnectionService() (userinitiatedconnection.Response, error) {
	get, err := c.WsmanMessages.AMT.UserInitiatedConnectionService.Get()
	if err != nil {
		return userinitiatedconnection.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetAMTWiFiPortConfigurationService() (wifiportconfiguration.Response, error) {
	enum, err := c.WsmanMessages.AMT.WiFiPortConfigurationService.Enumerate()
	if err != nil {
		return wifiportconfiguration.Response{}, err
	}

	pull, err := c.WsmanMessages.AMT.WiFiPortConfigurationService.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return wifiportconfiguration.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMBIOSElement() (bios.Response, error) {
	enum, err := c.WsmanMessages.CIM.BIOSElement.Enumerate()
	if err != nil {
		return bios.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.BIOSElement.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return bios.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMBootConfigSetting() (cimBoot.Response, error) {
	enum, err := c.WsmanMessages.CIM.BootConfigSetting.Enumerate()
	if err != nil {
		return cimBoot.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.BootConfigSetting.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return cimBoot.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMBootService() (cimBoot.Response, error) {
	enum, err := c.WsmanMessages.CIM.BootService.Enumerate()
	if err != nil {
		return cimBoot.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.BootService.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return cimBoot.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMBootSourceSetting() (cimBoot.Response, error) {
	enum, err := c.WsmanMessages.CIM.BootSourceSetting.Enumerate()
	if err != nil {
		return cimBoot.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.BootSourceSetting.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return cimBoot.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMCard() (card.Response, error) {
	enum, err := c.WsmanMessages.CIM.Card.Enumerate()
	if err != nil {
		return card.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.Card.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return card.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMChassis() (chassis.Response, error) {
	enum, err := c.WsmanMessages.CIM.Chassis.Enumerate()
	if err != nil {
		return chassis.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.Chassis.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return chassis.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMChip() (chip.Response, error) {
	enum, err := c.WsmanMessages.CIM.Chip.Enumerate()
	if err != nil {
		return chip.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.Chip.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return chip.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMComputerSystemPackage() (computer.Response, error) {
	enum, err := c.WsmanMessages.CIM.ComputerSystemPackage.Enumerate()
	if err != nil {
		return computer.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.ComputerSystemPackage.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return computer.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMConcreteDependency() (concrete.Response, error) {
	enum, err := c.WsmanMessages.CIM.ConcreteDependency.Enumerate()
	if err != nil {
		return concrete.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.ConcreteDependency.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return concrete.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMCredentialContext() (credential.Response, error) {
	enum, err := c.WsmanMessages.CIM.CredentialContext.Enumerate()
	if err != nil {
		return credential.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.CredentialContext.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return credential.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMKVMRedirectionSAP() (kvm.Response, error) {
	enum, err := c.WsmanMessages.CIM.KVMRedirectionSAP.Enumerate()
	if err != nil {
		return kvm.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.KVMRedirectionSAP.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return kvm.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMMediaAccessDevice() (mediaaccess.Response, error) {
	enum, err := c.WsmanMessages.CIM.MediaAccessDevice.Enumerate()
	if err != nil {
		return mediaaccess.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.MediaAccessDevice.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return mediaaccess.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMPhysicalMemory() (physical.Response, error) {
	enum, err := c.WsmanMessages.CIM.PhysicalMemory.Enumerate()
	if err != nil {
		return physical.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.PhysicalMemory.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return physical.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMPhysicalPackage() (physical.Response, error) {
	enum, err := c.WsmanMessages.CIM.PhysicalPackage.Enumerate()
	if err != nil {
		return physical.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.PhysicalPackage.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return physical.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMPowerManagementService() (power.Response, error) {
	get, err := c.WsmanMessages.CIM.PowerManagementService.Get()
	if err != nil {
		return power.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetCIMProcessor() (processor.Response, error) {
	enum, err := c.WsmanMessages.CIM.Processor.Enumerate()
	if err != nil {
		return processor.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.Processor.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return processor.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMServiceAvailableToElement() (service.Response, error) {
	enum, err := c.WsmanMessages.CIM.ServiceAvailableToElement.Enumerate()
	if err != nil {
		return service.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.ServiceAvailableToElement.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return service.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMSoftwareIdentity() (software.Response, error) {
	enum, err := c.WsmanMessages.CIM.SoftwareIdentity.Enumerate()
	if err != nil {
		return software.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.SoftwareIdentity.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return software.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMSystemPackaging() (system.Response, error) {
	enum, err := c.WsmanMessages.CIM.SystemPackaging.Enumerate()
	if err != nil {
		return system.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.SystemPackaging.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return system.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMWiFiEndpointSettings() (wifi.Response, error) {
	enum, err := c.WsmanMessages.CIM.WiFiEndpointSettings.Enumerate()
	if err != nil {
		return wifi.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.WiFiEndpointSettings.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return wifi.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetCIMWiFiPort() (wifi.Response, error) {
	enum, err := c.WsmanMessages.CIM.WiFiPort.Enumerate()
	if err != nil {
		return wifi.Response{}, err
	}

	pull, err := c.WsmanMessages.CIM.WiFiPort.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return wifi.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetIPS8021xCredentialContext() (ipsIEEE8021x.Response, error) {
	enum, err := c.WsmanMessages.IPS.IEEE8021xCredentialContext.Enumerate()
	if err != nil {
		return ipsIEEE8021x.Response{}, err
	}

	pull, err := c.WsmanMessages.IPS.IEEE8021xCredentialContext.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return ipsIEEE8021x.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetIPSAlarmClockOccurrence() (ipsAlarmClock.Response, error) {
	enum, err := c.WsmanMessages.IPS.AlarmClockOccurrence.Enumerate()
	if err != nil {
		return ipsAlarmClock.Response{}, err
	}

	pull, err := c.WsmanMessages.IPS.AlarmClockOccurrence.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return ipsAlarmClock.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetIPSHostBasedSetupService() (hostbasedsetup.Response, error) {
	get, err := c.WsmanMessages.IPS.HostBasedSetupService.Get()
	if err != nil {
		return hostbasedsetup.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) GetIPSOptInService() (optin.Response, error) {
	get, err := c.WsmanMessages.IPS.OptInService.Get()
	if err != nil {
		return optin.Response{}, err
	}

	return get, nil
}

func (c *ConnectionEntry) SetIPSOptInService(request optin.OptInServiceRequest) error {
	_, err := c.WsmanMessages.IPS.OptInService.Put(request)
	if err != nil {
		return err
	}

	return nil
}

type Certificates struct {
	ConcreteDependencyResponse   concrete.PullResponse
	PublicKeyCertificateResponse publickey.RefinedPullResponse
	PublicPrivateKeyPairResponse publicprivate.RefinedPullResponse
	CIMCredentialContextResponse credential.PullResponse
}

func (c *ConnectionEntry) GetCertificates() (Certificates, error) {
	concreteDepEnumResp, err := c.WsmanMessages.CIM.ConcreteDependency.Enumerate()
	if err != nil {
		return Certificates{}, err
	}

	concreteDepResponse, err := c.WsmanMessages.CIM.ConcreteDependency.Pull(concreteDepEnumResp.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return Certificates{}, err
	}

	pubKeyCertEnumResp, err := c.WsmanMessages.AMT.PublicKeyCertificate.Enumerate()
	if err != nil {
		return Certificates{}, err
	}

	pubKeyCertResponse, err := c.WsmanMessages.AMT.PublicKeyCertificate.Pull(pubKeyCertEnumResp.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return Certificates{}, err
	}

	pubPrivKeyPairEnumResp, err := c.WsmanMessages.AMT.PublicPrivateKeyPair.Enumerate()
	if err != nil {
		return Certificates{}, err
	}

	pubPrivKeyPairResponse, err := c.WsmanMessages.AMT.PublicPrivateKeyPair.Pull(pubPrivKeyPairEnumResp.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return Certificates{}, err
	}

	cimCredContextEnumResp, err := c.WsmanMessages.CIM.CredentialContext.Enumerate()
	if err != nil {
		return Certificates{}, err
	}

	cimCredContextResponse, err := c.WsmanMessages.CIM.CredentialContext.Pull(cimCredContextEnumResp.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return Certificates{}, err
	}

	certificates := Certificates{
		ConcreteDependencyResponse: concreteDepResponse.Body.PullResponse,

		PublicKeyCertificateResponse: pubKeyCertResponse.Body.RefinedPullResponse,
		PublicPrivateKeyPairResponse: pubPrivKeyPairResponse.Body.RefinedPullResponse,
		CIMCredentialContextResponse: cimCredContextResponse.Body.PullResponse,
	}

	return certificates, nil
}

func (c *ConnectionEntry) GetTLSSettingData() ([]tls.SettingDataResponse, error) {
	tlsSettingDataEnumResp, err := c.WsmanMessages.AMT.TLSSettingData.Enumerate()
	if err != nil {
		return nil, err
	}

	tlsSettingDataResponse, err := c.WsmanMessages.AMT.TLSSettingData.Pull(tlsSettingDataEnumResp.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return nil, err
	}

	return tlsSettingDataResponse.Body.PullResponse.SettingDataItems, nil
}

func (c *ConnectionEntry) GetIPSKVMRedirectionSettings() (kvmredirection.Response, error) {
	enum, err := c.WsmanMessages.IPS.KVMRedirectionSettingData.Enumerate()
	if err != nil {
		return kvmredirection.Response{}, err
	}

	pull, err := c.WsmanMessages.IPS.KVMRedirectionSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return kvmredirection.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetIPSScreenSettingData() (screensetting.Response, error) {
	enum, err := c.WsmanMessages.IPS.ScreenSettingData.Enumerate()
	if err != nil {
		return screensetting.Response{}, err
	}

	pull, err := c.WsmanMessages.IPS.ScreenSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return screensetting.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) GetIPSKVMRedirectionSettingData() (kvmredirection.Response, error) {
	enum, err := c.WsmanMessages.IPS.KVMRedirectionSettingData.Enumerate()
	if err != nil {
		return kvmredirection.Response{}, err
	}

	pull, err := c.WsmanMessages.IPS.KVMRedirectionSettingData.Pull(enum.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return kvmredirection.Response{}, err
	}

	// Intentionally fetch the current settings to validate connectivity; response is unused.
	// Avoid printing to stdout per lint rules.
	_, err = c.WsmanMessages.IPS.KVMRedirectionSettingData.Get()
	if err != nil {
		return kvmredirection.Response{}, err
	}

	return pull, nil
}

func (c *ConnectionEntry) SetIPSKVMRedirectionSettingData(req *kvmredirection.KVMRedirectionSettingsRequest) (kvmredirection.Response, error) {
	return c.WsmanMessages.IPS.KVMRedirectionSettingData.Put(req)
}

// SetLinkPreference sets the link preference (ME or Host) on the WiFi interface.
// linkPreference: 1 for ME, 2 for Host
// timeout: timeout in seconds
// Returns the return value from the AMT device or an error.
func (c *ConnectionEntry) SetLinkPreference(linkPreference, timeout uint32) (int, error) {
	// Get all ethernet port settings to find WiFi interface
	enumResponse, err := c.WsmanMessages.AMT.EthernetPortSettings.Enumerate()
	if err != nil {
		return -1, err
	}

	pullResponse, err := c.WsmanMessages.AMT.EthernetPortSettings.Pull(enumResponse.Body.EnumerateResponse.EnumerationContext)
	if err != nil {
		return -1, err
	}

	// Prefer fixed InstanceID for WiFi interface (do not rely on PhysicalConnectionType)
	const wifiInstanceIDConst = "Intel(r) AMT Ethernet Port Settings 1"

	var wifiInstanceID string

	for i := range pullResponse.Body.PullResponse.EthernetPortItems {
		port := &pullResponse.Body.PullResponse.EthernetPortItems[i]
		// Select by InstanceID only
		if port.InstanceID == wifiInstanceIDConst {
			wifiInstanceID = port.InstanceID

			break
		}
	}

	if wifiInstanceID == "" {
		return -1, ErrNoWiFiPort
	}

	// Call SetLinkPreference on the WiFi interface
	response, err := c.WsmanMessages.AMT.EthernetPortSettings.SetLinkPreference(linkPreference, timeout, wifiInstanceID)
	if err != nil {
		return -1, err
	}

	return response.Body.SetLinkPreferenceResponse.ReturnValue, nil
}

// GetUUID reads the AMT UUID from the device and returns it in canonical
// lowercase form, the way Console keys device records.
func (c *ConnectionEntry) GetUUID() (string, error) {
	response, err := c.WsmanMessages.AMT.SetupAndConfigurationService.GetUUID()
	if err != nil {
		return "", err
	}

	if err := checkEncodedUUID(response.Body.GetUuid_OUTPUT.UUID); err != nil {
		return "", err
	}

	amtUUID, err := response.DecodeUUID()
	if err != nil {
		return "", err
	}

	return strings.ToLower(amtUUID), nil
}

// amtUUIDBytes is the length of an AMT UUID once base64-decoded.
const amtUUIDBytes = 16

// checkEncodedUUID rejects a GetUuid reply that is not 16 base64-encoded
// bytes. The library's DecodeUUID indexes all 16 bytes without checking, so an
// empty or short reply would panic there.
func checkEncodedUUID(encoded string) error {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != amtUUIDBytes {
		return ErrInvalidAMTUUID
	}

	return nil
}
