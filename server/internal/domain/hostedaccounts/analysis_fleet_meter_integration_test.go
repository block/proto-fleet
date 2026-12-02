package hostedaccounts_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts"
	"github.com/block/proto-fleet/server/internal/domain/hostedaccounts/reporting"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestAccountAnalysisEnergyUsesTheFacilityMeterHoldOfADeclaredContainer(t *testing.T) {
	f := setup(t)
	a := f.client(t, "Customer", f.user, hostedaccounts.AllCapabilities)
	ctx := analysisContext(t, f, f.user, a.AccountID)
	request := analysisRequest(a.AccountID, "energy_usage")
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(-72 * time.Hour)
	end := start.Add(48 * time.Hour)
	request.Start, request.End = timestamppb.New(start), timestamppb.New(end)
	reportActors(t, f, a.AccountID)
	module, container := f.miningModule(t)
	var site, interval int64
	require.NoError(t, f.db.QueryRowContext(t.Context(), `INSERT INTO site(org_id,name,slug) VALUES($1,'Meter site','meter-site') RETURNING id`, f.org).Scan(&site))
	_, err := f.db.ExecContext(t.Context(), `UPDATE device SET site_id=$1 WHERE id=$2`, site, container)
	require.NoError(t, err)
	f.observeModuleAtCurrentSite(t, module, container)
	require.NoError(t, f.allocate(t, f.host, f.root, a.AccountID, 1, selected(6, module, 0)))
	f.legacyModuleHistory(t)
	_, err = f.db.ExecContext(t.Context(), `UPDATE hosted_account_asset_interval SET started_at=$1,ended_at=$2 WHERE asset_id=$3 AND kind=6`, start, end, module)
	require.NoError(t, err)
	require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT id FROM hosted_account_asset_interval WHERE asset_id=$1 AND kind=6`, module).Scan(&interval))

	// The hold has each hour of the two days. The counter rises 10 kWh in an hour.
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz+n*INTERVAL '1 hour',2,2,
		 1000+n*10,$3::timestamptz+n*INTERVAL '1 hour',1009+n*10,$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '59 minutes',1000+n*10,1009+n*10,0
		FROM device d CROSS JOIN generate_series(0,47) n WHERE d.id=$2`, f.org, container, start)
	require.NoError(t, err)

	// The module has power samples in each hour of the first day: a mean of 1 kW.
	reportingHourSnapshot(t, f, interval)
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hosted_account_reporting_hour(interval_id,bucket,revision,capture_reason,no_source_data,
		window_start,window_end,hashrate_report_count,hashrate_count,hashrate_positive_count,power_report_count,power_count,power_sum,power_complete,
		temperature_report_count,temperature_count,state_report_count,state_count)
		SELECT $1,$2::timestamptz+n*INTERVAL '1 hour',1,'closed',false,$2::timestamptz+n*INTERVAL '1 hour',$2::timestamptz+(n+1)*INTERVAL '1 hour',
		 0,0,0,2,2,2000,n>=6,0,0,0,0 FROM generate_series(0,23) n`, interval, start)
	require.NoError(t, err)

	inputs := reportingInputs(t, f, a.AccountID, f.host)
	inputs.Configuration.Prerequisites = []reporting.Prerequisite{{Key: "G3", Ready: true, Owner: "Meter owner", SourceRef: "signed meter validation"}}
	inputs.Orders = []reporting.Order{{ID: "order", Name: "Order", Start: start, SourceRef: "order"}}
	inputs.Coverage = []reporting.CoverageSegment{{ID: "coverage", AllocationIntervalID: interval, Kind: 6, AssetID: module, SiteID: site, ContainerID: container, OrderID: "order", Start: start, End: end, CapacityTHS: "100", SourceRef: "allocation worksheet"}}
	revision := int64(0)
	generate := func(note string) (total string, details int) {
		t.Helper()
		_, err := saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, a.AccountID, revision, note, inputs)
		require.NoError(t, err)
		revision++
		request.RequestId = uuid.NewString()
		generated, err := f.svc.GenerateAnalysis(ctx, f.user, f.org, request)
		require.NoError(t, err)
		// The estimate does not depend on a meter source.
		require.Equal(t, []string{"Estimated equipment energy", "24.000", "kWh", "Estimate from sampled power; 24 of 48 asset hours have data, 6 of them partial"}, generated.Tables[0].Rows[1].Cells)
		require.Len(t, generated.Tables[2].Rows, 1)
		require.Equal(t, []string{"Module", strconv.FormatInt(module, 10), strconv.FormatInt(site, 10), strconv.FormatInt(container, 10), "24.000", "24", "6", "48"}, generated.Tables[2].Rows[0].Cells)
		return generated.Tables[0].Rows[0].Cells[1], len(generated.Tables[1].Rows)
	}

	// Without the declaration, Fleet does not use the hold.
	total, details := generate("No meter source")
	require.Equal(t, "Unavailable", total)
	require.Zero(t, details)

	// The first day ends at the first reading of the next day: 240 kWh.
	// The second day ends at its last reading: 239 kWh.
	inputs.Configuration.Sources = []reporting.Source{{ID: fmt.Sprintf("%s%d", reporting.FleetMeterSourcePrefix, container), Metric: "meter", SourceRef: "commissioning record"}}
	total, details = generate("Declared facility meter")
	require.Equal(t, "479", total)
	require.Equal(t, 2, details)

	// An imported reading replaces the Fleet figure for the day that it touches.
	inputs.Configuration.Sources = append(inputs.Configuration.Sources, reporting.Source{ID: "meter", Metric: "meter", SourceRef: "utility statement"})
	inputs.Meters = []reporting.MeterInterval{{ID: "manual", MeterID: "revenue meter", SourceID: "meter", SiteID: site, ContainerID: container, OrderID: "order",
		Start: start, End: start.Add(24 * time.Hour), KWh: "250", Quality: "measured", SourceRef: "manual reading"}}
	total, details = generate("Manual reading for the first day")
	require.Equal(t, "489", total)
	require.Equal(t, 2, details)
}

func TestPublishedSourceInputsHoldTheFleetMeterIntervals(t *testing.T) {
	f, account, owner, in, p := reportContextFixture(t)
	c := in.Coverage[0]
	_, err := f.db.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,captured_at,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz+n*INTERVAL '1 hour',$3::timestamptz+(n+1)*INTERVAL '1 hour',2,2,
		 1000+n*10,$3::timestamptz+n*INTERVAL '1 hour',1009+n*10,$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '59 minutes',1000+n*10,1009+n*10,0
		FROM device d CROSS JOIN generate_series(0,24) n WHERE d.id=$2`, f.org, c.ContainerID, p.Start)
	require.NoError(t, err)
	source := fmt.Sprintf("%s%d", reporting.FleetMeterSourcePrefix, c.ContainerID)
	in.Configuration.Sources = append(in.Configuration.Sources, reporting.Source{ID: source, Metric: "meter", SourceRef: "commissioning record"})
	saved, err := saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, account.AccountID, 0, "declared facility meter", in)
	require.NoError(t, err)
	draft, err := f.svc.PrepareReport(t.Context(), f.host, f.org, account.AccountID, hostedaccounts.DraftReportOptions{Period: p, InputRevision: saved.Revision, OwnerUserID: owner})
	require.NoError(t, err)
	issued, err := f.svc.PublishReport(t.Context(), f.host, f.org, account.AccountID, draft.ReportID, draft.Revision, "reviewed source")
	require.NoError(t, err)

	// The frozen inputs give the same calculation without the hold.
	meters := decodedContextSource(t, f, account, issued).Meters
	// The hold has one hour of the second day, so that day is missing.
	require.Len(t, meters, 2)
	require.Equal(t, "missing", meters[1].Quality)
	require.Equal(t, source, meters[0].SourceID)
	require.Equal(t, "240.000", meters[0].KWh)
	require.Equal(t, p.Start, meters[0].Start.UTC())
}

