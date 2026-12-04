package pairing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	capabilitiespb "github.com/block/proto-fleet/server/generated/grpc/capabilities/v1"
	commonpb "github.com/block/proto-fleet/server/generated/grpc/common/v1"
	fleetmanagementv1 "github.com/block/proto-fleet/server/generated/grpc/fleetmanagement/v1"
	commandpb "github.com/block/proto-fleet/server/generated/grpc/minercommand/v1"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/fleetoptions"
	"github.com/block/proto-fleet/server/internal/domain/miner/models"
	"github.com/block/proto-fleet/server/internal/domain/minerdiscovery"
	discoverymodels "github.com/block/proto-fleet/server/internal/domain/minerdiscovery/models"
	"github.com/block/proto-fleet/server/internal/domain/netscan"
	"github.com/block/proto-fleet/server/internal/domain/session"
	"github.com/block/proto-fleet/server/internal/domain/stableidentity"
	"github.com/block/proto-fleet/server/internal/domain/stores/interfaces"
	tmodels "github.com/block/proto-fleet/server/internal/domain/telemetry/models"
	tokenDomain "github.com/block/proto-fleet/server/internal/domain/token"

	pb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/infrastructure/encrypt"
	id "github.com/block/proto-fleet/server/internal/infrastructure/id"
	"github.com/block/proto-fleet/server/internal/infrastructure/networking"

	"github.com/grandcat/zeroconf"
	"google.golang.org/protobuf/proto"
)

const (
	// concurrentDiscoveryLimit caps concurrent host identification work.
	concurrentDiscoveryLimit = 254

	// globalProbeLimit caps concurrent plugin calls across requests. Plugins
	// retain their permits until they return, even when they ignore cancellation.
	globalProbeLimit = 512

	// Discovery timeout constants
	defaultIPDiscoveryTimeoutSecs = 600              // Overall discovery budget (10 minutes).
	perDeviceDiscoveryTimeout     = 10 * time.Second // Plugin identification budget for a host.
	perDevicePairingTimeout       = 30 * time.Second // Plugin RPC and DB writes when pairing.

	discoveryPortsUnavailableError = "no discovery ports were provided and no loaded plugins reported canonical discovery ports"
)

// DeviceDedupKey is the identity used to dedupe discovered devices: the
// device_identifier, or "ip:port" when the plugin hasn't resolved one yet.
// Exported so the Discover handler's cross-source dedup stays in lockstep with
// dedupeDiscoverResponses instead of re-deriving the key.
func DeviceDedupKey(d *pb.Device) string {
	if id := d.GetDeviceIdentifier(); id != "" {
		return id
	}
	return d.GetIpAddress() + ":" + d.GetPort()
}

func dedupeDiscoverResponses(ctx context.Context, source <-chan *pb.DiscoverResponse) <-chan *pb.DiscoverResponse {
	resultChan := make(chan *pb.DiscoverResponse)

	go func() {
		defer close(resultChan)

		seenDevices := make(map[string]struct{})

		for result := range source {
			if result == nil {
				continue
			}

			dedupedDevices := make([]*pb.Device, 0, len(result.Devices))
			for _, device := range result.Devices {
				if device == nil {
					continue
				}

				identity := DeviceDedupKey(device)

				if _, alreadySeen := seenDevices[identity]; alreadySeen {
					continue
				}

				seenDevices[identity] = struct{}{}
				dedupedDevices = append(dedupedDevices, device)
			}

			if len(dedupedDevices) == 0 && result.Warning == "" {
				continue
			}

			select {
			case resultChan <- &pb.DiscoverResponse{Devices: dedupedDevices, Warning: result.Warning}:
			case <-ctx.Done():
				return
			}
		}
	}()

	return resultChan
}

//go:generate go run go.uber.org/mock/mockgen -source=service.go -destination=mocks/mock_service.go -package=mocks Listener,CapabilitiesProvider
type Listener interface {
	AddDevices(ctx context.Context, deviceID ...tmodels.DeviceIdentifier) error
}

type devicePairingStatusProvider interface {
	GetDevicePairingStatusByIdentifier(ctx context.Context, deviceIdentifier string, orgID int64) (string, error)
}

// CapabilitiesProvider provides miner capabilities from plugins
type CapabilitiesProvider interface {
	GetMinerCapabilitiesForDevice(ctx context.Context, device *pb.Device) *capabilitiespb.MinerCapabilities
	// GetDefaultDiscoveryPorts returns the stock discovery scan set used when a
	// discovery request omits explicit ports.
	GetDefaultDiscoveryPorts(ctx context.Context) []string
	GetDiscoveryPorts(ctx context.Context) []string
}

// Service handles the core device discovery functionality
type Service struct {
	discoveredDeviceStore interfaces.DiscoveredDeviceStore
	deviceStore           interfaces.DeviceStore
	transactor            interfaces.Transactor
	tokenService          *tokenDomain.Service
	encryptService        *encrypt.Service
	discoverer            minerdiscovery.Discoverer
	capabilitiesProvider  CapabilitiesProvider
	pairer                Pairer
	listener              Listener
	localNetworkInfo      func(context.Context) (*NetworkInfo, error)
	probeSemaphore        chan struct{}
	scanner               portScanner
	resolver              netscan.Resolver
	invalidateMiner       func(models.DeviceIdentifier)
	optionsCache          *fleetoptions.Cache
	rigConfigReapplier    func(context.Context, int64, int64, []string)
}

func NewService(
	discoveredDeviceStore interfaces.DiscoveredDeviceStore,
	deviceStore interfaces.DeviceStore,
	transactor interfaces.Transactor,
	tokenService *tokenDomain.Service,
	encryptService *encrypt.Service,
	discoverer minerdiscovery.Discoverer,
	capabilitiesProvider CapabilitiesProvider,
	listener Listener,
	pairer Pairer,
) *Service {
	return &Service{
		discoveredDeviceStore: discoveredDeviceStore,
		deviceStore:           deviceStore,
		transactor:            transactor,
		tokenService:          tokenService,
		encryptService:        encryptService,
		discoverer:            discoverer,
		capabilitiesProvider:  capabilitiesProvider,
		pairer:                pairer,
		listener:              listener,
		localNetworkInfo:      defaultLocalNetworkInfo,
		probeSemaphore:        make(chan struct{}, globalProbeLimit),
		scanner:               netscan.NewScanner(),
		resolver:              net.DefaultResolver,
	}
}

// WithMinerInvalidator sets a callback to evict cached miner handles on rediscovery
// (IP/port changes) and successful pairing (credential updates).
func (s *Service) WithMinerInvalidator(invalidate func(models.DeviceIdentifier)) {
	s.invalidateMiner = invalidate
}

// WithOptionsCache wires the per-org fleet options cache so explicit
// pairing adds can evict stale model/firmware lists. Pass nil to disable.
func (s *Service) WithOptionsCache(cache *fleetoptions.Cache) {
	s.optionsCache = cache
}

// WithRigConfigReapplier wires the post-pair desired-state convergence hook for
// the successfully persisted device identifiers.
func (s *Service) WithRigConfigReapplier(reapply func(context.Context, int64, int64, []string)) {
	s.rigConfigReapplier = reapply
}

