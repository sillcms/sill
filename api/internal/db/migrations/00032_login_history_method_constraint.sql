-- +goose Up
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey'));

-- +goose Down