func TestAccountAnalysisEnergyDoesNotCallAMinerHourPartialWhenOnlyHashrateIsMissing(t *testing.T) {
	f, account, _, in, p := reportContextFixture(t)
	c := in.Coverage[0]
	_, err := saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, account.AccountID, 0, "miner coverage", in)
	require.NoError(t, err)
	// Three hours have power in each report but no hashrate, so the paired flag
	// power_complete is false. One hour has a report with no power value.
	reportingHourSnapshot(t, f, c.AllocationIntervalID)
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hosted_account_reporting_hour(interval_id,bucket,revision,capture_reason,no_source_data,
		window_start,window_end,hashrate_report_count,hashrate_count,hashrate_positive_count,power_report_count,power_count,power_sum,power_complete,
		temperature_report_count,temperature_count,state_report_count,state_count)
		SELECT $1,$2::timestamptz+n*INTERVAL '1 hour',1,'closed',false,$2::timestamptz+n*INTERVAL '1 hour',$2::timestamptz+(n+1)*INTERVAL '1 hour',
		 2,0,0,2,CASE WHEN n=3 THEN 1 ELSE 2 END,CASE WHEN n=3 THEN 3000 ELSE 6000 END,false,0,0,0,0 FROM generate_series(0,3) n`, c.AllocationIntervalID, p.Start)
	require.NoError(t, err)

	request := analysisRequest(account.AccountID, "energy_usage")
	request.Start, request.End = timestamppb.New(p.Start), timestamppb.New(p.Start.Add(24*time.Hour))
	generated, err := f.svc.GenerateAnalysis(analysisContext(t, f, f.user, account.AccountID), f.user, f.org, request)
	require.NoError(t, err)
	require.Len(t, generated.Tables[2].Rows, 1)
	require.Equal(t, []string{"Miner", strconv.FormatInt(c.AssetID, 10), strconv.FormatInt(c.SiteID, 10), strconv.FormatInt(c.ContainerID, 10), "12.000", "4", "1", "24"}, generated.Tables[2].Rows[0].Cells)
}

func TestAccountAnalysisEnergyCountsAnHourOnceAcrossAdjacentCoverageRecords(t *testing.T) {
	f, account, _, in, p := reportContextFixture(t)
	first, second := in.Coverage[0], in.Coverage[0]
	first.End = p.Start.Add(90 * time.Minute)
	second.ID, second.Start = "later-coverage", first.End
	in.Coverage = []reporting.CoverageSegment{first, second}
	_, err := saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, account.AccountID, 0, "split miner coverage", in)
	require.NoError(t, err)
	// The hour at 01:00 is in the two records. Each of four hours has 3 kW.
	reportingHourSnapshot(t, f, first.AllocationIntervalID)
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO hosted_account_reporting_hour(interval_id,bucket,revision,capture_reason,no_source_data,
		window_start,window_end,hashrate_report_count,hashrate_count,hashrate_positive_count,power_report_count,power_count,power_sum,power_complete,
		temperature_report_count,temperature_count,state_report_count,state_count)
		SELECT $1,$2::timestamptz+n*INTERVAL '1 hour',1,'closed',false,$2::timestamptz+n*INTERVAL '1 hour',$2::timestamptz+(n+1)*INTERVAL '1 hour',
		 2,2,2,2,2,6000,true,0,0,0,0 FROM generate_series(0,3) n`, first.AllocationIntervalID, p.Start)
	require.NoError(t, err)

	request := analysisRequest(account.AccountID, "energy_usage")
	request.Start, request.End = timestamppb.New(p.Start), timestamppb.New(p.Start.Add(24*time.Hour))
	generated, err := f.svc.GenerateAnalysis(analysisContext(t, f, f.user, account.AccountID), f.user, f.org, request)
	require.NoError(t, err)
	require.Len(t, generated.Tables[2].Rows, 1)
	require.Equal(t, []string{"Miner", strconv.FormatInt(first.AssetID, 10), strconv.FormatInt(first.SiteID, 10), strconv.FormatInt(first.ContainerID, 10), "12.000", "4", "0", "24"}, generated.Tables[2].Rows[0].Cells)
}

