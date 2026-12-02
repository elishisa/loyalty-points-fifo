// Package api exposes the point ledger over a small JSON HTTP API.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/elishisa/loyalty-points-fifo/points"
)

// Server wires HTTP routes to a ledger. Now is injectable for testing.
type Server struct {
	Ledger *points.Ledger
	Now    func() time.Time
}

// Routes returns the HTTP handler.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users/{id}/earn", s.earn)
	mux.HandleFunc("POST /users/{id}/redeem", s.redeem)
	mux.HandleFunc("GET /users/{id}/balance", s.balance)
	mux.HandleFunc("GET /users/{id}/history", s.history)
	mux.HandleFunc("POST /jobs/expire", s.expire)
	mux.HandleFunc("POST /jobs/reminders", s.reminders)
	return mux
}

type amountRequest struct {
	Amount int64  `json:"amount"`
	Note   string `json:"note"`
}

func (s *Server) earn(w http.ResponseWriter, r *http.Request) {
	var req amountRequest
	if !decode(w, r, &req) {
		return
	}
	tx, err := s.Ledger.Earn(r.PathValue("id"), req.Amount, req.Note, s.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tx)
}

func (s *Server) redeem(w http.ResponseWriter, r *http.Request) {
	var req amountRequest
	if !decode(w, r, &req) {
		return
	}
	tx, err := s.Ledger.Redeem(r.PathValue("id"), req.Amount, req.Note, s.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tx)
}

func (s *Server) balance(w http.ResponseWriter, r *http.Request) {
	id, now := r.PathValue("id"), s.Now()
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"balance": s.Ledger.Balance(id, now),
		"lots":    s.Ledger.Lots(id, now),
	})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Ledger.History(r.PathValue("id")))
}

func (s *Server) expire(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Ledger.ExpireAll(s.Now()))
}

func (s *Server) reminders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Ledger.DueReminders(s.Now()))
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, points.ErrInvalidAmount), errors.Is(err, points.ErrEmptyUserID):
		status = http.StatusBadRequest
	case errors.Is(err, points.ErrInsufficientPoint):
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
