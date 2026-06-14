// Package frankfurter is the library behind the frankfurter command line:
// the HTTP client, request shaping, and the typed data models for the
// Frankfurter ECB exchange rate API at https://api.frankfurter.app.
//
// The API is public and requires no key. It exposes current and historical
// exchange rates for ~30 currencies published by the European Central Bank.
package frankfurter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Host is the Frankfurter API hostname.
const Host = "api.frankfurter.app"

// DefaultUserAgent identifies the client to the API.
const DefaultUserAgent = "frankfurter-cli/0.1.0 (github.com/tamnd/frankfurter-cli)"

// Config holds constructor parameters for Client.
type Config struct {
	BaseURL   string
	UserAgent string
	Rate      time.Duration // minimum time between requests
	Timeout   time.Duration
	Retries   int
}

// DefaultConfig returns production defaults.
func DefaultConfig() Config {
	return Config{
		BaseURL:   "https://" + Host,
		UserAgent: DefaultUserAgent,
		Rate:      200 * time.Millisecond,
		Timeout:   30 * time.Second,
		Retries:   3,
	}
}

// Client is the Frankfurter HTTP client.
type Client struct {
	cfg  Config
	http *http.Client
	mu   sync.Mutex
	last time.Time
}

// NewClient constructs a Client from cfg.
func NewClient(cfg Config) *Client {
	return &Client{
		cfg:  cfg,
		http: &http.Client{Timeout: cfg.Timeout},
	}
}

// Rate is the response shape for /latest and /{date}.
type Rate struct {
	Amount float64            `json:"amount"`
	Base   string             `json:"base"`
	Date   string             `json:"date"`
	Rates  map[string]float64 `json:"rates"`
}

// HistoryRate is the response shape for /{start}..{end}.
type HistoryRate struct {
	Amount    float64                       `json:"amount"`
	Base      string                        `json:"base"`
	StartDate string                        `json:"start_date"`
	EndDate   string                        `json:"end_date"`
	Rates     map[string]map[string]float64 `json:"rates"`
}

// Currency is one entry from /currencies.
type Currency struct {
	Code string
	Name string
}

// HistoryEntry is one date row returned from History(), sorted by date.
type HistoryEntry struct {
	Date  string
	Rates map[string]float64
}

// Latest fetches the most recent ECB rate snapshot.
// from is the base currency (e.g. "USD"); empty means EUR (API default).
// to is a slice of target currency codes; nil/empty means all currencies.
func (c *Client) Latest(ctx context.Context, from string, to []string) (Rate, error) {
	params := map[string]string{}
	if from != "" {
		params["from"] = strings.ToUpper(from)
	}
	if len(to) > 0 {
		params["to"] = strings.ToUpper(strings.Join(to, ","))
	}
	u := c.buildURL("/latest", params)
	body, err := c.get(ctx, u)
	if err != nil {
		return Rate{}, err
	}
	var r Rate
	if err := json.Unmarshal(body, &r); err != nil {
		return Rate{}, fmt.Errorf("parse latest: %w", err)
	}
	return r, nil
}

// Date fetches the exchange rate on a specific date.
// date must be in YYYY-MM-DD format.
func (c *Client) Date(ctx context.Context, date, from string, to []string) (Rate, error) {
	params := map[string]string{}
	if from != "" {
		params["from"] = strings.ToUpper(from)
	}
	if len(to) > 0 {
		params["to"] = strings.ToUpper(strings.Join(to, ","))
	}
	u := c.buildURL("/"+date, params)
	body, err := c.get(ctx, u)
	if err != nil {
		return Rate{}, err
	}
	var r Rate
	if err := json.Unmarshal(body, &r); err != nil {
		return Rate{}, fmt.Errorf("parse date rate: %w", err)
	}
	return r, nil
}

// History fetches exchange rates for a date range.
// start and end are YYYY-MM-DD strings.
// Returns entries sorted by date ascending.
func (c *Client) History(ctx context.Context, start, end, from string, to []string) ([]HistoryEntry, error) {
	params := map[string]string{}
	if from != "" {
		params["from"] = strings.ToUpper(from)
	}
	if len(to) > 0 {
		params["to"] = strings.ToUpper(strings.Join(to, ","))
	}
	u := c.buildURL("/"+start+".."+end, params)
	body, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	var hr HistoryRate
	if err := json.Unmarshal(body, &hr); err != nil {
		return nil, fmt.Errorf("parse history: %w", err)
	}
	entries := make([]HistoryEntry, 0, len(hr.Rates))
	for date, rates := range hr.Rates {
		entries = append(entries, HistoryEntry{Date: date, Rates: rates})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Date < entries[j].Date
	})
	return entries, nil
}

// Currencies returns the list of all supported currencies, sorted by code.
func (c *Client) Currencies(ctx context.Context) ([]Currency, error) {
	u := c.buildURL("/currencies", nil)
	body, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("parse currencies: %w", err)
	}
	out := make([]Currency, 0, len(m))
	for code, name := range m {
		out = append(out, Currency{Code: code, Name: name})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Code < out[j].Code
	})
	return out, nil
}

// buildURL constructs a full API URL with query parameters.
func (c *Client) buildURL(path string, params map[string]string) string {
	base := strings.TrimRight(c.cfg.BaseURL, "/")
	if len(params) == 0 {
		return base + path
	}
	q := url.Values{}
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	return base + path + "?" + q.Encode()
}

// get fetches a URL with pacing and retries.
func (c *Client) get(ctx context.Context, rawURL string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff(attempt)):
			}
		}
		body, retry, err := c.do(ctx, rawURL)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, fmt.Errorf("get %s: %w", rawURL, lastErr)
}

func (c *Client) do(ctx context.Context, rawURL string) (body []byte, retry bool, err error) {
	c.pace()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)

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

func (c *Client) pace() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.Rate <= 0 {
		return
	}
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
