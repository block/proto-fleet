package foreman

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListMiners_Paginated(t *testing.T) {
	// Arrange
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := callCount.Add(1)
		resp := PaginatedMinersResponse{
			Limit:  2,
			Offset: 0,
			Total:  3,
		}
		if n == 1 {
			resp.Results = []Miner{
				{ID: 1, Name: "miner1", IP: "10.0.0.1"},
				{ID: 2, Name: "miner2", IP: "10.0.0.2"},
			}
		} else {
			resp.Offset = 2
			resp.Results = []Miner{
				{ID: 3, Name: "miner3", IP: "10.0.0.3"},
			}
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := NewClient("key", "456")
	client.baseURL = server.URL
	client.minerPageInterval = time.Millisecond

	// Act
	miners, err := client.ListMiners(context.Background())

	// Assert
	require.NoError(t, err)
	assert.Len(t, miners, 3)
	assert.Equal(t, int32(2), callCount.Load())
	assert.Equal(t, "miner3", miners[2].Name)
}

func TestListSiteMapGroups(t *testing.T) {
	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		groups := []SiteMapGroup{
			{ID: 1, Name: "G1"},
			{ID: 2, Name: "G2"},
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(groups)
	}))
	defer server.Close()

	client := NewClient("key", "789")
	client.baseURL = server.URL

	// Act
	groups, err := client.ListSiteMapGroups(context.Background())

	// Assert
	require.NoError(t, err)
	assert.Len(t, groups, 2)
	assert.Equal(t, "G1", groups[0].Name)
}

func TestGet_RetriesOn429(t *testing.T) {
	// Arrange
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := callCount.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	client := NewClient("test-key", "123")
	client.baseURL = server.URL

	// Act
	_, err := client.ListSiteMapGroups(context.Background())

	// Assert
	assert.NoError(t, err)
	assert.Equal(t, int32(2), callCount.Load())
}

func TestGet_ExhaustsRetriesOn429(t *testing.T) {
	// Arrange
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
	}))
	defer server.Close()

	client := NewClient("test-key", "123")
	client.baseURL = server.URL

	// Act
	_, err := client.ListSiteMapGroups(context.Background())

	// Assert
	require.Error(t, err)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.True(t, apiErr.IsRateLimited())
	assert.Equal(t, int32(maxRetries+1), callCount.Load())
}

func TestGet_RetriesOn429_RespectsContextCancellation(t *testing.T) {
	// Arrange
	var callCount atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		cancel() // cancel after first request
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
	}))
	defer server.Close()

	client := NewClient("test-key", "123")
	client.baseURL = server.URL

	// Act
	_, err := client.ListSiteMapGroups(ctx)

	// Assert
	require.Error(t, err)
	assert.Equal(t, int32(1), callCount.Load())
}

func TestNewClient_SanitizesClientID(t *testing.T) {
	tests := []struct {
		name       string
		clientID   string
		expectedID string
	}{
		{
			name:       "valid numeric",
			clientID:   "32888",
			expectedID: "32888",
		},
		{
			name:       "path traversal attempt",
			clientID:   "../../../etc/passwd",
			expectedID: "0",
		},
		{
			name:       "empty string",
			clientID:   "",
			expectedID: "0",
		},
		{
			name:       "alphanumeric",
			clientID:   "123abc",
			expectedID: "0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			client := NewClient("key", tc.clientID)

			// Assert
			assert.Equal(t, tc.expectedID, client.clientID)
		})
	}
}

// foremanMinersPage is a miners page in the shape that the Foreman API returns.
// The test doubles in this file encode the Go model, thus they cannot detect a
// difference between the model and the API.
const foremanMinersPage = `{"limit":500,"offset":0,"total":2,"results":[
{"id":16507035,"client":"Host","name":"Sample miner 01","platform":"ASIC","type":{"id":170,"name":"Antminer S19 Pro"},"ip":"10.255.0.2","apiPort":4028,"mac":"02:56:4d:00:00:00","serial":"VM0001","psuSerial":null,"description":"","pickaxe":6562213,"created":"2026-12-08T12:31:11.381725Z","lastUpdated":null,"seen":false,"active":true,"status":"pending","powerMode":"normal","location":null,"firmware":{"author":"stock","version":null},"network":{"ip":"10.255.0.2"},"state":"deployed","tags":["replace-fan","row-a"],"pools":[]},
{"id":16507036,"client":"Host","name":"Sample miner 02","platform":"ASIC","type":{"id":171,"name":"Antminer T21"},"ip":"10.255.0.3","apiPort":4028,"mac":"02:56:4D:00:00:01","serial":"VM0002","psuSerial":null,"description":"","pickaxe":6562213,"created":"2026-12-08T12:31:22.000000Z","lastUpdated":null,"seen":false,"active":true,"status":"pending","powerMode":"normal","location":null,"firmware":{"author":"stock","version":null},"network":{"ip":"10.255.0.3"},"state":"deployed","tags":[],"pools":[]}
]}`

func TestListMiners_DecodesTagsAsStrings(t *testing.T) {
	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(foremanMinersPage))
	}))
	defer server.Close()

	client := NewClient("key", "456")
	client.baseURL = server.URL

	// Act
	miners, err := client.ListMiners(context.Background())

	// Assert
	require.NoError(t, err)
	require.Len(t, miners, 2)
	assert.Equal(t, []string{"replace-fan", "row-a"}, miners[0].Tags)
	assert.Empty(t, miners[1].Tags)
}