func TestReportPreparationWaitsForTheMeterCloserOnlyWithADeclaredMeter(t *testing.T) {
	f, account, owner, in, p := reportContextFixture(t)
	c := in.Coverage[0]
	saved, err := saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, account.AccountID, 0, "no meter source", in)
	require.NoError(t, err)

	// A closer run holds the control row from before its first insert until it commits.
	writer, err := f.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = writer.Rollback() }()
	_, err = writer.ExecContext(t.Context(), `SELECT 1 FROM container_meter_reporting_hour_control WHERE singleton FOR UPDATE`)
	require.NoError(t, err)

	// An account without a declared meter does not read the hold, so it does not wait.
	opts := hostedaccounts.DraftReportOptions{Period: p, InputRevision: saved.Revision, OwnerUserID: owner}
	opts.Period.AsOf = reportAsOf(t, f)
	quick, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, err := f.svc.PrepareReport(quick, f.host, f.org, account.AccountID, opts)
	require.NoError(t, err, "a report without a declared meter must not wait for the meter closer")

	in.Configuration.Sources = append(in.Configuration.Sources, reporting.Source{ID: fmt.Sprintf("%s%d", reporting.FleetMeterSourcePrefix, c.ContainerID), Metric: "meter", SourceRef: "commissioning record"})
	saved, err = saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, account.AccountID, saved.Revision, "declared facility meter", in)
	require.NoError(t, err)
	_, err = writer.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz+n*INTERVAL '1 hour',2,2,
		 1000+n*10,$3::timestamptz+n*INTERVAL '1 hour',1009+n*10,$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '59 minutes',1000+n*10,1009+n*10,0
		FROM device d CROSS JOIN generate_series(0,24) n WHERE d.id=$2`, f.org, c.ContainerID, p.Start)
	require.NoError(t, err)

	// A recalculated draft with a declared meter waits for the closer. Its
	// cutoff is then after the capture of the closer's rows.
	opts.InputRevision, opts.Period.AsOf = saved.Revision, reportAsOf(t, f)
	opts.ReportID, opts.ExpectedRevision = first.ReportID, first.Revision
	type prepared struct {
		report hostedaccounts.ReportRecord
		err    error
	}
	done := make(chan prepared, 1)
	go func() {
		report, err := f.svc.PrepareReport(context.WithoutCancel(t.Context()), f.host, f.org, account.AccountID, opts)
		done <- prepared{report, err}
	}()
	require.Eventually(t, func() bool {
		var waiting int
		require.NoError(t, f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'
			AND query LIKE '%container_meter_reporting_hour_control%FOR SHARE%'`).Scan(&waiting))
		return waiting == 1
	}, 10*time.Second, 20*time.Millisecond, "preparation must wait for the meter closer")
	select {
	case result := <-done:
		t.Fatalf("report prepared while the meter closer was in flight: %+v", result.err)
	default:
	}
	require.NoError(t, writer.Commit())
	draft := <-done
	require.NoError(t, draft.err)

	// Publication reads the same rows: the first day is measured.
	issued, err := f.svc.PublishReport(t.Context(), f.host, f.org, account.AccountID, draft.report.ReportID, draft.report.Revision, "reviewed source")
	require.NoError(t, err)
	meters := decodedContextSource(t, f, account, issued).Meters
	require.Len(t, meters, 2)
	require.Equal(t, "240.000", meters[0].KWh)
}

