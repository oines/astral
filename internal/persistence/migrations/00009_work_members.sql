-- +goose Up
-- Organization has its own reverse index. Membership never confers
-- access and is intentionally absent from work_refs and its closure.
CREATE TABLE work_members (
    agent_id TEXT NOT NULL, id TEXT NOT NULL, revision INTEGER NOT NULL,
    member_id TEXT NOT NULL, position INTEGER NOT NULL,
    PRIMARY KEY (agent_id,member_id,revision)
) WITHOUT ROWID;
CREATE INDEX work_members_of ON work_members(agent_id,id,revision);
-- Recover roots whose last parent was deleted or archived by Host 8.
CREATE INDEX work_removed ON work_nodes(agent_id,id)
    WHERE superseded=0 AND (deleted<>0 OR archived<>0);
