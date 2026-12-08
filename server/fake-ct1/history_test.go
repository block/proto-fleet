package main

import (
	"math"
	"testing"
	"time"
)

func TestPreStartHistoryVariesAcrossBuckets(t *testing.T) {
	state := newContainerState(testConfig(), time.Unix(1_800_000_000, 0))
	state.initHistory()
	start := state.StartTime.Add(-time.Hour)
	for _, identifier := range []string{state.eachBoard()[0].MAC, ""} {
		for _, metric := range []string{timeSeriesMetricHashrate, timeSeriesMetricPower, timeSeriesMetricTemperature} {
			history, err := state.timeSeries(metric, identifier, start, start.Add(2*time.Minute), "BUCKET_SIZE_1M")
			if err != nil {
				t.Fatal(err)
			}
			if len(history.Buckets) != 2 || history.Buckets[0].Count != 1 || history.Buckets[1].Count != 1 ||
				history.Buckets[0].Avg == history.Buckets[1].Avg {
				t.Errorf("pre-start %s for %q: want two distinct readings, got %+v", metric, identifier, history.Buckets)
			}
		}
	}
}

func TestBoardHistoryDistinguishesOfflineFromRecordedZero(t *testing.T) {
	_, state := newTestServer(t)
	boards := state.eachBoard()
	boards[0].State = miningStateDisconnected
	boards[1].State = miningStateIdle
	sample := state.recordSample()
	for _, metric := range []string{timeSeriesMetricHashrate, timeSeriesMetricPower, timeSeriesMetricTemperature} {
		if value, ok := sample.metric(metric, boards[0].MAC, 0); ok {
			t.Errorf("offline board reported %s = %v", metric, value)
		}
	}
	if value, ok := sample.metric(timeSeriesMetricHashrate, boards[1].MAC, 1); !ok || value != 0 {
		t.Errorf("idle board hashrate = %v (available %v), want a recorded zero", value, ok)
	}
}

func TestTemperatureHistoryUsesBoardSensorsIncludingSleepingBoards(t *testing.T) {
	_, state := newTestServer(t)
	boards := state.eachBoard()
	boards[0].State = miningStateIdle
	sample := state.recordSample()
	var total float64
	for i, board := range boards {
		live := state.boardSample(board)
		if sample.Boards[i].Temperature != live.BoardTemp {
			t.Fatalf("board %d history temperature = %v, want board sensor %v (ASIC %v)", i, sample.Boards[i].Temperature, live.BoardTemp, live.AsicTemp)
		}
		total += live.BoardTemp
	}
	got, ok := sample.metric(timeSeriesMetricTemperature, "", -1)
	if want := total / float64(len(boards)); !ok || math.Abs(got-want) > 1e-9 {
		t.Fatalf("container temperature = %v (available %v), want %v", got, ok, want)
	}
	got, ok = sample.metric(timeSeriesMetricTemperature, "", 0)
	if !ok || got != state.boardSample(boards[0]).BoardTemp {
		t.Fatalf("sleeping board temperature = %v (available %v)", got, ok)
	}
}
