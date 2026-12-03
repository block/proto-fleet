package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"strconv"
	"time"

	"github.com/grandcat/zeroconf"

	pb "github.com/block/proto-fleet/server/generated/grpc/fleetnodegateway/v1"
	pairingpb "github.com/block/proto-fleet/server/generated/grpc/pairing/v1"
	"github.com/block/proto-fleet/server/internal/domain/discoveryranges"
)

// Use the discovery target budget for both service entries and unique endpoints.
const maxMDNSDiscoveryItems = maxIPsPerCommand

func (r *RunCmd) discoverMDNS(ctx context.Context, req *pairingpb.MDNSModeRequest, logger *slog.Logger) ([]*pb.DiscoveredDeviceReport, bool, error) {
	if req.GetServiceType() == "" || req.GetTimeoutSeconds() <= 0 {
		return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "mDNS discovery requires a service type and a positive timeout")
	}
	scope, err := r.effectiveDiscoveryScope()
	if err != nil {
		return nil, false, cmdErr(pb.AckCode_ACK_CODE_BAD_REQUEST, "%s", err)
	}
	if scope.Empty() {
		return nil, false, cmdErr(pb.AckCode_ACK_CODE_AGENT_INCAPABLE, "configure discovery-ranges before discovering new miners")
	}
	resolver, err := zeroconf.NewResolver(zeroconf.SelectIPTraffic(zeroconf.IPv4))
	if err != nil {
		return nil, false, fmt.Errorf("initialize mDNS resolver: %w", err)
	}
	browseCtx, cancel := context.WithTimeout(ctx, time.Duration(req.GetTimeoutSeconds())*time.Second)
	entries := make(chan *zeroconf.ServiceEntry)
	defer func() {
		cancel()
		// The resolver can block sending a result before it can close the socket.
		for range entries {
		}
	}()
	if err := resolver.Browse(browseCtx, req.GetServiceType(), "local.", entries); err != nil {
		return nil, false, fmt.Errorf("browse for mDNS services: %w", err)
	}
	reports, truncated, limitErr := r.probeMDNSEntries(ctx, cancel, scope, entries, logger)
	if err := ctx.Err(); err != nil {
		return reports, truncated, fmt.Errorf("mDNS discovery stopped: %w", err)
	}
	return reports, truncated, limitErr
}

func (r *RunCmd) probeMDNSEntries(ctx context.Context, cancelBrowse context.CancelFunc, scope discoveryranges.Scope, entries <-chan *zeroconf.ServiceEntry, logger *slog.Logger) ([]*pb.DiscoveredDeviceReport, bool, error) {
	var limitErr error
	endpoints := func(yield func(endpoint) bool) {
		// Stop browsing before waiting for the admitted probes to finish.
		defer cancelBrowse()
		seen := make(map[endpoint]struct{})
		for range maxMDNSDiscoveryItems {
			var entry *zeroconf.ServiceEntry
			select {
			case <-ctx.Done():
				return
			case next, ok := <-entries:
				if !ok {
					return
				}
				entry = next
			}
			if entry.Port < 1 || entry.Port > 65535 {
				continue
			}
			port := strconv.Itoa(entry.Port)
			for _, ip := range entry.AddrIPv4 {
				addr, ok := netip.AddrFromSlice(ip)
				addr = addr.Unmap()
				if !ok || !scope.Contains(addr) {
					continue
				}
				key := endpoint{ip: addr.String(), port: port}
				if _, duplicate := seen[key]; duplicate {
					continue
				}
				seen[key] = struct{}{}
				if !yield(key) {
					return
				}
				if len(seen) == maxMDNSDiscoveryItems {
					limitErr = cmdErr(pb.AckCode_ACK_CODE_PARTIAL, "mDNS discovery reached the limit of %d unique endpoints", maxMDNSDiscoveryItems)
					return
				}
			}
		}
		limitErr = cmdErr(pb.AckCode_ACK_CODE_PARTIAL, "mDNS discovery reached the limit of %d service entries", maxMDNSDiscoveryItems)
	}
	reports, truncated := fanOutProbes(ctx, endpoints, probeConcurrency, r.discoverer.Probe, logger)
	return reports, truncated, limitErr
}
