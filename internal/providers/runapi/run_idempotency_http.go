package runapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/google/uuid"
)

const maxRunIdempotencyKey = 128

// handleRunReservation observes acceptance without reconstructing the original
// request or exposing run content.
func (s *Server) handleRunReservation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireAPIKey(w, r, s.apiKey) {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	channels := query["channel_id"]
	keys := r.Header.Values(IdempotencyKeyHeader)
	if err != nil || len(channels) != 1 || strings.TrimSpace(channels[0]) == "" || len(keys) != 1 {
		http.Error(w, "Bad Request: one channel_id and Idempotency-Key are required", http.StatusBadRequest)
		return
	}
	key := strings.TrimSpace(keys[0])
	if key == "" || len(key) > maxRunIdempotencyKey {
		http.Error(w, "Bad Request: Idempotency-Key must contain 1 to 128 bytes", http.StatusBadRequest)
		return
	}
	runID, found, accepted, err := s.observeRunReservation(channels[0], key)
	switch {
	case err != nil:
		slog.Error("matrix run reservation lookup failed", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	case !found:
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "reservation_not_found"})
	case !accepted:
		writeJSON(w, http.StatusConflict, map[string]string{"code": "acceptance_uncertain", "run_id": runID})
	default:
		writeJSON(w, http.StatusOK, map[string]string{"run_id": runID})
	}
}

func (s *Server) observeRunReservation(channelID, key string) (runID string, found, accepted bool, err error) {
	// Share the acceptance lock so a GET cannot see the transient gap between
	// a concurrent POST's reservation and its first durable run record.
	s.idempotencyMu.Lock()
	defer s.idempotencyMu.Unlock()
	runID, found, err = s.runStore.LookupReservedRunID(channelID, key)
	if err != nil || !found || runID == "" {
		return runID, found, false, err
	}
	_, accepted, err = s.runStore.LoadRun(runID)
	return runID, found, accepted, err
}

// acceptNewRun serializes the durable reservation and run record. Dispatch
// starts only after the lock is released, so a racing retry sees the same ID.
func (s *Server) acceptNewRun(w http.ResponseWriter, r *http.Request, req runRequest, agentID string) (runtrace.Run, bool) {
	contract, err := req.declaredContract()
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return runtrace.Run{}, false
	}
	s.idempotencyMu.Lock()
	defer s.idempotencyMu.Unlock()
	runID, replay, ok := s.reserveRequestedRun(w, r, req, agentID)
	if !ok {
		return runtrace.Run{}, false
	}
	if replay {
		s.writeReplayedRun(w, runID)
		return runtrace.Run{}, false
	}
	run, err := s.startRun(req, agentID, runID)
	if err != nil {
		slog.Error("matrix run trace start failed", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return runtrace.Run{}, false
	}
	// Recorded before dispatch, so the declaration is on the record before the
	// prompt is: what was asked for must not be written down after the answer.
	if contract != nil {
		appendDeliveryDeclared(s.runStore, run.ID, *contract)
	}
	return run, true
}

func (s *Server) reserveRequestedRun(w http.ResponseWriter, r *http.Request, req runRequest, agentID string) (string, bool, bool) {
	key := strings.TrimSpace(r.Header.Get(IdempotencyKeyHeader))
	if key == "" {
		return "", false, true
	}
	if len(key) > maxRunIdempotencyKey {
		http.Error(w, "Bad Request: Idempotency-Key exceeds 128 bytes", http.StatusBadRequest)
		return "", false, false
	}
	payload, err := json.Marshal(req)
	if err != nil {
		http.Error(w, "Bad Request: cannot encode run request", http.StatusBadRequest)
		return "", false, false
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(append([]byte(agentID+"\x00"), payload...)))
	runID, replay, err := s.runStore.ReserveRunID(req.ChannelID, key, digest, "run-"+uuid.NewString())
	if errors.Is(err, runtrace.ErrIdempotencyConflict) {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "idempotency_payload_conflict", "run_id": runID, "message": "Idempotency-Key belongs to a different request"})
		return "", false, false
	}
	if err != nil {
		http.Error(w, "Internal Server Error: idempotency reservation failed", http.StatusInternalServerError)
		return "", false, false
	}
	return runID, replay, true
}

func (s *Server) writeReplayedRun(w http.ResponseWriter, runID string) {
	previous, found, err := s.runStore.LoadRun(runID)
	if err != nil || !found {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "acceptance_uncertain", "run_id": runID, "message": "Run reservation exists without a durable run record; inspect provider state before retrying"})
		return
	}
	w.Header().Set("Idempotency-Replayed", "true")
	writeJSON(w, http.StatusAccepted, runResponseBuilder.NewSuccess(runID, previous.Status, previous.Output))
}