// AnnotateAlreadyPaired marks discovered devices that already have a live Fleet
// pairing record.
func (s *Service) AnnotateAlreadyPaired(ctx context.Context, orgID int64, devices []*pb.Device) error {
	if len(devices) == 0 {
		return nil
	}

	identifiers := make([]string, 0, len(devices))
	devicesByIdentifier := make(map[string][]*pb.Device, len(devices))
	for _, device := range devices {
		if device == nil {
			continue
		}
		device.AlreadyPaired = false
		identifier := device.GetDeviceIdentifier()
		if identifier == "" {
			continue
		}
		if _, exists := devicesByIdentifier[identifier]; !exists {
			identifiers = append(identifiers, identifier)
		}
		devicesByIdentifier[identifier] = append(devicesByIdentifier[identifier], device)
	}
	if len(identifiers) == 0 {
		return nil
	}
	if s == nil || s.deviceStore == nil {
		return fleeterror.NewInternalError("pairing state store is not configured")
	}

	pairedIdentifiers, err := s.deviceStore.GetAlreadyPairedDeviceIdentifiers(ctx, orgID, identifiers)
	if err != nil {
		return err
	}
	for _, identifier := range pairedIdentifiers {
		for _, device := range devicesByIdentifier[identifier] {
			device.AlreadyPaired = true
		}
	}
	return nil
}

type NetworkInfo struct {
	networking.NetworkInfo
}

func defaultLocalNetworkInfo(_ context.Context) (*NetworkInfo, error) {
	info, err := networking.GetLocalNetworkInfo()
	if err != nil {
		return nil, err
	}
	return &NetworkInfo{info}, nil
}

// WithNetworkSubnet makes GetLocalNetworkInfo report cidr as the local IPv4
// subnet. The detected IPv4 address and gateway are dropped when they fall
// outside it, since they then describe a different network. An empty cidr
// keeps interface detection.
func (s *Service) WithNetworkSubnet(cidr string) error {
	if cidr == "" {
		return nil
	}
	canonical, _, isIPv4, ok := canonicalCIDR(cidr)
	if !ok || !isIPv4 {
		return fmt.Errorf("network subnet %q is not an IPv4 CIDR", cidr)
	}
	_, subnet, _ := net.ParseCIDR(canonical)

	detect := s.localNetworkInfo
	if detect == nil {
		detect = defaultLocalNetworkInfo
	}
	s.localNetworkInfo = func(ctx context.Context) (*NetworkInfo, error) {
		info, err := detect(ctx)
		if err != nil {
			slog.Debug("Local network detection failed; reporting configured subnet only", "error", err)
			info = &NetworkInfo{}
		}
		overridden := *info
		overridden.Subnet = canonical
		if ip := net.ParseIP(overridden.LocalIP); ip == nil || !subnet.Contains(ip) {
			overridden.LocalIP = ""
		}
		if gw := net.ParseIP(overridden.Gateway); gw == nil || !subnet.Contains(gw) {
			overridden.Gateway = ""
		}
		return &overridden, nil
	}
	return nil
}

func (s *Service) GetLocalNetworkInfo(ctx context.Context) (*NetworkInfo, error) {
	if s.localNetworkInfo != nil {
		return s.localNetworkInfo(ctx)
	}
	return defaultLocalNetworkInfo(ctx)
}

func canonicalCIDR(cidr string) (canonical string, maskBits int, isIPv4 bool, ok bool) {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", 0, false, false
	}

	ones, _ := ipNet.Mask.Size()
	canonical = (&net.IPNet{
		IP:   ipNet.IP.Mask(ipNet.Mask),
		Mask: ipNet.Mask,
	}).String()

	return canonical, ones, ipNet.IP.To4() != nil, true
}

func maskBitsForLocalSubnetTarget(target string, localSubnet string) (int, bool) {
	canonicalTarget, targetMaskBits, _, ok := canonicalCIDR(target)
	if !ok {
		return 0, false
	}

	canonicalLocalSubnet, _, _, ok := canonicalCIDR(localSubnet)
	if !ok || canonicalTarget != canonicalLocalSubnet {
		return 0, false
	}

	return targetMaskBits, true
}

func mergeAutoDiscoveryTargets(baseTarget string, knownSubnets []string) []string {
	canonicalBaseTarget, _, baseIsIPv4, ok := canonicalCIDR(baseTarget)
	if !ok {
		return []string{baseTarget}
	}

	targets := []string{canonicalBaseTarget}
	seen := map[string]struct{}{
		canonicalBaseTarget: {},
	}

	for _, subnet := range knownSubnets {
		canonicalSubnet, _, subnetIsIPv4, ok := canonicalCIDR(subnet)
		if !ok || subnetIsIPv4 != baseIsIPv4 {
			continue
		}
		if _, exists := seen[canonicalSubnet]; exists {
			continue
		}

		seen[canonicalSubnet] = struct{}{}
		targets = append(targets, canonicalSubnet)
	}

	return targets
}

// resolveNetworkScanTargets expands the cloud host's local subnet with known subnets.
func (s *Service) resolveNetworkScanTargets(ctx context.Context, target string) (targets []string, err error) {
	targets = []string{target}

	localNetworkInfo, err := s.GetLocalNetworkInfo(ctx)
	if err != nil {
		slog.Debug("Skipping known-subnet expansion for network discovery because local network info is unavailable",
			"target", target,
			"error", err)
		return targets, nil
	}

	maskBits, shouldExpand := maskBitsForLocalSubnetTarget(target, localNetworkInfo.Subnet)
	if !shouldExpand {
		slog.Debug("Skipping known-subnet expansion because target does not match local subnet",
			"target", target,
			"local_subnet", localNetworkInfo.Subnet)
		return targets, nil
	}

	// Subnet expansion only runs for IPv4 targets matching the local subnet
	// (the guard above ensures this). Pass isIPv4=true directly.
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, err
	}

	knownSubnets, err := s.deviceStore.GetKnownSubnets(ctx, info.OrganizationID, maskBits, true)
	if err != nil {
		slog.Debug("Skipping known-subnet expansion because subnet query failed",
			"target", target,
			"error", err)
		return targets, nil
	}

	expandedTargets := mergeAutoDiscoveryTargets(target, knownSubnets)
	if len(expandedTargets) > 1 {
		slog.Info("Expanded auto-discovery scan targets from paired miners",
			"base_target", target,
			"targets", expandedTargets,
			"organization_id", info.OrganizationID)
	}

	return expandedTargets, nil
}

func (s *Service) resolveDiscoveryPorts(ctx context.Context, requestPorts []string) ([]string, error) {
	if len(requestPorts) > 0 {
		slog.Debug("Resolved discovery ports from request override", "ports", requestPorts)
		return requestPorts, nil
	}

	ports := s.capabilitiesProvider.GetDefaultDiscoveryPorts(ctx)
	if len(ports) == 0 {
		return nil, fleeterror.NewInternalError(discoveryPortsUnavailableError)
	}

	slog.Debug("Resolved discovery ports from plugin default scan set", "ports", ports)
	return ports, nil
}

