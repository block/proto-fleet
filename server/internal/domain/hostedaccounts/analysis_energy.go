package hostedaccounts

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts/reporting"
)

func loadAnalysisEnergyContext(ctx context.Context, q sqlc.Querier, org int64, e miningEstate, site int64, p reporting.Period) (reporting.Inputs, error) {
	ctx, cancel := context.WithTimeout(ctx, selectedReportContextTimeout)
	defer cancel()
	var out reporting.Inputs
	row, err := q.LockReportingInputsForShare(ctx, sqlc.LockReportingInputsForShareParams{OrganizationID: org, AccountID: e.account.ID})
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(row.Configuration, &out.Configuration); err != nil {
		return out, fmt.Errorf("decode energy reporting configuration: %w", err)
	}
	authority, err := e.physicalReadAuthority()
	if err != nil {
		return out, err
	}
	size, err := q.AccountAnalysisEnergyContextSize(ctx, sqlc.AccountAnalysisEnergyContextSizeParams{OrganizationID: org, AccountID: e.account.ID, SiteFilter: site, PolicyRestricted: e.policy.EffectiveRestricted, PolicySites: e.policy.EffectiveSiteIDs, HostAuthority: authority, PeriodStart: p.Start, PeriodEnd: p.End, StartSeconds: p.Start.Unix(), StartNanos: int64(p.Start.Nanosecond()), EndSeconds: p.End.Unix(), EndNanos: int64(p.End.Nanosecond())})
	if err != nil {
		return out, err
	}
	if size.PayloadBytes > selectedReportInputBytes || size.FactCount > (selectedReportInputHeapBytes-8*reporting.MaxReportingConfigurationBytes-8*size.PayloadBytes-6*size.IdentityBytes)/2048 {
		return out, fleeterror.NewFailedPreconditionError("selected energy input exceeds byte or heap budget")
	}
	args := sqlc.ListAccountAnalysisEnergyContextMetadataParams{OrganizationID: org, AccountID: e.account.ID, SiteFilter: site, PolicyRestricted: e.policy.EffectiveRestricted, PolicySites: e.policy.EffectiveSiteIDs, HostAuthority: authority, PeriodStart: p.Start, PeriodEnd: p.End, StartSeconds: p.Start.Unix(), StartNanos: int64(p.Start.Nanosecond()), EndSeconds: p.End.Unix(), EndNanos: int64(p.End.Nanosecond()), PageLimit: max(1, size.FactCount)}
	meta := make([]reportingFactMetadata, 0, int(size.FactCount))
	if err := ctx.Err(); err != nil {
		return out, fmt.Errorf("select energy context: %w", err)
	}
	rows, err := q.ListAccountAnalysisEnergyContextMetadata(ctx, args)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		meta = append(meta, reportingFactMetadata{r.RowID.Int64, reporting.FactKind(r.Kind), r.FactID, r.PayloadBytes.Int64})
	}
	if int64(len(meta)) != size.FactCount {
		return out, fmt.Errorf("energy context changed under revision lock")
	}
	err = streamReportingContextFacts(ctx, q, org, e.account.ID, meta, func(f reporting.Fact) error {
		_, value, err := reporting.DecodeFact(f.Kind, f.Payload)
		if err != nil {
			return err
		}
		switch value := value.(type) {
		case reporting.Order:
			out.Orders = append(out.Orders, value)
		case reporting.CoverageSegment:
			out.Coverage = append(out.Coverage, value)
		case reporting.MeterInterval:
			out.Meters = append(out.Meters, value)
		default:
			return fmt.Errorf("unexpected energy input kind %q", f.Kind)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	// Recalls and placement changes can close an allocation while its coverage
	// stays open; report preparation rejects that state, and so must analysis.
	if err := validateCoverageAllocations(ctx, q, org, e.account.ID, out.Coverage); err != nil {
		if fleeterror.IsForbiddenError(err) || fleeterror.IsInvalidArgumentError(err) {
			return out, fleeterror.NewFailedPreconditionError("commercial coverage exceeds its evidenced allocation interval; coverage must be repaired before energy can be analyzed")
		}
		return out, err
	}
	out.Meters, err = withFleetMeterIntervals(ctx, q, org, out, p.Start, p.End, p.AsOf)
	return out, err
}

// equipmentEnergyLine is the estimated energy of one covered asset in one
// site and container. Hours is the number of whole covered hours in the range.
type equipmentEnergyLine struct {
	Kind                   int32
	Asset, Site, Container int64
	Hours, PowerHours      int64
	// PartialHours are hours with power data where a part of the asset did
	// not report. The estimate for those hours can be too high or too low.
	PartialHours int64
	WattHours    float64
}

// analysisEquipmentEnergy estimates energy from the mean sampled power of each
// whole hour that the coverage of an asset has in the range. The mean of the
// available samples counts for the full hour, so an hour with few samples can
// be too high or too low. An hour with no power sample adds nothing.
func analysisEquipmentEnergy(ctx context.Context, q sqlc.Querier, org, account int64, coverage []reporting.CoverageSegment, start, end, asOf time.Time) ([]equipmentEnergyLine, error) {
	type key struct {
		kind                   int32
		asset, site, container int64
	}
	type window struct {
		key
		interval int64
		from, to time.Time
	}
	windows := make([]window, 0, len(coverage))
	for _, c := range coverage {
		w := window{key{c.Kind, c.AssetID, c.SiteID, c.ContainerID}, c.AllocationIntervalID, c.Start, end}
		if w.from.Before(start) {
			w.from = start
		}
		if !c.End.IsZero() && c.End.Before(w.to) {
			w.to = c.End
		}
		if w.to.After(w.from) {
			windows = append(windows, w)
		}
	}
	// Coverage records that touch for the same allocation and placement are one
	// window. Rounding each record alone would drop the hour that they share.
	slices.SortFunc(windows, func(a, b window) int {
		return cmp.Or(cmp.Compare(a.interval, b.interval), cmp.Compare(a.site, b.site), cmp.Compare(a.container, b.container),
			cmp.Compare(a.kind, b.kind), cmp.Compare(a.asset, b.asset), a.from.Compare(b.from))
	})
	merged := windows[:0]
	for _, w := range windows {
		if n := len(merged) - 1; n >= 0 && merged[n].interval == w.interval && merged[n].key == w.key && !w.from.After(merged[n].to) {
			if w.to.After(merged[n].to) {
				merged[n].to = w.to
			}
			continue
		}
		merged = append(merged, w)
	}
	lines := []equipmentEnergyLine{}
	index := map[key]int{}
	args := sqlc.ListAccountAnalysisPowerHoursParams{OrganizationID: org, AccountID: account, AsOf: asOf}
	for _, w := range merged {
		from, to := w.from, w.to.Truncate(time.Hour)
		if hour := from.Truncate(time.Hour); hour.Before(from) {
			from = hour.Add(time.Hour)
		}
		if !to.After(from) {
			continue
		}
		i, ok := index[w.key]
		if !ok {
			i = len(lines)
			index[w.key] = i
			lines = append(lines, equipmentEnergyLine{Kind: w.kind, Asset: w.asset, Site: w.site, Container: w.container})
		}
		lines[i].Hours += int64(to.Sub(from) / time.Hour)
		args.Ordinals = append(args.Ordinals, int32(i)) //nolint:gosec // bounded by the selected energy input budget
		args.IntervalIds = append(args.IntervalIds, w.interval)
		args.WindowStarts = append(args.WindowStarts, from)
		args.WindowEnds = append(args.WindowEnds, to)
	}
	if len(lines) == 0 {
		return lines, nil
	}
	rows, err := q.ListAccountAnalysisPowerHours(ctx, args)
	if err != nil {
		return nil, fmt.Errorf("list account power hours: %w", err)
	}
	for _, r := range rows {
		lines[r.Ordinal].PowerHours += r.PowerHours
		lines[r.Ordinal].PartialHours += r.PartialHours
		lines[r.Ordinal].WattHours += r.WattHours
	}
	slices.SortFunc(lines, func(a, b equipmentEnergyLine) int {
		return cmp.Or(cmp.Compare(a.Site, b.Site), cmp.Compare(a.Container, b.Container), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Asset, b.Asset))
	})
	return lines, nil
}
