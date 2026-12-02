package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func plantHistoryQuery(query url.Values) (*mdk.TimeRange, uint32, error) {
	var limit uint64
	if query.Has("limit") {
		var err error
		limit, err = strconv.ParseUint(query.Get("limit"), 10, 32)
		if err != nil {
			return nil, 0, invalidArgument("limit must be an unsigned integer")
		}
	}
	if !query.Has("range.start") && !query.Has("range.end") {
		return nil, uint32(limit), nil
	}
	start, startErr := time.Parse(time.RFC3339Nano, query.Get("range.start"))
	end, endErr := time.Parse(time.RFC3339Nano, query.Get("range.end"))
	if startErr != nil || endErr != nil {
		return nil, 0, invalidArgument("valid time range start and end are required")
	}
	return &mdk.TimeRange{Start: timestamppb.New(start), End: timestamppb.New(end)}, uint32(limit), nil
}

func (h *RESTApiHandler) handlePlantEvents(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	window, limit, err := plantHistoryQuery(query)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	response, err := h.state.listPlantEvents(&mdk.ListContainerPlantEventsRequest{
		Range: window, Category: query.Get("category"), ComponentId: query.Get("componentId"), Limit: limit,
	})
	writePlantHistoryResponse(w, response, err)
}

func (h *RESTApiHandler) handlePlantAlarmEpisodes(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	window, limit, err := plantHistoryQuery(query)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	req := &mdk.ListContainerPlantAlarmEpisodesRequest{
		Range: window, ComponentId: query.Get("componentId"), Limit: limit, PageToken: query.Get("pageToken"),
	}
	if query.Has("active") {
		active, err := strconv.ParseBool(query.Get("active"))
		if err != nil {
			writeAPIError(w, invalidArgument("active must be a boolean"))
			return
		}
		req.Active = &active
	}
	for _, value := range query["severities"] {
		if value == "" {
			continue
		}
		number, ok := mdk.Severity_value[value]
		if !ok {
			numeric, err := strconv.ParseInt(value, 10, 32)
			if err != nil {
				writeAPIError(w, invalidArgument(fmt.Sprintf("invalid alarm severity %q: expected an enum name or a 32-bit integer", value)))
				return
			}
			number = int32(numeric)
		}
		req.Severities = append(req.Severities, mdk.Severity(number))
	}
	response, err := h.state.listPlantAlarmEpisodes(req)
	writePlantHistoryResponse(w, response, err)
}

func writePlantHistoryResponse(w http.ResponseWriter, response proto.Message, err error) {
	if err != nil {
		writeAPIError(w, err)
		return
	}
	data, err := (protojson.MarshalOptions{EmitDefaultValues: true}).Marshal(response)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(data))
}
