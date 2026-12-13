package db

import (
	"fmt"

	"github.com/google/uuid"
)

// NewID returns a time-ordered (version 7) UUID for a new row's key. Rows
// inserted one after another get IDs that sort in insertion order, so inserts
// land at the end of the primary key index instead of scattering across it.
//
// A v7 ID carries its creation time in its first 48 bits. Use it for row keys
// only, never for tokens, secrets or anything that must be unguessable.
func NewID() (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("new id: %w", err)
	}
	return id, nil
}