// DiscoverWithMDNS discovers devices using mDNS
func (s *Service) DiscoverWithMDNS(ctx context.Context, r *pb.MDNSModeRequest) (<-chan *pb.DiscoverResponse, error) {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, fleeterror.NewInternalErrorf("failed to initialize resolver: %v", err)
	}

	// Create channels after validation to avoid leaking the dedupe goroutine on early returns.
	rawResultChan := make(chan *pb.DiscoverResponse)
	resultChan := dedupeDiscoverResponses(ctx, rawResultChan)

	entries := make(chan *zeroconf.ServiceEntry)
	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(r.TimeoutSeconds)*time.Second)

	go func() {
		defer cancel()
		defer close(rawResultChan)

		err := resolver.Browse(timeoutCtx, r.ServiceType, "local.", entries)
		if err != nil {
			slog.Warn("Fleet Server mDNS discovery failed", "error", err)
			select {
			case rawResultChan <- &pb.DiscoverResponse{Warning: "Fleet Server mDNS discovery failed"}:
			case <-ctx.Done():
			}
			return
		}

		for {
			select {
			case entry := <-entries:
				if entry == nil {
					return
				}

				// NOTE: mDNS records are unauthenticated — a malicious host on the
				// LAN can advertise arbitrary addresses. This is the same trust model
				// as the pre-existing IPv4 mDNS path. On-link verification would
				// require plumbing interface scope through the entire discovery stack.
				var ipAddress string
				if len(entry.AddrIPv4) > 0 {
					ipAddress = entry.AddrIPv4[0].String()
				} else {
					// Fall back to a non-link-local IPv6 address. Link-local (fe80::/10)
					// addresses require an interface scope (%eth0) that net.IP.String()
					// does not preserve, so they cannot be used for TCP connections.
					for _, addr := range entry.AddrIPv6 {
						if !addr.IsLinkLocalUnicast() {
							ipAddress = addr.String()
							break
						}
					}
					if ipAddress == "" {
						if len(entry.AddrIPv6) > 0 {
							slog.Warn("mDNS device has only link-local IPv6 addresses which require interface scope; skipping",
								"service", entry.ServiceInstanceName(),
								"ipv6_addrs", entry.AddrIPv6)
						}
						continue
					}
				}
				portStr := fmt.Sprintf("%d", entry.Port)

				s.discoverMDNSDevice(ctx, ipAddress, portStr, rawResultChan)

			case <-timeoutCtx.Done():
				return
			}
		}
	}()

	return resultChan, nil
}

// discoverAllPortsForIP probes all ports for a single IP concurrently. Raw probe results are
// fed into a buffered channel so processDiscoveredDevice is called sequentially — preventing
// duplicate discovered_device rows from concurrent port wins. Siblings are cancelled only after
// processDiscoveredDevice returns found==true, preserving fallback to other ports when the first
// raw winner is collision-skipped or otherwise non-emitting. A plugin that ignores cancellation
// may outlive this function, but retains its global probe permit until it actually returns.
// Processing failures are returned only if no sibling port successfully emits the host.
func (s *Service) discoverAllPortsForIP(ctx context.Context, ipAddr string, ports []string, resultChan chan<- *pb.DiscoverResponse) error {
	portCtx, portCancel := context.WithCancel(ctx)
	defer portCancel()

	type rawResult struct {
		device *discoverymodels.DiscoveredDevice
		port   string
	}
	rawCh := make(chan rawResult, len(ports))

	var wg sync.WaitGroup
	for _, port := range ports {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			// Acquire the global probe semaphore before dialing to bound total FD usage
			// across all concurrently probed IPs. Release it as soon as Discover returns.
			select {
			case s.probeSemaphore <- struct{}{}:
			case <-portCtx.Done():
				return
			}
			probeCtx, cancel := context.WithTimeout(portCtx, perDeviceDiscoveryTimeout)
			defer cancel()
			completed := make(chan *discoverymodels.DiscoveredDevice, 1)
			go func() {
				defer func() { <-s.probeSemaphore }()
				device, err := s.discoverer.Discover(probeCtx, ipAddr, p)
				if err != nil {
					if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
						slog.Debug("discovery failed", "ip", ipAddr, "port", p, "error", err)
					}
					device = nil
				}
				completed <- device
			}()
			select {
			case device := <-completed:
				if device == nil {
					return
				}
				select {
				case rawCh <- rawResult{device, p}:
				case <-portCtx.Done():
				}
			case <-probeCtx.Done():
				// Stop waiting even if the plugin ignores its deadline. The
				// plugin retains its permit and owns its private result buffer.
			}
		}(port)
	}

	// Only producers close rawCh. Its bounded buffer lets a late plugin return
	// without touching the response channel after this host has stopped.
	go func() {
		wg.Wait()
		close(rawCh)
	}()

	var processingErr error
	for {
		select {
		case <-portCtx.Done():
			return fmt.Errorf("host discovery stopped: %w", portCtx.Err())
		case w, ok := <-rawCh:
			if portCtx.Err() != nil {
				return fmt.Errorf("host discovery stopped: %w", portCtx.Err())
			}
			if !ok {
				return processingErr
			}
			found, err := s.processDiscoveredDevice(portCtx, w.device, ipAddr, w.port, resultChan)
			if err != nil {
				slog.Debug("failed to process discovered device", "ip", ipAddr, "port", w.port, "error", err)
				if processingErr == nil {
					processingErr = fmt.Errorf("could not save discovered device at %s", net.JoinHostPort(ipAddr, w.port))
				}
			}
			if found {
				return nil
			}
		}
	}
}

// discoverMDNSDevice ignores probe misses and warns if an identified device cannot be saved.
func (s *Service) discoverMDNSDevice(ctx context.Context, ipAddress string, port string, resultChan chan<- *pb.DiscoverResponse) {
	// Apply per-device discovery timeout to prevent individual slow devices from blocking others.
	discoveryCtx, cancel := context.WithTimeout(ctx, perDeviceDiscoveryTimeout)
	defer cancel()

	discoveredDevice, err := s.discoverer.Discover(discoveryCtx, ipAddress, port)
	if err != nil {
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			slog.Debug("Discovery failed", "ipAddress", ipAddress, "port", port, "error", err)
		}
		return
	}

	if _, err := s.processDiscoveredDevice(ctx, discoveredDevice, ipAddress, port, resultChan); err != nil {
		slog.Debug("failed to process mDNS discovered device", "ip", ipAddress, "port", port, "error", err)
		select {
		case resultChan <- &pb.DiscoverResponse{Warning: "Fleet Server mDNS discovery incomplete: could not save discovered device"}:
		case <-ctx.Done():
		}
	}
}

