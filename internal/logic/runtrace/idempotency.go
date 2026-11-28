package runtrace

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var ErrIdempotencyConflict = errors.New("idempotency key already used with a different request")

const idempotencyKeyPrefix = "runtrace.idempotency."

type idempotencyRecord struct {
	RunID     string    `json:"run_id"`
	Digest    string    `json:"digest"`
	CreatedAt time.Time `json:"created_at"`
}

// ReserveRunID persists the deduplication decision before a run can be
// dispatched. A reservation without a run is intentionally left ambiguous:
// retrying must never create a second potentially mutating execution.
func (s *Store) ReserveRunID(scope, key, digest, proposedID string) (string, bool, error) {
	if s == nil {
		return "", false, fmt.Errorf("run trace storage not available")
	}
	s.idempotencyMu.Lock()
	defer s.idempotencyMu.Unlock()
	storageKey := idempotencyStorageKey(scope, key)
	previous, found, err := s.loadRunReservation(storageKey)
	if err != nil {
		return "", false, err
	}
	if found {
		if previous.Digest != digest {
			return previous.RunID, true, ErrIdempotencyConflict
		}
		return previous.RunID, true, nil
	}
	record := idempotencyRecord{RunID: proposedID, Digest: digest, CreatedAt: time.Now().UTC()}
	data, err := json.Marshal(record)
	if err != nil {
		return "", false, err
	}
	if err := s.storage.Set(storageKey, data); err != nil {
		return "", false, err
	}
	return proposedID, false, nil
}

// LookupReservedRunID reads the same durable reservation used by submission.
func (s *Store) LookupReservedRunID(scope, key string) (string, bool, error) {
	record, found, err := s.loadRunReservation(idempotencyStorageKey(scope, key))
	return record.RunID, found, err
}

func idempotencyStorageKey(scope, key string) string {
	keyHash := sha256.Sum256([]byte(scope + "\x00" + key))
	return fmt.Sprintf("%s%x", idempotencyKeyPrefix, keyHash)
}

func (s *Store) loadRunReservation(storageKey string) (idempotencyRecord, bool, error) {
	if s == nil || s.storage == nil {
		return idempotencyRecord{}, false, fmt.Errorf("run trace storage not available")
	}
	data, err := s.storage.Get(storageKey)
	if err != nil || len(data) == 0 {
		return idempotencyRecord{}, false, err
	}
	var record idempotencyRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return idempotencyRecord{}, false, fmt.Errorf("invalid idempotency record: %w", err)
	}
	return record, true, nil
}
