package hostedaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts/reporting"
)

const selectedReportInputBytes int64 = 32 << 20
const selectedReportInputHeapBytes int64 = 256 << 20
const selectedReportContextTimeout = 45 * time.Second

type reportingContext struct {
	Revision int64
	Inputs   reporting.Inputs
	metadata []reportingFactMetadata
	// fleetMeters are the meter intervals that Fleet derived from the facility
	// meter hold. They are in Inputs.Meters but are not stored facts.
	fleetMeters []reporting.MeterInterval
}

// latestReportInput loads the inputs of a report. meterCutoff is the evidence
// cutoff of the report: a clock skew allowance can put period.AsOf after it.
func latestReportInput(ctx context.Context, q sqlc.Querier, a reportingAccess, revision int64, period reporting.Period, meterCutoff time.Time) (reportingContext, error) {
	ctx, cancel := context.WithTimeout(ctx, selectedReportContextTimeout)
	defer cancel()
	var zero reportingContext
	row, err := q.LockReportingInputsForShare(ctx, sqlc.LockReportingInputsForShareParams{OrganizationID: a.account.OrganizationID, AccountID: a.account.ID})
	if err != nil {
		return zero, accessError(err)
	}
	if !a.sitesAllowed(row.SiteIds) {
		return zero, denied()
	}
	if row.Revision != revision {
		return zero, reportingConflict()
	}
	if err = lockReportingFactDevices(ctx, q, a, nil); err != nil {
		return zero, err
	}
	if err = validateReportingExternalWitnesses(ctx, q, a); err != nil {
		return zero, err
	}
	var config reporting.Configuration
	if err = json.Unmarshal(row.Configuration, &config); err != nil {
		return zero, fmt.Errorf("decode reporting configuration: %w", err)
	}
	out, err := loadReportingContext(ctx, q, row.OrganizationID, row.AccountID, config, period, meterCutoff)
	out.Revision = row.Revision
	return out, err
}

