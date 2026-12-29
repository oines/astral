-- +goose Up
-- A revision is ordered within a Bot. superseded is the exclusive end
-- of a version's lifetime, or zero for the sole current version.
CREATE TABLE work_nodes (
    agent_id TEXT NOT NULL, revision INTEGER NOT NULL, id TEXT NOT NULL,
    superseded INTEGER NOT NULL DEFAULT 0, session_id TEXT NOT NULL,
    created_ns INTEGER NOT NULL, archived INTEGER NOT NULL,
    pinned INTEGER NOT NULL, deleted INTEGER NOT NULL, parent_count INTEGER NOT NULL DEFAULT 0,
    data BLOB NOT NULL,
    PRIMARY KEY (agent_id,revision)
) WITHOUT ROWID;
CREATE UNIQUE INDEX work_current ON work_nodes(agent_id,id) WHERE superseded=0;
CREATE INDEX work_versions ON work_nodes(agent_id,id,revision);
CREATE INDEX work_recent ON work_nodes(agent_id,deleted,revision DESC) WHERE superseded=0;
CREATE INDEX work_overview ON work_nodes(agent_id,pinned DESC,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0;
CREATE INDEX work_roots ON work_nodes(agent_id,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0 AND parent_count=0;
CREATE INDEX work_structural ON work_nodes(agent_id,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0 AND parent_count<>1;
CREATE INDEX work_running ON work_nodes(agent_id,revision DESC) WHERE superseded=0 AND deleted=0 AND archived=0 AND json_extract(data,'$.child_session_id') IS NOT NULL;
CREATE INDEX work_sessions ON work_nodes(agent_id,session_id,revision DESC) WHERE superseded=0;
CREATE INDEX work_child ON work_nodes(agent_id,json_extract(data,'$.child_session_id'),revision DESC)
    WHERE superseded=0 AND json_extract(data,'$.child_session_id') IS NOT NULL;
CREATE INDEX work_execution ON work_nodes(agent_id,json_extract(data,'$.execution_id'))
    WHERE superseded=0 AND json_extract(data,'$.execution_id') IS NOT NULL;

CREATE TABLE work_sources (
    agent_id TEXT NOT NULL, id TEXT NOT NULL, session_id TEXT NOT NULL,
    entry_id TEXT NOT NULL, input_id TEXT NOT NULL, execution_id TEXT NOT NULL,
    work_id TEXT NOT NULL, created_ns INTEGER NOT NULL, data BLOB NOT NULL,
    PRIMARY KEY (agent_id,id)
) WITHOUT ROWID;
CREATE INDEX work_evidence ON work_sources(agent_id,created_ns DESC,id);
CREATE INDEX work_entries ON work_sources(agent_id,session_id,entry_id);
CREATE INDEX work_entry_ids ON work_sources(agent_id,entry_id);
CREATE INDEX work_inputs ON work_sources(agent_id,session_id,input_id);
CREATE INDEX work_calls ON work_sources(agent_id,session_id,execution_id);
CREATE INDEX work_anchors ON work_sources(agent_id,work_id,created_ns DESC,id);

-- Positive revisions are versioned work references. Zero is an explicit
-- source reference. -1 records the source's own origin for access checks.
CREATE TABLE work_refs (
    agent_id TEXT NOT NULL, target_id TEXT NOT NULL, id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    PRIMARY KEY (agent_id,target_id,revision,id)
) WITHOUT ROWID;
CREATE INDEX work_inputs_of ON work_refs(agent_id,id,revision);

-- Visibility follows all retained evidence, even after an edge is edited.
CREATE TABLE work_dependencies (
    agent_id TEXT NOT NULL, id TEXT NOT NULL, session_id TEXT NOT NULL,
    PRIMARY KEY (agent_id,id,session_id)
) WITHOUT ROWID;
CREATE INDEX work_by_origin ON work_dependencies(session_id,agent_id,id);

-- Idempotency receipts contain only a digest and revision numbers, never a
-- second copy of a title, note, or evidence payload that could outlive erasure.
CREATE TABLE work_receipts (
    agent_id TEXT NOT NULL, operation_key TEXT NOT NULL, digest TEXT NOT NULL,
    revisions BLOB NOT NULL,
    PRIMARY KEY (agent_id,operation_key)
) WITHOUT ROWID;