func TestListMiners_ReadsMoreThan20000Miners(t *testing.T) {
	// Arrange
	const total = 20500
	var largestLimit atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if int32(limit) > largestLimit.Load() { //nolint:gosec // test value
			largestLimit.Store(int32(limit)) //nolint:gosec // test value
		}
		resp := PaginatedMinersResponse{Limit: limit, Offset: offset, Total: total}
		for id := offset; id < offset+limit && id < total; id++ {
			resp.Results = append(resp.Results, Miner{ID: id + 1})
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := NewClient("key", "456")
	client.baseURL = server.URL
	client.minerPageInterval = 0

	// Act
	miners, err := client.ListMiners(context.Background())

	// Assert
	require.NoError(t, err)
	assert.Len(t, miners, total)
	assert.Equal(t, total, miners[total-1].ID)
	// The Foreman API accepts a maximum of 500 miners for each page.
	assert.Equal(t, int32(500), largestLimit.Load())
}

// foremanClientsList is a clients list in the shape that the Foreman API returns.
const foremanClientsList = `[
 {"id":47082,"name":"aso","type":"private","owner":"owner@example.com","group":null,"hashRate":null,
  "miners":{"total":3,"online":0,"offline":0,"pending":3,"disabled":0}},
 {"id":47094,"name":"Sample Customer A","type":"colo","owner":"owner@example.com","group":null,"hashRate":null,
  "miners":{"total":5,"online":0,"offline":0,"pending":5,"disabled":0}}]`

func TestListClients_ReturnsEachClientOfTheKey(t *testing.T) {
	// Arrange
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(foremanClientsList))
	}))
	defer server.Close()
	client := NewClient("key", "")
	client.baseURL = server.URL

	// Act
	clients, err := client.ListClients(context.Background())

	// Assert
	require.NoError(t, err)
	assert.Equal(t, "/clients", path)
	require.Len(t, clients, 2)
	assert.Equal(t, ClientInfo{ID: 47082, Name: "aso", Type: ClientTypePrivate, Miners: ClientMinerCounts{Total: 3}}, clients[0])
	assert.Equal(t, ClientInfo{ID: 47094, Name: "Sample Customer A", Type: ClientTypeColo, Miners: ClientMinerCounts{Total: 5}}, clients[1])
}

// throttledForeman is a Foreman API that limits the miner list as the real
// API does: it accepts one request in each interval, and after a request that
// comes too soon it rejects all requests for the time of block. It sends no
// Retry-After header.
type throttledForeman struct {
	interval, block time.Duration
	total           int

	mu           sync.Mutex
	lastAccepted time.Time
	blockedUntil time.Time
	accepted     int
	rejected     int
}

func (f *throttledForeman) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	now := time.Now()
	tooSoon := now.Before(f.blockedUntil)
	if !tooSoon && !f.lastAccepted.IsZero() && now.Sub(f.lastAccepted) < f.interval {
		tooSoon = true
		f.blockedUntil = now.Add(f.block)
	}
	if tooSoon {
		f.rejected++
		f.mu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	f.lastAccepted = now
	f.accepted++
	f.mu.Unlock()

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	resp := PaginatedMinersResponse{Limit: limit, Offset: offset, Total: f.total}
	for id := offset; id < offset+limit && id < f.total; id++ {
		resp.Results = append(resp.Results, Miner{ID: id + 1})
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func TestListMiners_WaitsBetweenPagesThusForemanRejectsNoRequest(t *testing.T) {
	// Arrange: three pages. Foreman rejects a page that comes sooner than
	// 40 ms after the last one, then rejects all requests for a long time.
	api := &throttledForeman{interval: 40 * time.Millisecond, block: time.Hour, total: 2*maxMinersPerPage + 1}
	server := httptest.NewServer(api)
	defer server.Close()

	client := NewClient("key", "456")
	client.baseURL = server.URL
	client.minerPageInterval = 60 * time.Millisecond

	// Act
	miners, err := client.ListMiners(context.Background())

	// Assert
	require.NoError(t, err)
	assert.Len(t, miners, api.total)
	assert.Equal(t, 3, api.accepted)
	assert.Zero(t, api.rejected)
}

func TestListMiners_ContinuesAfterTheTimeForWhichForemanRejectsTheClient(t *testing.T) {
	// Arrange: a different program used the API key a moment ago, thus the
	// first request comes too soon. Foreman then rejects the client for 150 ms.
	api := &throttledForeman{interval: 40 * time.Millisecond, block: 150 * time.Millisecond, total: 3}
	api.lastAccepted = time.Now()
	server := httptest.NewServer(api)
	defer server.Close()

	client := NewClient("key", "456")
	client.baseURL = server.URL
	client.rateLimitRetryDelay = 80 * time.Millisecond

	// Act
	miners, err := client.ListMiners(context.Background())

	// Assert: the attempts at 80 ms intervals get past the 150 ms.
	require.NoError(t, err)
	assert.Len(t, miners, 3)
	assert.Equal(t, 2, api.rejected)
}

func TestListMiners_StopsTheWaitBetweenPagesWhenTheRequestIsCancelled(t *testing.T) {
	// Arrange
	api := &throttledForeman{total: maxMinersPerPage + 1}
	server := httptest.NewServer(api)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	client := NewClient("key", "456")
	client.baseURL = server.URL
	client.minerPageInterval = time.Hour

	// Act
	_, err := client.ListMiners(ctx)

	// Assert
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, api.accepted)
}