func (s *Service) processDiscoveredDevice(ctx context.Context, discoveredDevice *discoverymodels.DiscoveredDevice, scannedIP string, scannedPort string, resultChan chan<- *pb.DiscoverResponse) (bool, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return false, err
	}

	// Use existing device identifier if available
	deviceIdentifier := discoveredDevice.DeviceIdentifier
	trustedIdentity := deviceIdentifier != ""
	if deviceIdentifier == "" && len(discoveredDevice.Endpoints) > 0 {
		// The store reconciles the plugin-defined identity across scanned addresses.
		deviceIdentifier = id.GenerateID()
	}
	if deviceIdentifier == "" && discoveredDevice.DeviceClass == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER {
		// Containers keep one shared IP even when their HTTP/RPC ports differ.
		// Resolve them before the generic scanned-port path, which may refer to
		// an unrelated service and cannot find custom HTTP ports.
		existing, err := s.discoveredDeviceStore.GetDirectContainerByIP(ctx, info.OrganizationID, scannedIP, discoveredDevice.DriverName, discoveredDevice.Model, discoveredDevice.Manufacturer)
		switch {
		case fleeterror.IsNotFoundError(err):
			deviceIdentifier = id.GenerateID()
		case err != nil:
			return false, err
		default:
			deviceIdentifier = existing.DeviceIdentifier
			if discoveredDevice.SerialNumber == "" {
				// A controller that requires a token is rediscovered without its
				// identity. Keep the identity that pairing verified. A row with
				// no device was never verified, so let it go blank: a replaced
				// controller at this address can then pair under its own ID.
				_, linkedErr := s.deviceStore.GetDeviceByDeviceIdentifier(ctx, existing.DeviceIdentifier, info.OrganizationID)
				switch {
				case linkedErr == nil:
					trustedIdentity = true
					discoveredDevice.SerialNumber = existing.SerialNumber
					discoveredDevice.MacAddress = existing.MacAddress
					discoveredDevice.FirmwareVersion = existing.FirmwareVersion
				case !fleeterror.IsNotFoundError(linkedErr):
					return false, fleeterror.NewInternalErrorf("failed to check whether the container is paired: %v", linkedErr)
				}
			}
		}
	}
	if deviceIdentifier == "" {
		reconciledIdentifier, err := s.reconcileByMAC(ctx, discoveredDevice, info.OrganizationID, scannedIP, scannedPort)
		if err != nil {
			return false, err
		}
		reconciledByMAC := reconciledIdentifier != ""

		// Check if we've already discovered a device at this scanned IP:port
		// This prevents duplicate entries during network rescans
		// Note: We use scannedIP/scannedPort (what we scanned) not discoveredDevice IP/port
		// (which may have changed if device moved), to maintain stable identifiers per network endpoint
		existingDevice, err := s.discoveredDeviceStore.GetByIPAndPort(ctx, info.OrganizationID, scannedIP, scannedPort)
		if err != nil && !fleeterror.IsNotFoundError(err) {
			// Database error - propagate instead of silently generating new identifier
			return false, fleeterror.NewInternalErrorf("failed to check for existing device: %v", err)
		}
		if reconciledIdentifier == "" && existingDevice == nil {
			reconciledIdentifier, err = s.reconcileByIPAcrossDiscoveryPorts(ctx, discoveredDevice, info.OrganizationID, scannedIP, scannedPort)
			if err != nil {
				return false, err
			}
		}
		switch {
		case reconciledIdentifier != "":
			deviceIdentifier = reconciledIdentifier
			trustedIdentity = reconciledByMAC
			// Device moved to a new IP/port; evict stale cached handle.
			if reconciledByMAC && s.invalidateMiner != nil {
				s.invalidateMiner(models.DeviceIdentifier(reconciledIdentifier))
			}
		case existingDevice != nil:
			// Reuse the existing device_identifier to update the same row
			deviceIdentifier = existingDevice.DeviceIdentifier
			trustedIdentity = false
			slog.Debug("reusing existing device identifier for rescan",
				"scanned_ip", scannedIP,
				"scanned_port", scannedPort,
				"device_identifier", deviceIdentifier)
		default:
			// Truly first time seeing this device, generate new identifier.
			deviceIdentifier = id.GenerateID()
			slog.Debug("generated new device identifier for first discovery",
				"scanned_ip", scannedIP,
				"scanned_port", scannedPort,
				"device_identifier", deviceIdentifier)
		}

		// If reconciliation found a match and there was already a discovered_device at the
		// scanned endpoint, resolve the collision before moving the reconciled row there.
		// Unpaired stale rows can be deleted, but paired occupants must win to avoid leaving
		// multiple active discovered_device rows on the same IP:port.
		if reconciledIdentifier != "" && existingDevice != nil && existingDevice.DeviceIdentifier != reconciledIdentifier {
			_, linkedErr := s.deviceStore.GetDeviceByDeviceIdentifier(ctx, existingDevice.DeviceIdentifier, info.OrganizationID)
			switch {
			case linkedErr == nil:
				slog.Warn("skipping reconciliation because scanned endpoint is occupied by a different paired device",
					"scanned_ip", scannedIP,
					"scanned_port", scannedPort,
					"occupying_device_identifier", existingDevice.DeviceIdentifier,
					"reconciled_identifier", reconciledIdentifier)
				return false, nil
			case !fleeterror.IsNotFoundError(linkedErr):
				return false, fleeterror.NewInternalErrorf("failed to check existing device linkage during reconciliation: %v", linkedErr)
			default:
				staleID := discoverymodels.DeviceOrgIdentifier{
					DeviceIdentifier: existingDevice.DeviceIdentifier,
					OrgID:            info.OrganizationID,
				}
				if err := s.discoveredDeviceStore.SoftDelete(ctx, staleID); err != nil {
					slog.Warn("failed to soft-delete stale discovered device after reconciliation",
						"stale_device_identifier", existingDevice.DeviceIdentifier,
						"reconciled_identifier", reconciledIdentifier,
						"error", err)
				}
			}
		}
	}

	orgDeviceID := discoverymodels.DeviceOrgIdentifier{
		DeviceIdentifier: deviceIdentifier,
		OrgID:            info.OrganizationID,
	}

	// The scanned host is authoritative. A verified container RPC probe carries
	// a separate HTTP endpoint for the ProtoOS proxy; do not replace it with RPC.
	discoveredDevice.IpAddress = scannedIP
	if discoveredDevice.DeviceClass != commonpb.DeviceClass_DEVICE_CLASS_CONTAINER || discoveredDevice.RpcPort <= 0 || strconv.Itoa(int(discoveredDevice.RpcPort)) != scannedPort {
		discoveredDevice.Port = scannedPort
	}
	discoveredDevice.TrustedIdentity = trustedIdentity

	result, err := s.discoveredDeviceStore.SaveDirect(ctx, orgDeviceID, discoveredDevice)
	if err != nil {
		return false, err
	}

	minerCapabilities := s.capabilitiesProvider.GetMinerCapabilitiesForDevice(ctx, &discoveredDevice.Device)
	result.Device.Capabilities = minerCapabilities

	select {
	case resultChan <- &pb.DiscoverResponse{
		Devices: []*pb.Device{&result.Device},
	}:
	case <-ctx.Done():
	}

	return true, nil
}

// reconcileByMAC checks if a newly discovered device matches an existing paired device
// by MAC address. This handles the case where a device moved to a new IP/subnet.
// If a match is found, it returns the existing discovered_device_identifier so the
// upsert updates the old record's IP instead of creating a duplicate.
func (s *Service) reconcileByMAC(ctx context.Context, discoveredDevice *discoverymodels.DiscoveredDevice, orgID int64, newIP string, newPort string) (string, error) {
	if discoveredDevice.DeviceClass == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER || len(discoveredDevice.Endpoints) > 0 {
		return "", nil // A controller MAC does not identify the whole device.
	}
	mac := networking.NormalizeMAC(discoveredDevice.MacAddress)

	pairedDevice, err := s.deviceStore.GetPairedDeviceByMACAddress(ctx, mac, orgID, "")
	if err != nil {
		// Not found is expected for genuinely new devices
		if !fleeterror.IsNotFoundError(err) {
			return "", fleeterror.NewInternalErrorf("failed to look up paired device by MAC during reconciliation: %v", err)
		}
		return "", nil
	}

	// Cross-check serial number when available to avoid mismatches
	if discoveredDevice.SerialNumber != "" && pairedDevice.SerialNumber != "" &&
		discoveredDevice.SerialNumber != pairedDevice.SerialNumber {
		slog.Warn("MAC address matches but serial number differs, skipping reconciliation",
			"mac_address", mac,
			"discovered_serial", discoveredDevice.SerialNumber,
			"paired_serial", pairedDevice.SerialNumber,
		)
		return "", nil
	}

	slog.Info("reconciled discovered device with existing paired device by MAC address",
		"mac_address", mac,
		"paired_device_identifier", pairedDevice.DeviceIdentifier,
		"discovered_device_identifier", pairedDevice.DiscoveredDeviceIdentifier,
		"new_ip", newIP,
		"new_port", newPort,
	)

	return pairedDevice.DiscoveredDeviceIdentifier, nil
}

