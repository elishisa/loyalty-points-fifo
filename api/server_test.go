package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/elishisa/loyalty-points-fifo/points"
)

func TestEarnRedeemBalanceFlow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := &Server{Ledger: points.NewLedger(points.DefaultConfig), Now: func() time.Time { return now }}
	h := s.Routes()

	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	if rec := do("POST", "/users/alice/earn", `{"amount":500,"note":"signup bonus"}`); rec.Code != http.StatusCreated {
		t.Fatalf("earn: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/users/alice/redeem", `{"amount":200}`); rec.Code != http.StatusOK {
		t.Fatalf("redeem: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/users/alice/redeem", `{"amount":999}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("overspend should be 422, got %d", rec.Code)
	}
	if rec := do("POST", "/users/alice/earn", `not json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON should be 400, got %d", rec.Code)
	}

	rec := do("GET", "/users/alice/balance", "")
	var got struct{ Balance int64 }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Balance != 300 {
		t.Fatalf("balance: want 300, got %s", rec.Body)
	}
}
