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

const postgresSchemaV2 = `
-- A revision is ordered within a Bot. superseded is the exclusive end
-- of a version's lifetime, or zero for the sole current version.
CREATE TABLE astral_host.work_nodes (
    namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
    agent_id TEXT NOT NULL, revision BIGINT NOT NULL, id TEXT NOT NULL,
    superseded BIGINT NOT NULL DEFAULT 0, session_id TEXT NOT NULL,
    created_ns BIGINT NOT NULL, archived BIGINT NOT NULL,
    pinned BIGINT NOT NULL, deleted BIGINT NOT NULL, parent_count BIGINT NOT NULL DEFAULT 0,
    data BYTEA NOT NULL,
    PRIMARY KEY (namespace_key,agent_id,revision)
);
CREATE UNIQUE INDEX work_current ON astral_host.work_nodes(namespace_key,agent_id,id) WHERE superseded=0;
CREATE INDEX work_versions ON astral_host.work_nodes(namespace_key,agent_id,id,revision);
CREATE INDEX work_recent ON astral_host.work_nodes(namespace_key,agent_id,deleted,revision DESC) WHERE superseded=0;
CREATE INDEX work_overview ON astral_host.work_nodes(namespace_key,agent_id,pinned DESC,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0;
CREATE INDEX work_roots ON astral_host.work_nodes(namespace_key,agent_id,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0 AND parent_count=0;
CREATE INDEX work_structural ON astral_host.work_nodes(namespace_key,agent_id,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0 AND parent_count<>1;
CREATE INDEX work_running ON astral_host.work_nodes(namespace_key,agent_id,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0 AND (astral_host.fields(data)->>'child_session_id') IS NOT NULL;
CREATE INDEX work_sessions ON astral_host.work_nodes(namespace_key,agent_id,session_id,revision DESC) WHERE superseded=0;
CREATE INDEX work_child ON astral_host.work_nodes(namespace_key,agent_id,(astral_host.fields(data)->>'child_session_id'),revision DESC)
    WHERE superseded=0 AND (astral_host.fields(data)->>'child_session_id') IS NOT NULL;
CREATE INDEX work_execution ON astral_host.work_nodes(namespace_key,agent_id,(astral_host.fields(data)->>'execution_id'))
    WHERE superseded=0 AND (astral_host.fields(data)->>'execution_id') IS NOT NULL;

CREATE TABLE astral_host.work_sources (
    namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
    agent_id TEXT NOT NULL, id TEXT NOT NULL, session_id TEXT NOT NULL,
    entry_id TEXT NOT NULL, input_id TEXT NOT NULL, execution_id TEXT NOT NULL,
    work_id TEXT NOT NULL, created_ns BIGINT NOT NULL, data BYTEA NOT NULL,
    PRIMARY KEY (namespace_key,agent_id,id)
);
CREATE INDEX work_evidence ON astral_host.work_sources(namespace_key,agent_id,created_ns DESC,id);
CREATE INDEX work_entries ON astral_host.work_sources(namespace_key,agent_id,session_id,entry_id);
CREATE INDEX work_entry_ids ON astral_host.work_sources(namespace_key,agent_id,entry_id);
CREATE INDEX work_inputs ON astral_host.work_sources(namespace_key,agent_id,session_id,input_id);
CREATE INDEX work_calls ON astral_host.work_sources(namespace_key,agent_id,session_id,execution_id);
CREATE INDEX work_anchors ON astral_host.work_sources(namespace_key,agent_id,work_id,created_ns DESC,id);

-- Positive revisions are versioned work references. Zero is an explicit
-- source reference. -1 records the source's own origin for access checks.
CREATE TABLE astral_host.work_refs (
    namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
    agent_id TEXT NOT NULL, target_id TEXT NOT NULL, id TEXT NOT NULL,
    revision BIGINT NOT NULL,
    PRIMARY KEY (namespace_key,agent_id,target_id,revision,id)
);
CREATE INDEX work_inputs_of ON astral_host.work_refs(namespace_key,agent_id,id,revision);

-- Visibility follows all retained evidence, even after an edge is edited.
CREATE TABLE astral_host.work_dependencies (
    namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
    agent_id TEXT NOT NULL, id TEXT NOT NULL, session_id TEXT NOT NULL,
    PRIMARY KEY (namespace_key,agent_id,id,session_id)
);
CREATE INDEX work_by_origin ON astral_host.work_dependencies(namespace_key,session_id,agent_id,id);

-- Idempotency receipts contain only a digest and revision numbers, never a
-- second copy of a title, note, or evidence payload that could outlive erasure.
CREATE TABLE astral_host.work_receipts (
    namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
    agent_id TEXT NOT NULL, operation_key TEXT NOT NULL, digest TEXT NOT NULL,
    revisions BYTEA NOT NULL,
    PRIMARY KEY (namespace_key,agent_id,operation_key)
);

DO $$
DECLARE t TEXT;
BEGIN
  FOREACH t IN ARRAY ARRAY['work_nodes','work_sources','work_refs','work_dependencies','work_receipts'] LOOP
    EXECUTE format('ALTER TABLE astral_host.%I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE astral_host.%I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY workspace ON astral_host.%I
        USING (namespace_key=astral_host.scope()) WITH CHECK (namespace_key=astral_host.scope())', t);
  END LOOP;
END $$;
UPDATE astral_host.format SET version=2;
`

const postgresSchemaV3 = `
CREATE TABLE astral_host.work_members (
    namespace_key BYTEA NOT NULL DEFAULT astral_host.scope() REFERENCES astral_host.workspaces ON DELETE CASCADE,
    agent_id TEXT NOT NULL, id TEXT NOT NULL, revision BIGINT NOT NULL,
    member_id TEXT NOT NULL, position INTEGER NOT NULL,
    PRIMARY KEY (namespace_key,agent_id,member_id,revision)
);
CREATE INDEX work_members_of ON astral_host.work_members(namespace_key,agent_id,id,revision);
ALTER TABLE astral_host.work_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE astral_host.work_members FORCE ROW LEVEL SECURITY;
CREATE POLICY workspace ON astral_host.work_members
    USING (namespace_key=astral_host.scope()) WITH CHECK (namespace_key=astral_host.scope());
CREATE INDEX work_removed ON astral_host.work_nodes(namespace_key,agent_id,id)
    WHERE superseded=0 AND (deleted<>0 OR archived<>0);
UPDATE astral_host.format SET version=3;
`