// reconcileByIPAcrossDiscoveryPorts reuses an existing discovered device
// identifier when the same driver/model/manufacturer is rediscovered on the
// same IP via a different canonical discovery port. This covers discovery
// drivers that probe primarily by IP and therefore cannot distinguish the same
// physical device across multiple scanned ports.
func (s *Service) reconcileByIPAcrossDiscoveryPorts(ctx context.Context, discoveredDevice *discoverymodels.DiscoveredDevice, orgID int64, scannedIP string, scannedPort string) (string, error) {
	if scannedIP == "" || scannedPort == "" || discoveredDevice.DriverName == "" {
		return "", nil
	}
	if discoveredDevice.MacAddress != "" || discoveredDevice.SerialNumber != "" {
		return "", nil
	}

	for _, port := range s.capabilitiesProvider.GetDiscoveryPorts(ctx) {
		if port == "" || port == scannedPort {
			continue
		}

		existingDevice, err := s.discoveredDeviceStore.GetByIPAndPort(ctx, orgID, scannedIP, port)
		switch {
		case fleeterror.IsNotFoundError(err):
			continue
		case err != nil:
			return "", fleeterror.NewInternalErrorf("failed to query discovered device during same-IP reconciliation: %v", err)
		}

		if existingDevice.DeviceClass != discoveredDevice.DeviceClass || existingDevice.DriverName != discoveredDevice.DriverName {
			continue
		}
		if !strings.EqualFold(existingDevice.Model, discoveredDevice.Model) {
			continue
		}
		if !strings.EqualFold(existingDevice.Manufacturer, discoveredDevice.Manufacturer) {
			continue
		}

		slog.Debug("reused discovered device for same-IP cross-port rediscovery",
			"ip_address", scannedIP,
			"driver_name", discoveredDevice.DriverName,
			"existing_port", existingDevice.Port,
			"rediscovered_port", scannedPort,
			"device_identifier", existingDevice.DeviceIdentifier)
		return existingDevice.DeviceIdentifier, nil
	}

	return "", nil
}

// Automatic miner recovery assumes an operator-controlled LAN or VPN. Discovery
// identity checks avoid probing unrelated miners; MAC/serial values are not
// cryptographic endpoint authentication.
func (s *Service) IsSameDevice(ctx context.Context, newDiscoveredDevice *discoverymodels.DiscoveredDevice, pairedDeviceIdentifier string, orgID int64) bool {
	pairedDevice, err := s.deviceStore.GetDeviceByDeviceIdentifier(ctx, pairedDeviceIdentifier, orgID)
	if err != nil {
		slog.Error("failed to get paired device", "error", err)
		return false
	}
	if pairedDevice.DeviceClass == commonpb.DeviceClass_DEVICE_CLASS_CONTAINER {
		// One stable IP represents the container; system IDs identify replaceable
		// controllers. Do not use those IDs for subnet relocation matching.
		return newDiscoveredDevice.DeviceClass == pairedDevice.DeviceClass &&
			newDiscoveredDevice.IpAddress != "" && newDiscoveredDevice.IpAddress == pairedDevice.IpAddress &&
			newDiscoveredDevice.DriverName == pairedDevice.DriverName &&
			strings.EqualFold(newDiscoveredDevice.Model, pairedDevice.Model)
	}
	candidateIdentity := stableidentity.New(newDiscoveredDevice.GetSerialNumber(), newDiscoveredDevice.GetMacAddress())
	pairedIdentity := stableidentity.New(pairedDevice.GetSerialNumber(), pairedDevice.GetMacAddress())
	identityConfirmed := candidateIdentity.Matches(pairedIdentity)
	// Stock Antminer discovery cannot report MAC/serial before authentication.
	// On the trusted miner network, permit that driver's identity-free probe,
	// then require matching authenticated identity before accepting the move.
	// Never relax the guard for conflicting or non-overlapping discovery evidence.
	identityFreeAntminer := newDiscoveredDevice.DriverName == "antminer" && pairedDevice.DriverName == "antminer" &&
		strings.TrimSpace(newDiscoveredDevice.MacAddress) == "" && strings.TrimSpace(newDiscoveredDevice.SerialNumber) == "" && pairedIdentity.Usable()
	if !identityConfirmed && !identityFreeAntminer {
		slog.Debug("skipping recovery candidate without matching discovery identity", "device_identifier", pairedDeviceIdentifier)
		return false
	}

	pairer := s.pairer

	pairedDeviceCredentials, err := s.deviceStore.GetMinerCredentials(ctx, pairedDevice, orgID)
	if err != nil {
		slog.Debug("failed to get paired device credentials", "error", err)
		return false
	}
	credentials, err := s.decryptMinerCredentials(pairedDeviceCredentials)
	if err != nil {
		slog.Error("failed to decrypt paired device credentials", "device_identifier", pairedDeviceIdentifier, "error", err)
		return false
	}

	newDiscoveredDeviceInfo, err := pairer.GetDeviceInfo(ctx, newDiscoveredDevice, credentials)
	if err != nil {
		// A recovery scan probes multiple same-driver candidates. Authentication
		// failure identifies the paired miner only when credential-free discovery
		// already supplied matching stable identity evidence.
		if fleeterror.IsAuthenticationError(err) && identityConfirmed {
			eligible, updated, reconcileErr := s.reconcileCloudAuthenticationNeeded(ctx, pairedDevice.DeviceIdentifier, orgID)
			if reconcileErr != nil {
				slog.Error("failed to reconcile pairing status to AUTHENTICATION_NEEDED",
					"device_identifier", pairedDevice.DeviceIdentifier, "error", reconcileErr)
			} else if updated {
				slog.Info("authentication failed for identity-confirmed paired device, updated pairing status",
					"device_identifier", pairedDevice.DeviceIdentifier)
			} else if !eligible {
				slog.Debug("authentication remediation skipped for ineligible pairing state",
					"device_identifier", pairedDevice.DeviceIdentifier)
			}
		}
		slog.Debug("failed to get new discovered device info",
			"device_identifier", pairedDeviceIdentifier, "error_code", fleeterror.CodeOf(err).String())
		return false
	}

	return stableidentity.New(newDiscoveredDeviceInfo.GetSerialNumber(), newDiscoveredDeviceInfo.GetMacAddress()).Matches(
		stableidentity.New(pairedDevice.GetSerialNumber(), pairedDevice.GetMacAddress()),
	)
}

// Stored credentials are encrypted at rest; the pairing driver accepts only
// plaintext credentials. A read or decryption failure must not be mistaken for
// the miner rejecting its password or downgrade its pairing status.
func (s *Service) decryptMinerCredentials(credentials *pb.Credentials) (*pb.Credentials, error) {
	if credentials == nil || credentials.Password == nil || s.encryptService == nil {
		return nil, fleeterror.NewInternalError("stored miner credentials and encryption service are required")
	}
	username, err := s.encryptService.Decrypt(credentials.Username)
	if err != nil {
		return nil, fmt.Errorf("decrypt miner username: %w", err)
	}
	password, err := s.encryptService.Decrypt(*credentials.Password)
	if err != nil {
		return nil, fmt.Errorf("decrypt miner password: %w", err)
	}
	plainPassword := string(password)
	return &pb.Credentials{Username: string(username), Password: &plainPassword}, nil
}

