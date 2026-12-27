package persistence

const postgresSchemaV1 = `
CREATE SCHEMA @;
CREATE TABLE @.host_meta (
  singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
  version INTEGER NOT NULL, key_check BYTEA NOT NULL
);
-- Preserve the exact Host JSON bytes. PostgreSQL jsonb rejects U+0000,
-- which is valid in process output and IM content. Escape this byte only
-- in the query projection. Escape literal backslashes before touching JSON
-- escapes. fragment reverses the projection for returned JSON subtrees.
CREATE FUNCTION @.fields(payload bytea) RETURNS jsonb
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT CASE WHEN strpos(body, '\u0000') = 0 AND strpos(body, '\u0001') = 0
    THEN body::jsonb
    ELSE replace(replace(replace(body, '\\', '\u005c'), '\u0001', '\u0001E'), '\u0000', '\u0001N')::jsonb
  END FROM (SELECT convert_from(payload, 'UTF8') AS body) input
$$;
CREATE FUNCTION @.fragment(body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT replace(replace(replace(body::text, '\\', '\u005c'), '\u0001N', '\u0000'), '\u0001E', '\u0001')
$$;
CREATE TABLE @.documents (
  kind TEXT COLLATE "C" NOT NULL, id TEXT COLLATE "C" NOT NULL,
  revision BIGINT NOT NULL, data BYTEA NOT NULL,
  PRIMARY KEY (kind, id)
);
CREATE INDEX sessions_by_agent ON @.documents ((@.fields(data)->>'agent_id'), id)
  WHERE kind='sessions';
CREATE INDEX processes_by_session ON @.documents ((@.fields(data)->>'session_id'), id)
  WHERE kind='process_outputs';
CREATE INDEX outbox_pending ON @.documents (id)
  WHERE kind='outbox' AND (@.fields(data)->>'status') IS DISTINCT FROM 'accepted';
CREATE INDEX outbox_group ON @.documents ((COALESCE(@.fields(data)->>'group_id','')), id)
  WHERE kind='outbox';
CREATE TABLE @.versions (
  kind TEXT COLLATE "C" NOT NULL, id TEXT COLLATE "C" NOT NULL,
  revision BIGINT NOT NULL, data BYTEA NOT NULL,
  PRIMARY KEY (kind, id, revision)
);
CREATE TABLE @.secrets (id TEXT PRIMARY KEY, value BYTEA NOT NULL);
CREATE TABLE @.observations (
  sequence BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  id TEXT NOT NULL UNIQUE, connection_id TEXT NOT NULL, conversation_id TEXT NOT NULL,
  external_id TEXT NOT NULL, payload BYTEA NOT NULL,
  UNIQUE (connection_id, external_id)
);
CREATE INDEX observation_conversation ON @.observations (conversation_id, sequence);
CREATE INDEX observation_message ON @.observations (conversation_id, (@.fields(payload)->>'message_id'), sequence);
CREATE TABLE @.deliveries (
  event_id TEXT PRIMARY KEY, session_id TEXT NOT NULL, state TEXT NOT NULL, error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE @.operations (
  id TEXT COLLATE "C" PRIMARY KEY, kind TEXT COLLATE "C" NOT NULL,
  state TEXT NOT NULL, data BYTEA NOT NULL
);
CREATE TABLE @.outbox_keys (intent_key TEXT PRIMARY KEY, outbox_id TEXT NOT NULL);
CREATE TABLE @.auxiliary_usage (
  slot BIGINT NOT NULL, agent_id TEXT NOT NULL, session_id TEXT NOT NULL,
  profile_id TEXT NOT NULL, provider_id TEXT NOT NULL, model_id TEXT NOT NULL, purpose TEXT NOT NULL,
  requests BIGINT NOT NULL, reported_requests BIGINT NOT NULL, input_tokens BIGINT NOT NULL,
  output_tokens BIGINT NOT NULL, cached_input_tokens BIGINT NOT NULL, cache_known_input_tokens BIGINT NOT NULL,
  PRIMARY KEY (session_id, slot, profile_id, provider_id, model_id, purpose)
);
CREATE INDEX auxiliary_usage_time ON @.auxiliary_usage (slot);
`