// loadReportingContext requires its caller to hold the shared input header lock.
// Admission is the caller's responsibility; this helper performs no actor checks.
// It reads the facility meter hold as of meterCutoff, not as of p.AsOf.
func loadReportingContext(ctx context.Context, q sqlc.Querier, org, account int64, config reporting.Configuration, p reporting.Period, meterCutoff time.Time) (reportingContext, error) {
	var out reportingContext
	out.Inputs.Configuration = config
	start := p.Start
	if p.Kind == "annual" {
		loc, err := time.LoadLocation(p.Timezone)
		if err != nil {
			return out, fmt.Errorf("report context timezone: %w", err)
		}
		start = p.Start.In(loc).AddDate(-1, 0, 0)
	}
	size, err := q.ReportingContextSize(ctx, sqlc.ReportingContextSizeParams{OrganizationID: org, AccountID: account, WindowStart: start, WindowSeconds: start.Unix(), WindowNanos: int64(start.Nanosecond()), PeriodEnd: p.End, AsOf: p.AsOf, EndSeconds: p.End.Unix(), EndNanos: int64(p.End.Nanosecond())})
	if err != nil {
		return out, err
	}
	if size.PayloadBytes > selectedReportInputBytes || size.FactCount > (selectedReportInputHeapBytes-8*reporting.MaxReportingConfigurationBytes-8*size.PayloadBytes-6*size.IdentityBytes)/2048 {
		return out, fleeterror.NewFailedPreconditionError("selected report input exceeds byte or heap budget")
	}
	args := sqlc.ListReportingContextMetadataParams{OrganizationID: org, AccountID: account, WindowStart: start, WindowSeconds: start.Unix(), WindowNanos: int64(start.Nanosecond()), PeriodEnd: p.End, AsOf: p.AsOf, PageLimit: max(1, size.FactCount), EndSeconds: p.End.Unix(), EndNanos: int64(p.End.Nanosecond())}
	out.metadata = make([]reportingFactMetadata, 0, int(size.FactCount))
	if err := ctx.Err(); err != nil {
		return out, fmt.Errorf("select report context: %w", err)
	}
	rows, err := q.ListReportingContextMetadata(ctx, args)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.metadata = append(out.metadata, reportingFactMetadata{r.RowID.Int64, reporting.FactKind(r.Kind), r.FactID, r.PayloadBytes.Int64})
	}
	if int64(len(out.metadata)) != size.FactCount {
		return out, fmt.Errorf("report context changed under revision lock")
	}
	err = streamReportingContextFacts(ctx, q, org, account, out.metadata, func(f reporting.Fact) error {
		_, v, err := reporting.DecodeFact(f.Kind, f.Payload)
		if err != nil {
			return err
		}
		switch v := v.(type) {
		case reporting.Order:
			out.Inputs.Orders = append(out.Inputs.Orders, v)
		case reporting.CoverageSegment:
			out.Inputs.Coverage = append(out.Inputs.Coverage, v)
		case reporting.ModuleCoverageSegment:
			out.Inputs.ModuleCoverage = append(out.Inputs.ModuleCoverage, v)
		case reporting.MeterInterval:
			out.Inputs.Meters = append(out.Inputs.Meters, v)
		case reporting.FeeLine:
			out.Inputs.Fees = append(out.Inputs.Fees, v)
		case reporting.Incident:
			out.Inputs.Incidents = append(out.Inputs.Incidents, v)
		case reporting.HashrateInterval:
			out.Inputs.Hashrates = append(out.Inputs.Hashrates, v)
		case reporting.PoolObservation:
			out.Inputs.PoolObservations = append(out.Inputs.PoolObservations, v)
		case reporting.ObligationInterval:
			out.Inputs.Obligations = append(out.Inputs.Obligations, v)
		case reporting.ContractResult:
			out.Inputs.ExternalResults = append(out.Inputs.ExternalResults, v)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	stored := len(out.Inputs.Meters)
	out.Inputs.Meters, err = withFleetMeterIntervals(ctx, q, org, out.Inputs, start, p.End, meterCutoff)
	if err != nil {
		return out, err
	}
	out.fleetMeters = out.Inputs.Meters[stored:]
	return out, nil
}

// fleetMeterDeclared reports whether the inputs at revision declare a Fleet
// meter. Preparation rejects any other revision, so the answer holds for the
// report. An unknown revision gives true, and preparation then fails.
func fleetMeterDeclared(ctx context.Context, q sqlc.Querier, a reportingAccess, revision int64) (bool, error) {
	row, err := q.GetReportingInputs(ctx, sqlc.GetReportingInputsParams{OrganizationID: a.account.OrganizationID, AccountID: a.account.ID})
	if errors.Is(err, sql.ErrNoRows) {
		// Assumed default inputs declare no meter.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read reporting inputs: %w", err)
	}
	if row.Revision != revision {
		return true, nil
	}
	var config reporting.Configuration
	if err := json.Unmarshal(row.Configuration, &config); err != nil {
		return false, fmt.Errorf("decode reporting configuration: %w", err)
	}
	return len(reporting.FleetMeterContainers(config)) > 0, nil
}

// fleetMeterHoldEnd is the exclusive end of the hold hours that the Fleet
// meter intervals of a window ending at end read. The hour after the window
// gives the counter at the end of the last day.
func fleetMeterHoldEnd(end time.Time) time.Time {
	return end.Add(time.Hour)
}

// withFleetMeterIntervals adds the meter intervals that Fleet derives from the
// facility meter hold for the containers that the configuration declares.
// asOf is the evidence cutoff: the hold is append-only, so a later call with
// the same cutoff reads the same rows.
func withFleetMeterIntervals(ctx context.Context, q sqlc.Querier, org int64, in reporting.Inputs, start, end, asOf time.Time) ([]reporting.MeterInterval, error) {
	out := in.Meters
	// One container at a time keeps the hold rows in memory small: a year of
	// one container is 8,760 rows.
	for _, container := range reporting.FleetMeterContainers(in.Configuration) {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("list container meter hours: %w", err)
		}
		rows, err := q.ListContainerMeterReportingHours(ctx, sqlc.ListContainerMeterReportingHoursParams{OrganizationID: org, DeviceIds: []int64{container}, WindowStart: start, WindowEnd: fleetMeterHoldEnd(end), AsOf: asOf})
		if err != nil {
			return nil, fmt.Errorf("list container meter hours: %w", err)
		}
		hours := make([]reporting.ContainerMeterHour, 0, len(rows))
		for _, r := range rows {
			hour := reporting.ContainerMeterHour{ContainerID: r.DeviceID, Hour: r.Bucket, Decreases: r.DecreaseCount}
			if r.FirstReadingKwh.Valid && r.LastReadingKwh.Valid {
				hour.First, hour.Last = &r.FirstReadingKwh.Float64, &r.LastReadingKwh.Float64
			}
			hours = append(hours, hour)
		}
		derived, err := reporting.FleetMeterIntervals(in.Configuration, container, start, end, in.Coverage, in.Meters, hours)
		if err != nil {
			return nil, err
		}
		out = append(out, derived...)
	}
	return out, nil
}

func streamReportingContextFacts(ctx context.Context, q sqlc.Querier, org, account int64, meta []reportingFactMetadata, yield func(reporting.Fact) error) error {
	for len(meta) > 0 {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("stream report context: %w", err)
		}
		prefix := reportingFactPrefix(meta[:min(200, len(meta))])
		facts, err := reportingFactPayloads(ctx, q, org, account, prefix)
		if err != nil {
			return err
		}
		for _, f := range facts {
			if err := yield(f); err != nil {
				return err
			}
		}
		meta = meta[len(prefix):]
	}
	return nil
}

func writeReportingContextSource(ctx context.Context, w io.Writer, q sqlc.Querier, org, account int64, p reporting.Period, in reportingContext) error {
	return reporting.WriteSourceInputsStream(ctx, w, p, in.Inputs.Configuration, func(kind reporting.FactKind, yield func(json.RawMessage) error) error {
		first := 0
		for first < len(in.metadata) && in.metadata[first].kind < kind {
			first++
		}
		last := first
		for last < len(in.metadata) && in.metadata[last].kind == kind {
			last++
		}
		if err := streamReportingContextFacts(ctx, q, org, account, in.metadata[first:last], func(f reporting.Fact) error { return yield(f.Payload) }); err != nil {
			return err
		}
		if kind != reporting.FactMeter {
			return nil
		}
		// The frozen inputs must give the same calculation without the hold.
		for _, m := range in.fleetMeters {
			payload, err := json.Marshal(m)
			if err != nil {
				return fmt.Errorf("encode fleet meter interval: %w", err)
			}
			if err := yield(payload); err != nil {
				return err
			}
		}
		return nil
	})
}