func (s *Service) reconcileCloudAuthenticationNeeded(ctx context.Context, deviceIdentifier string, orgID int64) (eligible bool, updated bool, err error) {
	err = s.transactor.RunInTx(ctx, func(txCtx context.Context) error {
		// RunInTx may retry this closure after a serialization failure. Do not
		// carry a result from an aborted attempt into a later ineligible one.
		eligible, updated = false, false
		locked, lockErr := s.deviceStore.LockDeviceForCloudRecoveryByIdentifier(txCtx, deviceIdentifier, orgID)
		if lockErr != nil {
			return lockErr
		}
		if !locked {
			return nil
		}

		eligible, updated, err = s.deviceStore.ReconcileCloudAuthenticationNeededPairingStatusByIdentifier(txCtx, deviceIdentifier, orgID)
		return err
	})
	return eligible, updated, err
}

// resolveDeviceIdentifiers resolves a DeviceSelector to a list of device identifiers.
// This follows the same pattern as the command service's getDeviceIDs method.
func (s *Service) resolveDeviceIdentifiers(ctx context.Context, selector *commandpb.DeviceSelector, orgID int64) ([]string, error) {
	if selector == nil {
		return nil, fleeterror.NewInvalidArgumentError("device_selector is required")
	}

	switch x := selector.SelectionType.(type) {
	case *commandpb.DeviceSelector_AllDevices:
		return s.deviceStore.GetDeviceIdentifiersByOrgWithFilter(ctx, orgID, minerFilterFromPairDeviceFilter(x.AllDevices))

	case *commandpb.DeviceSelector_IncludeDevices:
		if x.IncludeDevices == nil || len(x.IncludeDevices.DeviceIdentifiers) == 0 {
			return nil, fleeterror.NewInvalidArgumentError("include_devices selector requires at least one device identifier")
		}
		return x.IncludeDevices.DeviceIdentifiers, nil

	default:
		return nil, fleeterror.NewInvalidArgumentErrorf("unknown device selector type: %T", x)
	}
}

func minerFilterFromPairDeviceFilter(filter *commandpb.DeviceFilter) *interfaces.MinerFilter {
	minerFilter := &interfaces.MinerFilter{IncludeContainers: true}
	if filter == nil {
		return minerFilter
	}
	minerFilter.PairingStatuses = filter.PairingStatus
	minerFilter.ModelNames = filter.Models
	minerFilter.ManufacturerNames = filter.Manufacturers
	if len(filter.DeviceStatus) > 0 {
		minerFilter.DeviceStatusFilter = make([]models.MinerStatus, 0, len(filter.DeviceStatus))
		for _, status := range filter.DeviceStatus {
			minerFilter.DeviceStatusFilter = append(minerFilter.DeviceStatusFilter, deviceStatusFilterToMinerStatus(status))
		}
	}
	return minerFilter
}

func deviceStatusFilterToMinerStatus(status fleetmanagementv1.DeviceStatus) models.MinerStatus {
	//nolint:exhaustive // Unknown or unspecified device statuses map to UNKNOWN.
	switch status {
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_ONLINE:
		return models.MinerStatusActive
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_OFFLINE:
		return models.MinerStatusOffline
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_MAINTENANCE:
		return models.MinerStatusMaintenance
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_ERROR:
		return models.MinerStatusError
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_INACTIVE:
		return models.MinerStatusInactive
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_NEEDS_MINING_POOL:
		return models.MinerStatusNeedsMiningPool
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_UPDATING:
		return models.MinerStatusUpdating
	case fleetmanagementv1.DeviceStatus_DEVICE_STATUS_REBOOT_REQUIRED:
		return models.MinerStatusRebootRequired
	default:
		return models.MinerStatusUnknown
	}
}

func (s *Service) PairDevices(ctx context.Context, r *pb.PairRequest) (*pb.PairResponse, error) {
	return s.pairDevices(ctx, r, false)
}

// PairDevicesAllowAllFailed preserves the normal PairDevices behavior except
// that a selector with concrete device matches but zero successful pairings
// returns those failed IDs instead of a unary error. The mixed fleet-node/cloud
// handler uses this only after at least one remote pairing has already succeeded,
// so the client receives one partial-success response for the whole request.
func (s *Service) PairDevicesAllowAllFailed(ctx context.Context, r *pb.PairRequest) (*pb.PairResponse, error) {
	return s.pairDevices(ctx, r, true)
}

