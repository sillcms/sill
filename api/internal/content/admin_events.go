package content

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
)

func publishEntryChangedTx(ctx context.Context, tx pgx.Tx, e Entry, actor *auth.User) error {
	id := e.ID
	version := e.Version
	var termsVersion *int
	if e.TermsVersion != nil {
		tv := *e.TermsVersion
		termsVersion = &tv
	} else {
		var tv int
		err := tx.QueryRow(ctx, `SELECT terms_version FROM entries WHERE id = $1`, id).Scan(&tv)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			termsVersion = &tv
		}
	}
	return adminevents.Publish(ctx, tx, adminevents.Event{
		Type:         adminevents.TypeEntryChanged,
		ActorID:      actorID(actor),
		EntryID:      &id,
		AuthorID:     e.AuthorID,
		Version:      &version,
		TermsVersion: termsVersion,
	})
}

func publishReviewChangedTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, authorID *uuid.UUID, actor *auth.User) error {
	return adminevents.Publish(ctx, tx, adminevents.Event{
		Type:     adminevents.TypeReviewChanged,
		ActorID:  actorID(actor),
		EntryID:  &entryID,
		AuthorID: authorID,
	})
}

func actorID(u *auth.User) *uuid.UUID {
	if u == nil {
		return nil
	}
	id := u.ID
	return &id
}
