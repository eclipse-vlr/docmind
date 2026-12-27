-- Revocation retains the account name and its library. Only rotation restores access.
CREATE TABLE managed_accounts (
    name text PRIMARY KEY CHECK (name <> 'owner' AND name ~ '^[a-z][a-z0-9_-]{0,31}$'),
    digest bytea UNIQUE CHECK (octet_length(digest) = 32)
);