func (s *Service) pairDevices(ctx context.Context, r *pb.PairRequest, allowAllFailed bool) (*pb.PairResponse, error) {
	info, err := session.GetInfo(ctx)
	if err != nil {
		return nil, err
	}

	// Resolve device selector to identifiers
	deviceIdentifiers, err := s.resolveDeviceIdentifiers(ctx, r.DeviceSelector, info.OrganizationID)
	if err != nil {
		return nil, err
	}

	if len(deviceIdentifiers) == 0 {
		return nil, fleeterror.NewInvalidArgumentError("no devices match the selector")
	}

	successfulIDs := make([]models.DeviceIdentifier, 0, len(deviceIdentifiers))
	telemetryDeviceIDs := make([]models.DeviceIdentifier, 0, len(deviceIdentifiers))
	failedIDs := make([]string, 0, len(deviceIdentifiers))

	credentials := r.Credentials

	// Deduplicate to prevent concurrent pairDevice calls against the same physical device.
	// We check both exact identifier strings and IP+port because different identifiers can
	// alias to the same physical device (e.g., duplicate discovered_device rows for the same
	// network endpoint). Concurrent pairing of aliases races key rotation, credential upserts,
	// and pairing-state updates.
	seenIDs := make(map[string]struct{}, len(deviceIdentifiers))
	seenEndpoints := make(map[string]struct{}, len(deviceIdentifiers))
	uniqueIDs := deviceIdentifiers[:0:0]
	for _, id := range deviceIdentifiers {
		if _, ok := seenIDs[id]; ok {
			continue
		}
		seenIDs[id] = struct{}{}

		dd, ddErr := s.discoveredDeviceStore.GetDevice(ctx, discoverymodels.DeviceOrgIdentifier{
			DeviceIdentifier: id,
			OrgID:            info.OrganizationID,
		})
		if ddErr == nil {
			// Cloud pairing dials the IP via plugin RPC; remote-origin
			// rows must route through PairDeviceToFleetNode instead.
			if dd.DiscoveredByFleetNodeID != nil {
				slog.Warn("refusing to pair remote-fleet-node-reported device via cloud pairing; use PairDeviceToFleetNode",
					"device_identifier", id,
					"fleet_node_id", *dd.DiscoveredByFleetNodeID,
				)
				failedIDs = append(failedIDs, id)
				continue
			}
			endpoint := dd.IpAddress + ":" + dd.Port
			if _, ok := seenEndpoints[endpoint]; ok {
				slog.Warn("skipping duplicate physical device (same IP:port) in PairDevices request",
					"device_identifier", id,
					"endpoint", endpoint,
				)
				failedIDs = append(failedIDs, id)
				continue
			}
			seenEndpoints[endpoint] = struct{}{}
		}
		uniqueIDs = append(uniqueIDs, id)
	}
	deviceIdentifiers = uniqueIDs

	// Pair devices concurrently — each device involves a plugin RPC + DB writes.
	// Semaphore mirrors the discovery pattern to cap simultaneous RPCs/DB connections.
	var mu sync.Mutex
	var wg sync.WaitGroup
	semaphore := make(chan struct{}, concurrentDiscoveryLimit)

	for _, deviceID := range deviceIdentifiers {
		select {
		case <-ctx.Done():
			slog.Debug("Pairing context canceled, stopping device pairing")
		case semaphore <- struct{}{}:
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				defer func() { <-semaphore }()
				defer func() {
					if r := recover(); r != nil {
						slog.Error("panic in pairing worker",
							"device_identifier", id,
							"panic_type", fmt.Sprintf("%T", r),
							"stack", string(debug.Stack()))
						mu.Lock()
						failedIDs = append(failedIDs, id)
						mu.Unlock()
					}
				}()

				deviceCtx, cancel := context.WithTimeout(ctx, perDevicePairingTimeout)
				defer cancel()

				persistedDeviceID, stage, err := s.pairDevice(deviceCtx, id, info.OrganizationID, credentials)
				if err != nil {
					slog.Error("failed to pair device", "device_identifier", id, "stage", stage, "error_code", fleeterror.CodeOf(err).String())
					mu.Lock()
					failedIDs = append(failedIDs, id)
					mu.Unlock()
					return
				}

				// Evict stale cached handle; pairing wrote new credentials/IP to DB.
				if s.invalidateMiner != nil {
					s.invalidateMiner(persistedDeviceID)
				}

				// shouldScheduleTelemetryForDevice may hit the DB — call outside the lock.
				// Use parent ctx: deviceCtx budget is spent on pairDevice and may be expired.
				shouldSchedule, scheduleErr := s.shouldScheduleTelemetryForDevice(ctx, persistedDeviceID, info.OrganizationID)

				mu.Lock()
				defer mu.Unlock()
				successfulIDs = append(successfulIDs, persistedDeviceID)
				if scheduleErr != nil {
					slog.Warn("failed to determine whether paired device should be scheduled for telemetry",
						"device_identifier", persistedDeviceID,
						"error", scheduleErr)
					return
				}
				if shouldSchedule {
					telemetryDeviceIDs = append(telemetryDeviceIDs, persistedDeviceID)
				}
			}(deviceID)
		}
		if ctx.Err() != nil {
			break
		}
	}
	wg.Wait()

	// Partial success is valid
	if len(successfulIDs) == 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				return nil, fleeterror.NewPlainError("pairing deadline exceeded", connect.CodeDeadlineExceeded).WithCallerStackTrace()
			}
			return nil, fleeterror.NewCanceledError()
		}
		if allowAllFailed {
			return &pb.PairResponse{
				FailedDeviceIds: failedIDs,
			}, nil
		}
		return nil, fleeterror.NewInternalError("Failed to pair any devices")
	}

	configDeviceIDs := make([]string, 0, len(successfulIDs))
	for _, deviceID := range successfulIDs {
		configDeviceIDs = append(configDeviceIDs, string(deviceID))
	}
	s.reapplyRigConfigBestEffort(ctx, info.OrganizationID, info.UserID, configDeviceIDs)
	if len(telemetryDeviceIDs) > 0 {
		if err := s.listener.AddDevices(ctx, telemetryDeviceIDs...); err != nil {
			slog.Error("failed to add devices to telemetry scheduler", "error", err)
			return nil, fleeterror.NewInternalErrorf("failed to add devices to telemetry scheduler: %v", err)
		}
	}

	return &pb.PairResponse{
		FailedDeviceIds: failedIDs,
	}, nil
}

func (s *Service) reapplyRigConfigBestEffort(ctx context.Context, orgID, userID int64, deviceIdentifiers []string) {
	if s.rigConfigReapplier == nil || len(deviceIdentifiers) == 0 {
		return
	}
	s.rigConfigReapplier(context.WithoutCancel(ctx), orgID, userID, deviceIdentifiers)
}

func (s *Service) shouldScheduleTelemetryForDevice(ctx context.Context, deviceID models.DeviceIdentifier, orgID int64) (bool, error) {
	statusProvider, ok := s.deviceStore.(devicePairingStatusProvider)
	if !ok {
		return true, nil
	}

	pairingStatus, err := statusProvider.GetDevicePairingStatusByIdentifier(ctx, string(deviceID), orgID)
	if err != nil {
		if fleeterror.IsNotFoundError(err) {
			// Some tests use mocked pairers that don't persist the device row. In that case
			// preserve the pre-existing behavior and allow telemetry scheduling.
			return true, nil
		}
		return false, err
	}

	if !shouldScheduleTelemetryForPairingStatus(pairingStatus) {
		slog.Info("skipping telemetry scheduling for device that is not fully paired",
			"device_identifier", deviceID,
			"pairing_status", pairingStatus)
		return false, nil
	}

	return true, nil
}

func shouldScheduleTelemetryForPairingStatus(pairingStatus string) bool {
	return pairingStatus == StatusPaired || pairingStatus == StatusDefaultPassword
}

// isCredentialsRequiredError checks if an error indicates that credentials are required but not provided
func isCredentialsRequiredError(err error) bool {
	if err == nil {
		return false
	}

	var fleetErr fleeterror.FleetError
	if errors.As(err, &fleetErr) {
		// Check for invalid_argument error with "credentials are required" message
		return fleetErr.GRPCCode == connect.CodeInvalidArgument &&
			strings.Contains(strings.ToLower(fleetErr.DebugMessage), "credentials are required")
	}

	// Also check the error message string directly for wrapped errors
	return strings.Contains(strings.ToLower(err.Error()), "credentials are required") &&
		strings.Contains(strings.ToLower(err.Error()), "invalid_argument")
}

// isAlreadyPairedKeyRotationError checks for plugin errors emitted when a device is
// already paired and the caller did not provide credentials needed to rotate keys.
// Treating this as an idempotent no-op prevents rediscovered paired devices from
// causing the entire batch Pair request to fail.
func isAlreadyPairedKeyRotationError(err error) bool {
	if err == nil {
		return false
	}

	message := strings.ToLower(err.Error())
	return strings.Contains(message, "already paired") &&
		strings.Contains(message, "key rotation") &&
		strings.Contains(message, "valid credentials")
}

// handleAuthenticationRequiredPairing inserts a device and creates a pairing record with AUTHENTICATION_NEEDED status
func (s *Service) handleAuthenticationRequiredPairing(ctx context.Context, discoveredDevice *discoverymodels.DiscoveredDevice) error {
	originalIdentifier := discoveredDevice.DeviceIdentifier
	expected := proto.CloneOf(&discoveredDevice.Device)
	expectedFleetNodeID := discoveredDevice.DiscoveredByFleetNodeID
	if err := s.transactor.RunInTx(ctx, func(ctx context.Context) error {
		// Restore original identifier so retries after serialization failures start with clean state.
		discoveredDevice.DeviceIdentifier = originalIdentifier
		if err := s.discoveredDeviceStore.LockPairingSnapshot(ctx, discoverymodels.DeviceOrgIdentifier{OrgID: discoveredDevice.OrgID, DeviceIdentifier: originalIdentifier}, expected, expectedFleetNodeID); err != nil {
			return err
		}

		reconciledIdentifier, err := s.reconcileByMAC(ctx, discoveredDevice, discoveredDevice.OrgID, discoveredDevice.IpAddress, discoveredDevice.Port)
		if err != nil {
			return err
		}
		if reconciledIdentifier != "" {
			discoveredDevice.DeviceIdentifier = reconciledIdentifier
		}

		// Check if device already exists (e.g., from a previous discovery attempt)
		existingDevice, err := s.deviceStore.GetDeviceByDeviceIdentifier(ctx, discoveredDevice.DeviceIdentifier, discoveredDevice.OrgID)
		if err != nil && !fleeterror.IsNotFoundError(err) {
			return fleeterror.NewInternalErrorf("failed to check if device exists: %v", err)
		}

		if existingDevice == nil {
			// Device doesn't exist yet, insert it
			if err := s.deviceStore.InsertDevice(ctx, &discoveredDevice.Device, discoveredDevice.OrgID, discoveredDevice.DeviceIdentifier); err != nil {
				return fleeterror.NewInternalErrorf("failed to insert device: %v", err)
			}
		}
		// A failed login cannot establish replacement identity for an existing
		// miner. The conditional write also protects a concurrent successful pair
		// and holds the device lock through the remaining worker-name update.
		applied, err := s.deviceStore.SetDevicePairingAuthNeededIfNotPaired(ctx, &discoveredDevice.Device, discoveredDevice.OrgID)
		if err != nil {
			return fleeterror.NewInternalErrorf("failed to set auth-needed pairing: %v", err)
		}
		if !applied {
			return nil
		}

		if workerName := networking.NormalizeMAC(discoveredDevice.MacAddress); workerName != "" {
			if _, err := s.deviceStore.InitializeWorkerName(ctx, discoveredDevice.OrgID, models.DeviceIdentifier(discoveredDevice.DeviceIdentifier), workerName); err != nil {
				return err
			}
		}

		return nil
	}); err != nil {
		return err
	}

	s.optionsCache.Invalidate(discoveredDevice.OrgID)
	return nil
}

