package bls_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "github.com/tamnd/bls-cli/bls"
)

// makeServer returns an httptest.Server that routes:
//
//	GET /timeseries/data/{id} → singleResponse
//	POST /timeseries/data/   → multiResponse
func makeServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("request carried no User-Agent")
		}
		if r.Method == http.MethodPost {
			serveMulti(w, r, t)
			return
		}
		// GET /timeseries/data/{seriesID}
		id := strings.TrimPrefix(r.URL.Path, "/timeseries/data/")
		serveOne(w, id)
	}))
}

func serveOne(w http.ResponseWriter, id string) {
	resp := map[string]any{
		"status":       "REQUEST_SUCCEEDED",
		"responseTime": 10,
		"message":      []string{},
		"Results": map[string]any{
			"series": []any{
				map[string]any{
					"seriesID": id,
					"data": []any{
						map[string]any{"year": "2026", "period": "M05", "periodName": "May", "value": "4.3", "footnotes": []any{}},
						map[string]any{"year": "2026", "period": "M04", "periodName": "April", "value": "4.2", "footnotes": []any{}},
						map[string]any{"year": "2026", "period": "M03", "periodName": "March", "value": "4.2", "footnotes": []any{}},
					},
				},
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func serveMulti(w http.ResponseWriter, r *http.Request, t *testing.T) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decode POST body: %v", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ids, _ := body["seriesid"].([]any)
	series := make([]any, 0, len(ids))
	for _, rawID := range ids {
		id, _ := rawID.(string)
		series = append(series, map[string]any{
			"seriesID": id,
			"data": []any{
				map[string]any{"year": "2025", "period": "M12", "periodName": "December", "value": "3.9", "footnotes": []any{}},
				map[string]any{"year": "2025", "period": "M11", "periodName": "November", "value": "3.8", "footnotes": []any{}},
			},
		})
	}
	resp := map[string]any{
		"status":       "REQUEST_SUCCEEDED",
		"responseTime": 20,
		"message":      []string{},
		"Results":      map[string]any{"series": series},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func TestSeriesSingleGET(t *testing.T) {
	srv := makeServer(t)
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	sd, err := c.Series(context.Background(), "LNS14000000", SeriesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sd.SeriesID != "LNS14000000" {
		t.Errorf("SeriesID = %q, want LNS14000000", sd.SeriesID)
	}
	if len(sd.Data) != 3 {
		t.Errorf("len(Data) = %d, want 3", len(sd.Data))
	}
	if sd.Data[0].Value != "4.3" {
		t.Errorf("first value = %q, want 4.3", sd.Data[0].Value)
	}
}

func TestMultiSeriesPOST(t *testing.T) {
	srv := makeServer(t)
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	results, err := c.MultiSeries(context.Background(),
		[]string{"LNS14000000", "CUUR0000SA0"},
		SeriesOptions{StartYear: "2025", EndYear: "2025"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d series, want 2", len(results))
	}
	if results[0].SeriesID != "LNS14000000" {
		t.Errorf("results[0].SeriesID = %q, want LNS14000000", results[0].SeriesID)
	}
	if results[1].SeriesID != "CUUR0000SA0" {
		t.Errorf("results[1].SeriesID = %q, want CUUR0000SA0", results[1].SeriesID)
	}
	if len(results[0].Data) != 2 {
		t.Errorf("len(results[0].Data) = %d, want 2", len(results[0].Data))
	}
}

func TestLatestFilter(t *testing.T) {
	srv := makeServer(t)
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	sd, err := c.Series(context.Background(), "LNS14000000", SeriesOptions{Latest: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sd.Data) != 1 {
		t.Errorf("Latest=true: len(Data) = %d, want 1", len(sd.Data))
	}
	if sd.Data[0].Year != "2026" || sd.Data[0].Period != "M05" {
		t.Errorf("unexpected latest: %+v", sd.Data[0])
	}
}

func TestPeriodFormatting(t *testing.T) {
	srv := makeServer(t)
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	sd, err := c.Series(context.Background(), "LNS14000000", SeriesOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(sd.Data) != 2 {
		t.Errorf("Limit=2: len(Data) = %d, want 2", len(sd.Data))
	}
	for _, dp := range sd.Data {
		if dp.Period == "" {
			t.Errorf("DataPoint missing Period: %+v", dp)
		}
		if dp.PeriodName == "" {
			t.Errorf("DataPoint missing PeriodName: %+v", dp)
		}
	}
}

func TestRetryOn503(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serveOne(w, "LNS14000000")
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = srv.URL
	cfg.Rate = 0

	c := NewClient(cfg)
	sd, err := c.Series(context.Background(), "LNS14000000", SeriesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hits != 3 {
		t.Errorf("server saw %d hits, want 3", hits)
	}
	if len(sd.Data) == 0 {
		t.Error("expected data after retry")
	}
}