func TestReportPreparationReadsTheMeterHoldAsOfTheEvidenceCutoff(t *testing.T) {
	f, account, owner, in, p := reportContextFixture(t)
	c := in.Coverage[0]
	// The request uses the clock skew allowance, thus its as-of time is after
	// the evidence cutoff. The closer captures these hours between the two.
	p.AsOf = time.Now().UTC().Add(4 * time.Second).Round(time.Microsecond)
	_, err := f.db.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,captured_at,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz+n*INTERVAL '1 hour',$4,2,2,
		 1000+n*10,$3::timestamptz+n*INTERVAL '1 hour',1009+n*10,$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '59 minutes',1000+n*10,1009+n*10,0
		FROM device d CROSS JOIN generate_series(0,24) n WHERE d.id=$2`, f.org, c.ContainerID, p.Start, p.AsOf.Add(-time.Second))
	require.NoError(t, err)
	in.Configuration.Sources = append(in.Configuration.Sources, reporting.Source{ID: fmt.Sprintf("%s%d", reporting.FleetMeterSourcePrefix, c.ContainerID), Metric: "meter", SourceRef: "commissioning record"})
	saved, err := saveReportingInputsForTest(f.svc, t.Context(), f.host, f.org, account.AccountID, 0, "declared facility meter", in)
	require.NoError(t, err)
	draft, err := f.svc.PrepareReport(t.Context(), f.host, f.org, account.AccountID, hostedaccounts.DraftReportOptions{Period: p, InputRevision: saved.Revision, OwnerUserID: owner})
	require.NoError(t, err)
	issued, err := f.svc.PublishReport(t.Context(), f.host, f.org, account.AccountID, draft.ReportID, draft.Revision, "reviewed source")
	require.NoError(t, err)
	require.Empty(t, decodedContextSource(t, f, account, issued).Meters)
}

func TestReportQueueReadsTheMeterHoldThatTheCloserCapturesAfterThePeriod(t *testing.T) {
	f, client, _, reviewer, input := scheduledReportingFixture(t)
	c := input.Coverage[0]
	start := input.Configuration.Schedule.MonthlyStart
	end := start.AddDate(0, 1, 0)
	input.Configuration.Schedule.QuarterlyStart, input.Configuration.Schedule.AnnualStart = time.Time{}, time.Time{}
	input.Configuration.Sources = append(input.Configuration.Sources, reporting.Source{ID: fmt.Sprintf("%s%d", reporting.FleetMeterSourcePrefix, c.ContainerID), Metric: "meter", SourceRef: "commissioning record"})
	// The closer captures each hour 90 minutes after the hour starts.
	_, err := f.db.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,captured_at,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz+n*INTERVAL '1 hour',$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '90 minutes',2,2,
		 1000+n*10,$3::timestamptz+n*INTERVAL '1 hour',1009+n*10,$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '59 minutes',1000+n*10,1009+n*10,0
		FROM device d CROSS JOIN generate_series(0,$4::int) n WHERE d.id=$2`, f.org, c.ContainerID, start, int(end.Sub(start)/time.Hour))
	require.NoError(t, err)
	savedReportInputs(t, f, client.AccountID, reviewer, input, 0)
	reasons := func(now time.Time) []string {
		t.Helper()
		require.NoError(t, hostedaccounts.NewReportingJobs(f.svc, nil).Tick(t.Context(), now))
		page, err := f.svc.HostReportQueue(t.Context(), f.host, f.org, 100, "")
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		return page.Items[0].Reasons
	}
	// The last hour of the period is not captured yet.
	require.Contains(t, reasons(end.Add(10*time.Minute)), "meter_missing")
	// The same input revision gives a new result after the capture.
	require.NotContains(t, reasons(end.Add(3*time.Hour)), "meter_missing")
}

