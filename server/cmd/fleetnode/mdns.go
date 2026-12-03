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
	reports, truncated := r.probeMDNSEntries(ctx, scope, entries, logger)
	if err := ctx.Err(); err != nil {
		return reports, truncated, fmt.Errorf("mDNS discovery stopped: %w", err)
	}
	return reports, truncated, nil
}

func (r *RunCmd) probeMDNSEntries(ctx context.Context, scope discoveryranges.Scope, entries <-chan *zeroconf.ServiceEntry, logger *slog.Logger) ([]*pb.DiscoveredDeviceReport, bool) {
	endpoints := func(yield func(endpoint) bool) {
		for entry := range entries {
			if entry.Port < 1 || entry.Port > 65535 {
				continue
			}
			port := strconv.Itoa(entry.Port)
			for _, ip := range entry.AddrIPv4 {
				addr, ok := netip.AddrFromSlice(ip)
				addr = addr.Unmap()
				if ok && scope.Contains(addr) && !yield(endpoint{ip: addr.String(), port: port}) {
					return
				}
			}
		}
	}
	return fanOutProbes(ctx, endpoints, probeConcurrency, r.discoverer.Probe, logger)
}
