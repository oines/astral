package persistence

const postgresSchemaV1 = `
CREATE SCHEMA astral_host;
CREATE TABLE astral_host.format (
  singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
  version INTEGER NOT NULL
);
INSERT INTO astral_host.format(version) VALUES (1);

-- SET LOCAL and set_config(..., true) reset to an unset or empty setting.
-- Both states match no rows, and cannot supply a missing key to an INSERT.
CREATE FUNCTION astral_host.scope() RETURNS bytea
LANGUAGE SQL STABLE PARALLEL SAFE AS $$
  SELECT decode(NULLIF(current_setting('astral.namespace_key',true),''),'hex')
$$;
CREATE TABLE astral_host.workspaces (
  namespace_key BYTEA PRIMARY KEY DEFAULT astral_host.scope() CHECK (octet_length(namespace_key)=32),
  key_check BYTEA NOT NULL CHECK (octet_length(key_check)=32),
  observation_head BIGINT NOT NULL DEFAULT 0
);
-- Preserve the exact Host JSON bytes. PostgreSQL jsonb rejects U+0000,
-- which is valid in process output and IM content. Escape this byte only
-- in the query projection. Escape literal backslashes before touching JSON
-- escapes. fragment reverses the projection for returned JSON subtrees.
CREATE FUNCTION astral_host.fields(payload bytea) RETURNS jsonb
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT CASE WHEN strpos(body, '\u0000') = 0 AND strpos(body, '\u0001') = 0
    THEN body::jsonb
    ELSE replace(replace(replace(body, '\\', '\u005c'), '\u0001', '\u0001E'), '\u0000', '\u0001N')::jsonb
  END FROM (SELECT convert_from(payload, 'UTF8') AS body) input
$$;
CREATE FUNCTION astral_host.fragment(body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT replace(replace(replace(body::text, '\\', '\u005c'), '\u0001N', '\u0000'), '\u0001E', '\u0001')
$$;
CREATE TABLE astral_host.documents (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  kind TEXT COLLATE "C" NOT NULL, id TEXT COLLATE "C" NOT NULL,
  revision BIGINT NOT NULL, data BYTEA NOT NULL,
  PRIMARY KEY (namespace_key, kind, id)
);
CREATE INDEX sessions_by_agent ON astral_host.documents (namespace_key, (astral_host.fields(data)->>'agent_id'), id)
  WHERE kind='sessions';
CREATE INDEX pending_deletions ON astral_host.documents (namespace_key, kind, id)
  WHERE (kind='agents' AND astral_host.fields(data)->>'deletion'='true')
     OR (kind='sessions' AND astral_host.fields(data)->>'deletion' IS NOT NULL);
CREATE INDEX active_session_routes ON astral_host.documents(namespace_key,id)
  WHERE kind='sessions' AND (astral_host.fields(data)->>'subagent_parent_id' IS NOT NULL
    OR astral_host.fields(data)->>'binding_id' IS NOT NULL)
    AND astral_host.fields(data)->>'archived' IS DISTINCT FROM 'true'
    AND astral_host.fields(data)->>'deletion' IS NULL;
CREATE INDEX processes_by_session ON astral_host.documents (namespace_key, (astral_host.fields(data)->>'session_id'), id)
  WHERE kind='process_outputs';
CREATE INDEX outbox_pending ON astral_host.documents (namespace_key, id)
  WHERE kind='outbox' AND (astral_host.fields(data)->>'status') IS DISTINCT FROM 'accepted';
CREATE INDEX outbox_group ON astral_host.documents (namespace_key, (COALESCE(astral_host.fields(data)->>'group_id','')), id)
  WHERE kind='outbox';
CREATE TABLE astral_host.versions (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  kind TEXT COLLATE "C" NOT NULL, id TEXT COLLATE "C" NOT NULL,
  revision BIGINT NOT NULL, data BYTEA NOT NULL,
  PRIMARY KEY (namespace_key, kind, id, revision)
);
CREATE TABLE astral_host.secrets (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  id TEXT NOT NULL, value BYTEA NOT NULL, PRIMARY KEY (namespace_key,id)
);
CREATE TABLE astral_host.observations (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  sequence BIGINT NOT NULL,
  id TEXT NOT NULL, connection_id TEXT NOT NULL, conversation_id TEXT NOT NULL,
  external_id TEXT NOT NULL, payload BYTEA NOT NULL,
  PRIMARY KEY (namespace_key, sequence), UNIQUE (namespace_key, id), UNIQUE (namespace_key, connection_id, external_id)
);
CREATE INDEX observation_conversation ON astral_host.observations (namespace_key, conversation_id, sequence);
CREATE INDEX observation_message ON astral_host.observations (namespace_key, conversation_id, (astral_host.fields(payload)->>'message_id'), sequence);
CREATE TABLE astral_host.deliveries (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  event_id TEXT NOT NULL, session_id TEXT NOT NULL, state TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (namespace_key, event_id)
);
CREATE TABLE astral_host.operations (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  id TEXT COLLATE "C" NOT NULL, kind TEXT COLLATE "C" NOT NULL,
  state TEXT NOT NULL, data BYTEA NOT NULL, PRIMARY KEY (namespace_key, id)
);
CREATE TABLE astral_host.outbox_keys (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  intent_key TEXT NOT NULL, outbox_id TEXT NOT NULL, PRIMARY KEY (namespace_key,intent_key)
);
CREATE TABLE astral_host.auxiliary_usage (
  namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
  slot BIGINT NOT NULL, agent_id TEXT NOT NULL, session_id TEXT NOT NULL,
  profile_id TEXT NOT NULL, provider_id TEXT NOT NULL, model_id TEXT NOT NULL, purpose TEXT NOT NULL,
  requests BIGINT NOT NULL, reported_requests BIGINT NOT NULL, input_tokens BIGINT NOT NULL,
  output_tokens BIGINT NOT NULL, cached_input_tokens BIGINT NOT NULL, cache_known_input_tokens BIGINT NOT NULL,
  PRIMARY KEY (namespace_key, session_id, slot, profile_id, provider_id, model_id, purpose)
);
CREATE INDEX auxiliary_usage_time ON astral_host.auxiliary_usage (namespace_key, slot);

-- FORCE also restricts the table owner. Administrative BYPASSRLS roles
-- still use the explicit namespace predicates in the Host queries.
DO $$
DECLARE t TEXT;
BEGIN
  FOREACH t IN ARRAY ARRAY['workspaces','documents','versions','secrets','observations',
                            'deliveries','operations','outbox_keys','auxiliary_usage'] LOOP
    EXECUTE format('ALTER TABLE astral_host.%I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE astral_host.%I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY workspace ON astral_host.%I
        USING (namespace_key=astral_host.scope()) WITH CHECK (namespace_key=astral_host.scope())', t);
  END LOOP;
END $$;
`