func TestReportQueueStopsCalculatingAPeriodAgainOnceTheMeterHoldIsFinal(t *testing.T) {
	f, client, _, reviewer, input := scheduledReportingFixture(t)
	c := input.Coverage[0]
	start := input.Configuration.Schedule.MonthlyStart
	end := start.AddDate(0, 1, 0)
	input.Configuration.Schedule.QuarterlyStart, input.Configuration.Schedule.AnnualStart = time.Time{}, time.Time{}
	input.Configuration.Sources = append(input.Configuration.Sources, reporting.Source{ID: fmt.Sprintf("%s%d", reporting.FleetMeterSourcePrefix, c.ContainerID), Metric: "meter", SourceRef: "commissioning record"})
	// The hold has no row for the last hour of the period, and the closer has
	// closed each hour that the period reads.
	_, err := f.db.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,captured_at,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz+n*INTERVAL '1 hour',$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '90 minutes',2,2,
		 1000+n*10,$3::timestamptz+n*INTERVAL '1 hour',1009+n*10,$3::timestamptz+n*INTERVAL '1 hour'+INTERVAL '59 minutes',1000+n*10,1009+n*10,0
		FROM device d CROSS JOIN generate_series(0,$4::int) n WHERE d.id=$2`, f.org, c.ContainerID, start, int(end.Sub(start)/time.Hour)-2)
	require.NoError(t, err)
	_, err = f.db.ExecContext(t.Context(), `UPDATE container_meter_reporting_hour_control SET hold_started_at=$1,closed_through=$2,last_success_at=$3 WHERE singleton`,
		start, end.Add(time.Hour), end.Add(2*time.Hour))
	require.NoError(t, err)
	savedReportInputs(t, f, client.AccountID, reviewer, input, 0)
	reasons := func(now time.Time) []string {
		t.Helper()
		require.NoError(t, hostedaccounts.NewReportingJobs(f.svc, nil).Tick(t.Context(), now))
		page, err := f.svc.HostReportQueue(t.Context(), f.host, f.org, 100, "")
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		return page.Items[0].Reasons
	}
	require.Contains(t, reasons(end.Add(3*time.Hour)), "meter_missing")

	// The closer never adds a row to a closed hour. This row only shows that
	// the queue keeps its result and does not read the hold again.
	_, err = f.db.ExecContext(t.Context(), `INSERT INTO container_meter_reporting_hour(organization_id,device_id,device_identifier,bucket,captured_at,
		sample_count,reading_count,first_reading_kwh,first_reading_at,last_reading_kwh,last_reading_at,min_reading_kwh,max_reading_kwh,decrease_count)
		SELECT $1,d.id,d.device_identifier,$3::timestamptz,$4,2,2,2000,$3::timestamptz,2009,$3::timestamptz+INTERVAL '59 minutes',2000,2009,0
		FROM device d WHERE d.id=$2`, f.org, c.ContainerID, end.Add(-time.Hour), end.Add(3*time.Hour))
	require.NoError(t, err)
	require.Contains(t, reasons(end.Add(4*time.Hour)), "meter_missing")
}
