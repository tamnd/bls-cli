// Package bls is the library behind the bls command line:
// the HTTP client, request shaping, and the typed data models for the
// Bureau of Labor Statistics (BLS) Public Data API.
//
// The Client here is the spine every command shares. It sets a real
// User-Agent, paces requests so a busy session stays polite, and retries the
// transient failures (429 and 5xx) that any public site throws under load.
package bls

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Config holds all tunable settings for the BLS client.
type Config struct {
	BaseURL         string
	UserAgent       string
	RegistrationKey string // optional; empty = anonymous tier
	Rate            time.Duration
	Timeout         time.Duration
	Retries         int
}

// DefaultConfig returns a Config with sensible defaults for the BLS public API.
func DefaultConfig() Config {
	return Config{
		BaseURL:   "https://api.bls.gov/publicAPI/v2",
		UserAgent: "bls-cli/0.1.0 (github.com/tamnd/bls-cli)",
		Rate:      500 * time.Millisecond,
		Timeout:   30 * time.Second,
		Retries:   3,
	}
}

// Client talks to the BLS Public Data API over HTTPS.
type Client struct {
	cfg  Config
	http *http.Client
	mu   sync.Mutex
	last time.Time
}

// NewClient returns a Client configured by cfg.
func NewClient(cfg Config) *Client {
	return &Client{
		cfg:  cfg,
		http: &http.Client{Timeout: cfg.Timeout},
	}
}

// --- data models ---

// SeriesData is the outer wrapper for one time series response.
type SeriesData struct {
	SeriesID string      `json:"series_id" kit:"id"`
	Data     []DataPoint `json:"data"`
}

// DataPoint is one observation in a series.
type DataPoint struct {
	Year       string     `json:"year"`
	Period     string     `json:"period"`      // M01–M12, Q01–Q04, A01
	PeriodName string     `json:"period_name"`
	Value      string     `json:"value"`
	Footnotes  []Footnote `json:"footnotes,omitempty"`
}

// Footnote is an annotation attached to a data point.
type Footnote struct {
	Code string `json:"code"`
	Text string `json:"text,omitempty"`
}

// --- API response shapes ---

type apiResponse struct {
	Status       string      `json:"status"`
	ResponseTime int         `json:"responseTime"`
	Message      []string    `json:"message"`
	Results      *apiResults `json:"Results"`
}

type apiResults struct {
	Series []apiSeries `json:"series"`
}

type apiSeries struct {
	SeriesID string       `json:"seriesID"`
	Data     []apiPoint   `json:"data"`
}

type apiPoint struct {
	Year       string        `json:"year"`
	Period     string        `json:"period"`
	PeriodName string        `json:"periodName"`
	Value      string        `json:"value"`
	Footnotes  []apiFootnote `json:"footnotes"`
}

type apiFootnote struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// --- public methods ---

// SeriesOptions controls filtering for Series and MultiSeries calls.
type SeriesOptions struct {
	StartYear string // e.g. "2022"; empty = BLS default (last 3 years)
	EndYear   string // e.g. "2023"; empty = BLS default
	Latest    bool   // if true, return only the first (most recent) data point
	Limit     int    // max data points to return; 0 = all
}

// Series fetches data for a single series via GET
// /timeseries/data/{seriesId}.
func (c *Client) Series(ctx context.Context, seriesID string, opts SeriesOptions) (*SeriesData, error) {
	u := c.cfg.BaseURL + "/timeseries/data/" + strings.TrimSpace(seriesID)
	params := []string{}
	if opts.StartYear != "" {
		params = append(params, "startyear="+opts.StartYear)
	}
	if opts.EndYear != "" {
		params = append(params, "endyear="+opts.EndYear)
	}
	if c.cfg.RegistrationKey != "" {
		params = append(params, "registrationkey="+c.cfg.RegistrationKey)
	}
	if len(params) > 0 {
		u += "?" + strings.Join(params, "&")
	}

	body, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}

	var resp apiResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode series response: %w", err)
	}
	if resp.Status != "REQUEST_SUCCEEDED" {
		msg := strings.Join(resp.Message, "; ")
		return nil, fmt.Errorf("BLS API error: %s", msg)
	}
	if resp.Results == nil || len(resp.Results.Series) == 0 {
		return nil, fmt.Errorf("no series returned for %s", seriesID)
	}

	sd := convertSeries(resp.Results.Series[0])
	applyOpts(sd, opts)
	return sd, nil
}

