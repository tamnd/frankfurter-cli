package frankfurter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tamnd/frankfurter-cli/frankfurter"
)

func newTestClient(ts *httptest.Server) *frankfurter.Client {
	cfg := frankfurter.DefaultConfig()
	cfg.BaseURL = ts.URL
	cfg.Rate = 0
	return frankfurter.NewClient(cfg)
}

func TestUserAgent(t *testing.T) {
	var gotUA string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		payload := `{"amount":1,"base":"EUR","date":"2026-06-12","rates":{"USD":1.08}}`
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer ts.Close()

	c := newTestClient(ts)
	_, err := c.Latest(context.Background(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotUA == "" {
		t.Error("User-Agent header not set")
	}
	if !strings.Contains(gotUA, "frankfurter-cli") {
		t.Errorf("User-Agent %q does not contain 'frankfurter-cli'", gotUA)
	}
}

func TestLatest(t *testing.T) {
	payload := `{"amount":1,"base":"USD","date":"2026-06-12","rates":{"EUR":0.864531,"JPY":160.232}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer ts.Close()

	c := newTestClient(ts)
	rate, err := c.Latest(context.Background(), "USD", []string{"EUR", "JPY"})
	if err != nil {
		t.Fatal(err)
	}
	if rate.Base != "USD" {
		t.Errorf("Base = %q, want USD", rate.Base)
	}
	if rate.Date != "2026-06-12" {
		t.Errorf("Date = %q, want 2026-06-12", rate.Date)
	}
	if rate.Rates["EUR"] != 0.864531 {
		t.Errorf("EUR rate = %v, want 0.864531", rate.Rates["EUR"])
	}
	if rate.Rates["JPY"] != 160.232 {
		t.Errorf("JPY rate = %v, want 160.232", rate.Rates["JPY"])
	}
}

func TestCurrencies(t *testing.T) {
	payload := map[string]string{
		"AUD": "Australian Dollar",
		"EUR": "Euro",
		"USD": "United States Dollar",
		"JPY": "Japanese Yen",
		"GBP": "Pound Sterling",
	}
	b, _ := json.Marshal(payload)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer ts.Close()

	c := newTestClient(ts)
	currencies, err := c.Currencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(currencies) != 5 {
		t.Fatalf("got %d currencies, want 5", len(currencies))
	}
	// Should be sorted by code
	if currencies[0].Code != "AUD" {
		t.Errorf("first currency = %q, want AUD", currencies[0].Code)
	}
	// Check EUR name
	for _, cur := range currencies {
		if cur.Code == "EUR" {
			if cur.Name != "Euro" {
				t.Errorf("EUR name = %q, want Euro", cur.Name)
			}
			return
		}
	}
	t.Error("EUR not found in currencies")
}

func TestHistoryURL(t *testing.T) {
	var gotPath string
	var gotQuery string
	payload := `{"amount":1,"base":"USD","start_date":"2026-01-01","end_date":"2026-01-05","rates":{"2025-12-31":{"EUR":0.96},"2026-01-02":{"EUR":0.97}}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer ts.Close()

	c := newTestClient(ts)
	entries, err := c.History(context.Background(), "2026-01-01", "2026-01-05", "USD", []string{"EUR"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotPath, "2026-01-01..2026-01-05") {
		t.Errorf("URL path %q does not contain date range", gotPath)
	}
	if !strings.Contains(gotQuery, "from=USD") {
		t.Errorf("URL query %q does not contain from=USD", gotQuery)
	}
	if len(entries) != 2 {
		t.Errorf("got %d entries, want 2", len(entries))
	}
	// Should be sorted ascending
	if entries[0].Date != "2025-12-31" {
		t.Errorf("first date = %q, want 2025-12-31", entries[0].Date)
	}
}

func TestConvertMath(t *testing.T) {
	// Rate: 1 USD = 0.85 EUR
	payload := `{"amount":1,"base":"USD","date":"2026-06-12","rates":{"EUR":0.85}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer ts.Close()

	c := newTestClient(ts)
	rate, err := c.Latest(context.Background(), "USD", []string{"EUR"})
	if err != nil {
		t.Fatal(err)
	}
	// Convert 100 USD to EUR
	amount := 100.0
	result := amount * rate.Rates["EUR"]
	if result != 85.0 {
		t.Errorf("convert 100 USD = %v EUR, want 85.0", result)
	}
}

func TestRetry503(t *testing.T) {
	var hits int
	payload := `{"amount":1,"base":"EUR","date":"2026-06-12","rates":{"USD":1.08}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer ts.Close()

	cfg := frankfurter.DefaultConfig()
	cfg.BaseURL = ts.URL
	cfg.Rate = 0
	cfg.Retries = 5
	c := frankfurter.NewClient(cfg)
	_, err := c.Latest(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("unexpected error after retry: %v", err)
	}
	if hits < 3 {
		t.Errorf("expected at least 3 hits (retries), got %d", hits)
	}
}
