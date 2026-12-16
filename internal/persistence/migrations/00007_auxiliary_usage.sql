-- +goose Up
CREATE TABLE auxiliary_usage (
    slot INTEGER NOT NULL,
    agent_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    profile_id TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    model_id TEXT NOT NULL,
    purpose TEXT NOT NULL,
    requests INTEGER NOT NULL,
    reported_requests INTEGER NOT NULL,
    input_tokens INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    cached_input_tokens INTEGER NOT NULL,
    cache_known_input_tokens INTEGER NOT NULL,
    PRIMARY KEY (session_id, slot, profile_id, provider_id, model_id, purpose)
) WITHOUT ROWID;
CREATE INDEX auxiliary_usage_time ON auxiliary_usage(slot);
