package deploy

import (
	"context"

	"github.com/google/uuid"
)

type actorKey struct{}

// WithActor returns ctx carrying the user whose request made the write, so a
// store can name that user in the change it records without every method
// taking one. The admin route group and the MCP tools set it.
func WithActor(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, actorKey{}, id)
}

// ActorFrom returns the user WithActor set, or nil for a write made by the
// system (a scheduled publish, a CLI command).
func ActorFrom(ctx context.Context) *uuid.UUID {
	id, ok := ctx.Value(actorKey{}).(uuid.UUID)
	if !ok {
		return nil
	}
	return &id
}

// ChangeFor names a write for the deploy history: its summary, credited to the
// user in ctx.
func ChangeFor(ctx context.Context, summary string) Change {
	return Change{Kind: KindPublish, ActorID: ActorFrom(ctx), ImpersonatorID: ImpersonatorFrom(ctx), Summary: summary}
}

type impersonatorKey struct{}

// WithImpersonator returns ctx carrying the administrator who is viewing the
// admin as the actor, so a write that records its actor also records who was
// really at the keyboard.
func WithImpersonator(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, impersonatorKey{}, id)
}

// ImpersonatorFrom returns the administrator WithImpersonator set, or nil
// when nobody is impersonating.
func ImpersonatorFrom(ctx context.Context) *uuid.UUID {
	id, ok := ctx.Value(impersonatorKey{}).(uuid.UUID)
	if !ok {
		return nil
	}
	return &id
}
