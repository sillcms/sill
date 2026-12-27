package auth

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// LoginHistoryExportLimit is the most attempts one export holds.
const LoginHistoryExportLimit = 10_000

// LoginMethods are the steps a login history row can record.
var LoginMethods = []string{"password", "totp", "recovery_code", "reauth_password", "reauth_totp", "passkey", "oidc", "trusted_browser"}

// LoginHistoryEntry is one recorded authentication attempt.
type LoginHistoryEntry struct {
	ID           uuid.UUID `json:"id"`
	Email        string    `json:"email"`
	Success      bool      `json:"success"`
	Device       string    `json:"device"`
	IPAddress    string    `json:"ip_address,omitempty"`
	UserAgent    string    `json:"user_agent,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	Method       string    `json:"method"`
	ProviderKey  string    `json:"provider_key,omitempty"`
	ProviderName string    `json:"provider_name,omitempty"`
}

// LoginHistoryFilter narrows the login history. The zero value matches every
// attempt.
type LoginHistoryFilter struct {
	Success *bool
	// Method is one of LoginMethods.
	Method string
	// From is inclusive and To is not.
	From, To *time.Time
}

// LoginHistoryTotals counts every attempt that matches a filter, not only
// those on one page.
type LoginHistoryTotals struct {
	Total    int64 `json:"total"`
	SignedIn int64 `json:"signed_in"`
	Failed   int64 `json:"failed"`
}

const loginHistoryWhere = `user_id = $1
	AND ($2::boolean IS NULL OR success = $2)
	AND ($3 = '' OR method = $3)
	AND ($4::timestamptz IS NULL OR created_at >= $4)
	AND ($5::timestamptz IS NULL OR created_at < $5)`

func (f LoginHistoryFilter) args(userID uuid.UUID) []any {
	return []any{userID, f.Success, f.Method, f.From, f.To}
}

// ListLoginHistory returns the user's authentication attempts that match f,
// newest first.
func (s *Store) ListLoginHistory(ctx context.Context, userID uuid.UUID, f LoginHistoryFilter, limit, offset int) ([]LoginHistoryEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, email, success, ip_address, user_agent, created_at, method, provider_key, provider_name
		FROM login_history WHERE `+loginHistoryWhere+`
		ORDER BY created_at DESC, id DESC LIMIT $6 OFFSET $7`, append(f.args(userID), limit, offset)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (LoginHistoryEntry, error) {
		var out LoginHistoryEntry
		err := row.Scan(&out.ID, &out.Email, &out.Success, &out.IPAddress, &out.UserAgent, &out.CreatedAt, &out.Method, &out.ProviderKey, &out.ProviderName)
		out.Device = DeviceLabel(out.UserAgent)
		return out, err
	})
}

// CountLoginHistory counts the user's authentication attempts that match f.
func (s *Store) CountLoginHistory(ctx context.Context, userID uuid.UUID, f LoginHistoryFilter) (LoginHistoryTotals, error) {
	var t LoginHistoryTotals
	err := s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE success), count(*) FILTER (WHERE NOT success)
		FROM login_history WHERE `+loginHistoryWhere, f.args(userID)...).Scan(&t.Total, &t.SignedIn, &t.Failed)
	return t, err
}

// ValidLoginMethod reports whether method is one of LoginMethods.
func ValidLoginMethod(method string) bool {
	return slices.Contains(LoginMethods, method)
}