// MultiSeries fetches data for multiple series IDs via POST
// /timeseries/data/.
func (c *Client) MultiSeries(ctx context.Context, seriesIDs []string, opts SeriesOptions) ([]*SeriesData, error) {
	if len(seriesIDs) == 0 {
		return nil, fmt.Errorf("at least one series ID is required")
	}

	reqBody := map[string]any{
		"seriesid": seriesIDs,
	}
	if opts.StartYear != "" {
		reqBody["startyear"] = opts.StartYear
	}
	if opts.EndYear != "" {
		reqBody["endyear"] = opts.EndYear
	}
	if c.cfg.RegistrationKey != "" {
		reqBody["registrationkey"] = c.cfg.RegistrationKey
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}

	body, err := c.post(ctx, c.cfg.BaseURL+"/timeseries/data/", payload)
	if err != nil {
		return nil, err
	}

	var resp apiResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode multi series response: %w", err)
	}
	if resp.Status != "REQUEST_SUCCEEDED" {
		msg := strings.Join(resp.Message, "; ")
		return nil, fmt.Errorf("BLS API error: %s", msg)
	}
	if resp.Results == nil {
		return nil, fmt.Errorf("no results returned")
	}

	out := make([]*SeriesData, 0, len(resp.Results.Series))
	for _, s := range resp.Results.Series {
		sd := convertSeries(s)
		applyOpts(sd, opts)
		out = append(out, sd)
	}
	return out, nil
}

// --- HTTP helpers ---

func (c *Client) get(ctx context.Context, url string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff(attempt)):
			}
		}
		body, retry, err := c.doGet(ctx, url)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, fmt.Errorf("get %s: %w", url, lastErr)
}

func (c *Client) post(ctx context.Context, url string, payload []byte) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff(attempt)):
			}
		}
		body, retry, err := c.doPost(ctx, url, payload)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, fmt.Errorf("post %s: %w", url, lastErr)
}

func (c *Client) doGet(ctx context.Context, url string) (body []byte, retry bool, err error) {
	c.pace()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	return c.do(req)
}

func (c *Client) doPost(ctx context.Context, url string, payload []byte) (body []byte, retry bool, err error) {
	c.pace()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *Client) do(req *http.Request) (body []byte, retry bool, err error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("http %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("http %d", resp.StatusCode)
	}

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, err
	}
	return b, false, nil
}

// pace blocks until at least Rate has passed since the previous request.
func (c *Client) pace() {
	if c.cfg.Rate <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := c.cfg.Rate - time.Since(c.last); wait > 0 {
		time.Sleep(wait)
	}
	c.last = time.Now()
}

func backoff(attempt int) time.Duration {
	d := time.Duration(attempt) * 500 * time.Millisecond
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	return d
}

// --- conversion helpers ---

func convertSeries(s apiSeries) *SeriesData {
	sd := &SeriesData{
		SeriesID: s.SeriesID,
		Data:     make([]DataPoint, 0, len(s.Data)),
	}
	for _, p := range s.Data {
		dp := DataPoint{
			Year:       p.Year,
			Period:     p.Period,
			PeriodName: p.PeriodName,
			Value:      p.Value,
		}
		for _, fn := range p.Footnotes {
			if fn.Code != "" {
				dp.Footnotes = append(dp.Footnotes, Footnote{Code: fn.Code, Text: fn.Text})
			}
		}
		sd.Data = append(sd.Data, dp)
	}
	return sd
}

func applyOpts(sd *SeriesData, opts SeriesOptions) {
	if opts.Latest && len(sd.Data) > 0 {
		sd.Data = sd.Data[:1]
		return
	}
	if opts.Limit > 0 && len(sd.Data) > opts.Limit {
		sd.Data = sd.Data[:opts.Limit]
	}
}