const (
	pairStageLoad     = "load"
	pairStageActivate = "activate"
	pairStageDriver   = "driver"
	pairStageSave     = "save"
)

// pairDevice also returns the failed stage as a fixed label, because error
// text can contain credentials and must stay out of logs.
func (s *Service) pairDevice(ctx context.Context, deviceID string, orgID int64, credentials *pb.Credentials) (models.DeviceIdentifier, string, error) {
	orgDeviceID := discoverymodels.DeviceOrgIdentifier{
		DeviceIdentifier: deviceID,
		OrgID:            orgID,
	}

	existingDevice, err := s.deviceStore.GetDeviceByDeviceIdentifier(ctx, deviceID, orgID)
	if err != nil && !fleeterror.IsNotFoundError(err) {
		return "", pairStageLoad, fleeterror.NewInternalErrorf("error getting existing device from store: %v", err)
	}
	knownPairedDevice := false
	if existingDevice != nil {
		statusProvider, ok := s.deviceStore.(devicePairingStatusProvider)
		if ok {
			pairingStatus, statusErr := statusProvider.GetDevicePairingStatusByIdentifier(ctx, deviceID, orgID)
			if statusErr != nil && !fleeterror.IsNotFoundError(statusErr) {
				return "", pairStageLoad, fleeterror.NewInternalErrorf("error getting existing device pairing status: %v", statusErr)
			}
			knownPairedDevice = pairingStatus == StatusPaired ||
				pairingStatus == StatusAuthenticationNeeded ||
				pairingStatus == StatusDefaultPassword
		} else {
			knownPairedDevice = true
		}
	}

	discoveredDevice, err := s.discoveredDeviceStore.GetDevice(ctx, orgDeviceID)
	if err != nil {
		return "", pairStageLoad, fleeterror.NewInternalErrorf("error getting device from store: %v", err)
	}

	pairer := s.pairer

	discoveredDevice.IsActive = true
	err = s.discoveredDeviceStore.ActivateDirect(ctx, orgDeviceID)
	if err != nil {
		return "", pairStageActivate, fleeterror.NewInternalErrorf("error activating discovered device: %v", err)
	}

	if err := pairer.PairDevice(ctx, discoveredDevice, credentials); err != nil {
		// Check if this is a "credentials required" error (not wrong credentials, but missing credentials)
		if isCredentialsRequiredError(err) {
			// Device needs authentication but no credentials were provided
			// Insert device and mark as AUTHENTICATION_NEEDED so it shows up in the UI
			slog.Info("device requires authentication, marking as AUTHENTICATION_NEEDED",
				"device_identifier", discoveredDevice.DeviceIdentifier,
				"driver_name", discoveredDevice.DriverName)

			if txErr := s.handleAuthenticationRequiredPairing(ctx, discoveredDevice); txErr != nil {
				slog.Error("failed to create AUTHENTICATION_NEEDED pairing record",
					"device_identifier", discoveredDevice.DeviceIdentifier,
					"error", txErr)
				return "", pairStageSave, txErr
			}

			return models.DeviceIdentifier(discoveredDevice.DeviceIdentifier), "", nil
		}

		// Discovery can legitimately return devices that are already paired.
		// If the caller did not provide credentials, treat explicit key-rotation
		// auth failures on known devices as a no-op so Pair remains idempotent.
		if credentials == nil && knownPairedDevice && isAlreadyPairedKeyRotationError(err) {
			slog.Info("pair request targeted an already paired device without rotation credentials; treating as already paired",
				"device_identifier", discoveredDevice.DeviceIdentifier,
				"driver_name", discoveredDevice.DriverName)
			return models.DeviceIdentifier(discoveredDevice.DeviceIdentifier), "", nil
		}
		if credentials == nil && isAlreadyPairedKeyRotationError(err) {
			slog.Info("device is already paired externally, marking as AUTHENTICATION_NEEDED",
				"device_identifier", discoveredDevice.DeviceIdentifier,
				"driver_name", discoveredDevice.DriverName)

			if txErr := s.handleAuthenticationRequiredPairing(ctx, discoveredDevice); txErr != nil {
				slog.Error("failed to create AUTHENTICATION_NEEDED pairing record for externally paired device",
					"device_identifier", discoveredDevice.DeviceIdentifier,
					"error", txErr)
				return "", pairStageSave, txErr
			}

			return models.DeviceIdentifier(discoveredDevice.DeviceIdentifier), "", nil
		}

		// Preserve authentication errors - don't wrap them
		if fleeterror.IsAuthenticationError(err) || fleeterror.IsForbiddenError(err) || fleeterror.IsFailedPreconditionError(err) {
			return "", pairStageDriver, err
		}
		return "", pairStageDriver, fleeterror.NewInternalErrorf("pairing device %s: %v", discoveredDevice.DeviceIdentifier, err)
	}

	// Only fetch device info when PairDevice didn't return a firmware version.
	if discoveredDevice.FirmwareVersion == "" {
		updatedDeviceInfo, infoErr := pairer.GetDeviceInfo(ctx, discoveredDevice, credentials)
		if infoErr != nil {
			slog.Warn("failed to get device info after pairing, continuing without firmware version",
				"device_identifier", discoveredDevice.DeviceIdentifier,
				"error_code", fleeterror.CodeOf(infoErr).String())
		}
		if updatedDeviceInfo != nil {
			discoveredDevice.FirmwareVersion = updatedDeviceInfo.FirmwareVersion
		}
	}

	// Save updated device info (firmware version, serial number, MAC address) back to discovered_device table
	finalDeviceID := discoverymodels.DeviceOrgIdentifier{
		DeviceIdentifier: discoveredDevice.DeviceIdentifier,
		OrgID:            orgID,
	}
	_, err = s.discoveredDeviceStore.Save(ctx, finalDeviceID, discoveredDevice)
	if err != nil {
		return "", pairStageSave, fleeterror.NewInternalErrorf("error saving updated device info after pairing: %v", err)
	}

	s.optionsCache.Invalidate(orgID)
	return models.DeviceIdentifier(discoveredDevice.DeviceIdentifier), "", nil
}
