package persistence

var sqliteQueries = queries{
	get:     `SELECT data FROM documents WHERE kind=? AND id=?`,
	version: `SELECT data FROM versions WHERE kind=? AND id=? AND revision=?`,
	list:    `SELECT id,revision,data FROM documents WHERE kind=? ORDER BY id`,
	deleting: `SELECT id,revision,data FROM documents WHERE kind=? AND
		((kind='agents' AND json_extract(data,'$.deletion')=1) OR
		(kind='sessions' AND json_extract(data,'$.deletion') IS NOT NULL)) ORDER BY id`,
	retained:           `SELECT id,revision,data FROM documents WHERE kind=? UNION SELECT id,revision,data FROM versions WHERE kind=?`,
	insertDocument:     `INSERT OR IGNORE INTO documents(kind,id,revision,data) VALUES(?,?,?,?)`,
	updateDocument:     `UPDATE documents SET revision=?,data=? WHERE kind=? AND id=? AND revision=?`,
	insertVersion:      `INSERT INTO versions(kind,id,revision,data) VALUES(?,?,?,?)`,
	deleteDocument:     `DELETE FROM documents WHERE kind=? AND id=? AND revision=?`,
	deleteVersions:     `DELETE FROM versions WHERE kind=? AND id=?`,
	secret:             `SELECT value FROM secrets WHERE id=?`,
	putSecret:          `INSERT INTO secrets(id,value) VALUES(?,?)`,
	deleteSecret:       `DELETE FROM secrets WHERE id=?`,
	rotateSecret:       `UPDATE secrets SET value=? WHERE id=?`,
	archive:            `INSERT OR IGNORE INTO observations(id,connection_id,conversation_id,external_id,payload) VALUES(?,?,?,?,?)`,
	searchObservations: `SELECT sequence,payload FROM observations WHERE conversation_id=? AND sequence>? AND COALESCE(json_extract(payload,'$.kind'),'')<>? AND (?='' OR instr(lower(json_extract(payload,'$.text')),lower(?))>0) ORDER BY sequence LIMIT ?`,
	saveDelivery: `INSERT INTO deliveries(event_id,session_id,state,error) VALUES(?,?,?,?)
ON CONFLICT(event_id) DO UPDATE SET state=excluded.state,error=excluded.error WHERE deliveries.session_id=excluded.session_id`,
	delivery:            `SELECT event_id,session_id,state,error FROM deliveries WHERE event_id=?`,
	intentClaim:         `INSERT OR IGNORE INTO outbox_keys(intent_key,outbox_id) VALUES(?,?)`,
	intent:              `SELECT outbox_id FROM outbox_keys WHERE intent_key=?`,
	observationHead:     `SELECT COALESCE(MAX(sequence),0) FROM observations WHERE conversation_id=?`,
	observationSequence: `SELECT sequence FROM observations WHERE id=?`,
	message:             `SELECT payload FROM observations WHERE conversation_id=? AND json_extract(payload,'$.message_id')=? AND json_extract(payload,'$.kind') IN ('message.created','message.edited','message.deleted') ORDER BY sequence DESC LIMIT 1`,
	attachment: `WITH own AS MATERIALIZED (
	SELECT o.sequence,a.value FROM observations o,json_each(o.payload,'$.attachments') a
	WHERE o.conversation_id=? AND json_extract(o.payload,'$.message_id')=? AND json_extract(a.value,'$.ref')=?
	ORDER BY o.sequence DESC LIMIT 1
), reply AS (
	SELECT a.value FROM observations o,json_each(o.payload,'$.reply_attachments') a
	WHERE o.conversation_id=? AND o.sequence>coalesce((SELECT sequence FROM own),0)
	AND json_extract(o.payload,'$.reply_id')=? AND json_extract(a.value,'$.ref')=?
	ORDER BY o.sequence DESC LIMIT 1
)
SELECT value FROM reply UNION ALL SELECT value FROM own LIMIT 1`,
	observation: `SELECT payload FROM observations WHERE id=? AND COALESCE(json_extract(payload,'$.kind'),'')<>?`,
	namespace: `SELECT kind, id, revision, data FROM documents
		WHERE kind >= ? AND kind < ? ORDER BY kind, id`,
	currentRevision:    `SELECT revision FROM documents WHERE kind=? AND id=?`,
	saveMaintenance:    `INSERT INTO operations(id,kind,state,data) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state,data=excluded.data WHERE operations.kind=excluded.kind AND (operations.state IS NOT excluded.state OR operations.data IS NOT excluded.data)`,
	maintenance:        `SELECT data FROM operations WHERE kind=? AND id=?`,
	pendingMaintenance: `SELECT data FROM operations WHERE id>=? AND id<? AND kind=? AND state<>'complete'`,
	deleteMaintenance:  `DELETE FROM operations WHERE kind=? AND id=?`,
	purgeSessionOperations: `DELETE FROM operations WHERE id>=? AND id<? AND kind=?
			AND json_extract(data,'$.session_id')=?`,
	activityByParent:   `SELECT data FROM versions WHERE kind=? AND id=?`,
	activityBefore:     ` AND revision<? ORDER BY revision DESC LIMIT ?`,
	activityDescending: ` ORDER BY revision DESC LIMIT ?`,
	activityAfter:      ` AND revision>? ORDER BY revision ASC LIMIT ?`,
	activityHeads: `
WITH latest AS (
	SELECT MAX(revision) AS revision
	FROM versions
	WHERE kind = ? AND id = ?
	GROUP BY json_extract(data, '$.activity.child_session_id')
)
SELECT v.revision, v.data FROM latest
JOIN versions v ON v.kind = ? AND v.id = ? AND v.revision = latest.revision
ORDER BY v.revision`,
	directSubagentIDs: `
SELECT id FROM documents
WHERE kind = 'sessions'
  AND json_extract(data, '$.subagent_parent_id') = ?
  AND json_extract(data, '$.agent_id') = ?
  AND COALESCE(json_extract(data, '$.archived'), 0) = 0
  AND json_extract(data, '$.deletion') IS NULL`,
	addAuxiliaryUsage: `
		INSERT INTO auxiliary_usage(slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens)
		SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13
		WHERE ?3='' OR EXISTS (
			SELECT 1 FROM documents WHERE kind='sessions' AND id=?3
			AND json_extract(data,'$.agent_id')=?2 AND json_extract(data,'$.deletion') IS NULL
		)
		ON CONFLICT DO UPDATE SET
			requests=requests+excluded.requests,
			reported_requests=reported_requests+excluded.reported_requests,
			input_tokens=input_tokens+excluded.input_tokens,
			output_tokens=output_tokens+excluded.output_tokens,
			cached_input_tokens=cached_input_tokens+excluded.cached_input_tokens,
			cache_known_input_tokens=cache_known_input_tokens+excluded.cache_known_input_tokens`,
	scanAuxiliaryUsage: `
		SELECT slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens
		FROM auxiliary_usage WHERE slot>=? AND slot<?`,
	agentSessions: `SELECT data FROM documents WHERE kind='sessions' AND json_extract(data,'$.agent_id')=? ORDER BY id`,
	sessionAncestors: `WITH RECURSIVE related(id,data) AS (
			SELECT id,data FROM documents WHERE kind='sessions' AND id IN (SELECT value FROM json_each(?))
			UNION
			SELECT p.id,p.data FROM related r JOIN documents p
			ON p.kind='sessions' AND p.id=json_extract(r.data,'$.subagent_parent_id')
		) SELECT data FROM related ORDER BY id`,
	botSessions: `
SELECT id, revision, data FROM documents
WHERE kind = 'sessions' AND json_extract(data, '$.agent_id') = ?
  AND COALESCE(json_extract(data, '$.subagent_parent_id'), '') = ?
  AND (? <> '' OR COALESCE(json_extract(data, '$.private'), 0) = 0)
  AND json_extract(data, '$.deletion') IS NULL
ORDER BY id`,
	subtreeIDs: `
WITH RECURSIVE bot_children(id, parent) AS MATERIALIZED (
  SELECT id, json_extract(data, '$.subagent_parent_id') FROM documents
  WHERE kind = 'sessions' AND json_extract(data, '$.agent_id') = ?1
    AND json_extract(data, '$.subagent_parent_id') IS NOT NULL AND json_extract(data, '$.deletion') IS NULL
    AND (?3 OR COALESCE(json_extract(data, '$.archived'), 0) = 0)
), subtree(id, depth) AS (
  SELECT ?2, 0
  UNION ALL
  SELECT child.id, parent.depth + 1 FROM subtree parent JOIN bot_children child ON child.parent = parent.id
)
SELECT id FROM subtree WHERE depth > 0 ORDER BY depth, id`,
	visibleSessions: `
SELECT id, json_extract(data, '$.cwd'), COALESCE(json_extract(data, '$.title'), '')
FROM documents
WHERE kind = 'sessions' AND id > ? AND json_extract(data, '$.agent_id') = ?
  AND COALESCE(json_extract(data, '$.subagent_parent_id'), '') = ''
  AND COALESCE(json_extract(data, '$.archived'), 0) = 0
  AND COALESCE(json_extract(data, '$.private'), 0) = 0
  AND json_extract(data, '$.deletion') IS NULL
  AND json_extract(data, '$.cwd') <> ''
  AND (? = '' OR json_extract(data, '$.cwd') = ?)
ORDER BY id
LIMIT ?`,
	processSummaries: `SELECT coalesce(json_extract(data,'$.execution_id'),''),
		json_extract(data,'$.exit_code'),coalesce(data -> '$.error','""'),
		coalesce(json_type(data,'$.output')='text' AND (data -> '$.output')<>'""',0),
		coalesce(json_extract(data,'$.truncated'),0)
		FROM documents WHERE kind='process_outputs' AND json_extract(data,'$.session_id')=? ORDER BY id`,
	sessionProcesses: `SELECT kind,id,revision FROM documents
		WHERE kind IN ('process_outputs','process_handles') AND json_extract(data,'$.session_id')=?`,
	scheduleDeadlines: `
		SELECT id, CASE WHEN needs_review THEN NULL ELSE next_run_at END
		FROM (
			SELECT id,
				COALESCE(json_type(data, '$.pending_delivery'), 'null') <> 'null'
					OR (json_extract(data, '$.timing.kind') = 'cron'
						AND COALESCE(json_extract(data, '$.calculated_timezone'), '') <> ?) AS needs_review,
				CASE WHEN json_extract(data, '$.enabled') THEN json_extract(data, '$.next_run_at') END AS next_run_at
			FROM documents WHERE kind = 'schedules'
		)
		WHERE needs_review OR next_run_at IS NOT NULL ORDER BY id`,
	conversationBinding: `SELECT data FROM documents WHERE kind='bindings'
		AND COALESCE(json_extract(data,'$.conversation_id'),'') = ?
		AND json_extract(data,'$.enabled') = 1 ORDER BY id LIMIT 1`,
	outboxWork: `SELECT id,revision,data FROM documents WHERE kind='outbox' AND json_extract(data,'$.status') IS NOT 'accepted' ORDER BY id`,
	outboxGroup: `SELECT id,revision,data FROM documents
		WHERE kind='outbox' AND COALESCE(json_extract(data,'$.group_id'), '') = ? ORDER BY id`,
	messageConversation: `SELECT c.data FROM documents c
WHERE c.kind='conversations' AND json_extract(c.data,'$.connection_id')=?
AND (?='' OR json_extract(c.data,'$.external_id')=?)
AND EXISTS (SELECT 1 FROM observations o WHERE o.conversation_id=c.id
AND o.connection_id=? AND json_extract(o.payload,'$.message_id')=?
AND json_extract(o.payload,'$.kind') IN ('message.created','message.edited','message.deleted'))
ORDER BY c.id LIMIT 2`,
	messageParts: `SELECT o.payload FROM observations o
WHERE o.conversation_id=? AND json_extract(o.payload,'$.reply_id')=?
AND json_extract(o.payload,'$.kind') IN ('message.created','message.edited')
AND json_type(o.payload,'$.reply_parts')='array' AND json_array_length(o.payload,'$.reply_parts')>0
AND NOT EXISTS (SELECT 1 FROM observations newer WHERE newer.conversation_id=o.conversation_id AND newer.sequence>o.sequence
AND json_extract(newer.payload,'$.message_id')=json_extract(o.payload,'$.message_id')
AND json_extract(newer.payload,'$.kind') IN ('message.created','message.edited','message.deleted'))
ORDER BY o.sequence DESC LIMIT 1`,
	isDirectObservation: `SELECT EXISTS(SELECT 1 FROM observations WHERE id=? AND conversation_id=? AND COALESCE(json_extract(payload,'$.self'),0)=0 AND json_extract(payload,'$.trigger') IN ('private','mention','reply','poke'))`,
	recentInbound: `SELECT json_extract(payload,'$.message_id')
		FROM observations
		WHERE conversation_id = ? AND sequence > (
			SELECT MAX(0, COALESCE(MAX(sequence),0)-500) FROM observations WHERE conversation_id = ?
		)
		AND json_extract(payload,'$.kind') = 'message.created'
		AND COALESCE(json_extract(payload,'$.self'),0) = 0
		AND json_extract(payload,'$.message_id') <> ''
		ORDER BY sequence DESC LIMIT 1`,
	conversationSizes: `SELECT conversation_id,COALESCE(SUM(length(payload)),0) FROM observations WHERE COALESCE(json_extract(payload,'$.kind'),'')<>? GROUP BY conversation_id`,
	archiveInfo:       `SELECT COUNT(*),COALESCE(SUM(length(payload)),0),COALESCE(MIN(json_extract(payload,'$.received_at')),''),COALESCE(MAX(json_extract(payload,'$.received_at')),'') FROM observations WHERE conversation_id=? AND COALESCE(json_extract(payload,'$.kind'),'')<>?`,
	pruneObservations: `SELECT sequence,id,connection_id,conversation_id,external_id FROM observations WHERE conversation_id=? AND sequence>? AND sequence<=? AND COALESCE(json_extract(payload,'$.kind'),'')<>?`,
	pruneBefore:       ` AND julianday(COALESCE(json_extract(payload,'$.received_at'),json_extract(payload,'$.sent_at'))) < julianday(?)`,
	prunePayload:      `UPDATE observations SET payload=? WHERE sequence=? AND conversation_id=?`,
	pruneWakeReceipts: `DELETE FROM operations WHERE id IN (
			SELECT id FROM operations WHERE id>='wake_receipt:' AND id<'wake_receipt;' AND kind='wake_receipt'
			AND CAST(json_extract(data,'$.expires_at') AS INTEGER)<=? ORDER BY id LIMIT ?)`,
	purgeWakeStatus: `DELETE FROM operations WHERE id>='wake_status:' AND id<'wake_status;' AND kind='wake_status' AND json_extract(data,'$.endpoint_id') IN (
		SELECT id FROM documents WHERE kind='wake_endpoints' AND json_extract(data,'$.computer_id')=?
		UNION SELECT id FROM versions WHERE kind='wake_endpoints' AND json_extract(data,'$.computer_id')=?)`,
	purgeSessionUsage:         `DELETE FROM auxiliary_usage WHERE session_id=?`,
	purgeSessionDeliveries:    `DELETE FROM deliveries WHERE session_id=?`,
	purgeAgentUsage:           `DELETE FROM auxiliary_usage WHERE agent_id=?`,
	purgeConnectionDeliveries: `DELETE FROM deliveries WHERE event_id IN (SELECT id FROM observations WHERE connection_id=?)`,
	purgeObservations:         `DELETE FROM observations WHERE connection_id=?`,
	purgeOutboxKeys:           `DELETE FROM outbox_keys WHERE outbox_id IN (SELECT value FROM json_each(?))`,
	purgeAgentOperations:      `DELETE FROM operations WHERE json_extract(data,'$.agent_id')=?`,
	weixinWire:                `SELECT data FROM documents WHERE kind='weixin_wire' AND id=? UNION SELECT data FROM versions WHERE kind='weixin_wire' AND id=?`,
	weixinReferences:          `SELECT count(*) FROM (SELECT data FROM documents UNION ALL SELECT data FROM versions) WHERE json_extract(data,'$.credential_id')=? OR json_extract(data,'$.headers_credential_id')=?`,
	agentOwnership:            sqliteOwnership + "documents UNION ALL " + sqliteOwnership + "versions",
	purgeRecords:              [2]string{`DELETE FROM documents WHERE kind=? AND id=?`, `DELETE FROM versions WHERE kind=? AND id=?`},
	purgeSessionWake:          [2]string{`DELETE FROM documents WHERE kind='wake_endpoints' AND json_extract(data,'$.session_id')=?`, `DELETE FROM versions WHERE kind='wake_endpoints' AND json_extract(data,'$.session_id')=?`},
	purgeComputerWake:         [2]string{`DELETE FROM documents WHERE kind='wake_endpoints' AND json_extract(data,'$.computer_id')=?`, `DELETE FROM versions WHERE kind='wake_endpoints' AND json_extract(data,'$.computer_id')=?`},
}

const sqliteOwnership = `SELECT kind,id,
		CASE json_type(data,'$.agent_id') WHEN 'text' THEN json_extract(data,'$.agent_id') ELSE '' END,
		CASE json_type(data,'$.connection_id') WHEN 'text' THEN json_extract(data,'$.connection_id') ELSE '' END,
		CASE json_type(data,'$.conversation_id') WHEN 'text' THEN json_extract(data,'$.conversation_id') ELSE '' END,
		CASE json_type(data,'$.binding_id') WHEN 'text' THEN json_extract(data,'$.binding_id') ELSE '' END,
		(SELECT json_group_array(atom) FROM json_each(data)
			WHERE type='text' AND (key='credential_id' OR substr(key,-14)='_credential_id'))
		FROM `
