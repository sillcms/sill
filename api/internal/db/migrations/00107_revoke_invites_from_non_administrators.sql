-- +goose Up
-- Only administrators send invites, and demoting or deactivating one now
-- revokes the links they sent. Links sent by someone who was demoted or
-- deactivated before that rule shipped are still open; close them. A link whose
-- sender was deleted (invited_by NULL) predates no such rule and stays.
UPDATE user_invites i SET revoked_at = now()
FROM users u
WHERE u.id = i.invited_by
  AND i.used_at IS NULL
  AND i.revoked_at IS NULL
  AND (u.role <> 'administrator' OR u.deactivated_at IS NOT NULL);

-- +goose Down
-- A revoked link cannot be told apart from one revoked by hand, so it stays revoked.
SELECT 1;
