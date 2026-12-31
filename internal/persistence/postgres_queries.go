package persistence

// All namespaces share one immutable set of parameterized statements.
// The scope is bound by the read batch or by the surrounding transaction.
// Inserts use the matching column default, including in ON CONFLICT paths.
var postgresQueries = queries{
	get:     "SELECT data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2",
	version: "SELECT data FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2 AND revision=$3",
	list:    "SELECT id,revision,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind=$1 ORDER BY id",
	deleting: `SELECT id,revision,data FROM astral_host.documents
		WHERE namespace_key=astral_host.scope() AND kind=$1 AND (
			(kind='agents' AND astral_host.fields(data)->>'deletion'='true')
			OR (kind='sessions' AND astral_host.fields(data)->>'deletion' IS NOT NULL))
		ORDER BY id`,
	retained:       "SELECT id,revision,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind=$1 UNION SELECT id,revision,data FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind=$2",
	insertDocument: "INSERT INTO astral_host.documents(kind,id,revision,data) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",
	updateDocument: "UPDATE astral_host.documents SET revision=$1,data=$2 WHERE namespace_key=astral_host.scope() AND kind=$3 AND id=$4 AND revision=$5",
	insertVersion:  "INSERT INTO astral_host.versions(kind,id,revision,data) VALUES($1,$2,$3,$4)",
	deleteDocument: "DELETE FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2 AND revision=$3",
	deleteVersions: "DELETE FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2",
	secret:         "SELECT value FROM astral_host.secrets WHERE namespace_key=astral_host.scope() AND id=$1",
	putSecret:      "INSERT INTO astral_host.secrets(id,value) VALUES($1,$2)",
	deleteSecret:   "DELETE FROM astral_host.secrets WHERE namespace_key=astral_host.scope() AND id=$1",
	rotateSecret:   "UPDATE astral_host.secrets SET value=$1 WHERE namespace_key=astral_host.scope() AND id=$2",
	// A shared identity would let unrelated tenants consume an IM reply window.
	archive: `WITH next AS (
		UPDATE astral_host.workspaces SET observation_head=observation_head+1
		WHERE namespace_key=astral_host.scope() RETURNING observation_head
	)
	INSERT INTO astral_host.observations(sequence,id,connection_id,conversation_id,external_id,payload)
	SELECT observation_head,$1,$2,$3,$4,$5 FROM next ON CONFLICT DO NOTHING`,
	searchObservations: `SELECT sequence,payload FROM astral_host.observations
			WHERE namespace_key=astral_host.scope() AND conversation_id=$1 AND sequence>$2 AND COALESCE(astral_host.fields(payload)->>'kind','')<>$3
			AND ($4='' OR strpos(lower(astral_host.fields(payload)->>'text'), lower($5))>0)
			ORDER BY sequence LIMIT $6`,
	saveDelivery: `INSERT INTO astral_host.deliveries(event_id,session_id,state,error) VALUES($1,$2,$3,$4)
			ON CONFLICT(namespace_key,event_id) DO UPDATE SET state=excluded.state,error=excluded.error WHERE deliveries.session_id=excluded.session_id`,
	delivery:            "SELECT event_id,session_id,state,error FROM astral_host.deliveries WHERE namespace_key=astral_host.scope() AND event_id=$1",
	intentClaim:         "INSERT INTO astral_host.outbox_keys(intent_key,outbox_id) VALUES($1,$2) ON CONFLICT DO NOTHING",
	intent:              "SELECT outbox_id FROM astral_host.outbox_keys WHERE namespace_key=astral_host.scope() AND intent_key=$1",
	observationHead:     "SELECT COALESCE(MAX(sequence),0) FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND conversation_id=$1",
	observationSequence: "SELECT sequence FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND id=$1",
	message: `SELECT payload FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND conversation_id=$1 AND astral_host.fields(payload)->>'message_id'=$2
			AND astral_host.fields(payload)->>'kind' IN ('message.created','message.edited','message.deleted') ORDER BY sequence DESC LIMIT 1`,
	attachment: `WITH own AS MATERIALIZED (
			SELECT o.sequence,a.value FROM astral_host.observations o, jsonb_array_elements(astral_host.fields(o.payload)->'attachments') a
			WHERE o.namespace_key=astral_host.scope() AND o.conversation_id=$1 AND astral_host.fields(o.payload)->>'message_id'=$2 AND a.value->>'ref'=$3
			ORDER BY o.sequence DESC LIMIT 1
		), reply AS (
			SELECT a.value FROM astral_host.observations o, jsonb_array_elements(astral_host.fields(o.payload)->'reply_attachments') a
			WHERE o.namespace_key=astral_host.scope() AND o.conversation_id=$4 AND o.sequence>COALESCE((SELECT sequence FROM own),0)
			AND astral_host.fields(o.payload)->>'reply_id'=$5 AND a.value->>'ref'=$6
			ORDER BY o.sequence DESC LIMIT 1
		)
		SELECT astral_host.fragment(value) FROM reply UNION ALL SELECT astral_host.fragment(value) FROM own LIMIT 1`,
	observation:     "SELECT payload FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND id=$1 AND COALESCE(astral_host.fields(payload)->>'kind','')<>$2",
	namespace:       "SELECT kind,id,revision,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind>=$1 AND kind<$2 ORDER BY kind,id",
	currentRevision: "SELECT revision FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2",
	saveMaintenance: `INSERT INTO astral_host.operations(id,kind,state,data) VALUES($1,$2,$3,$4)
			ON CONFLICT(namespace_key,id) DO UPDATE SET state=excluded.state,data=excluded.data
			WHERE operations.kind=excluded.kind AND (operations.state,operations.data) IS DISTINCT FROM (excluded.state,excluded.data)`,
	maintenance:            "SELECT data FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2",
	pendingMaintenance:     "SELECT data FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND id>=$1 AND id<$2 AND kind=$3 AND state<>'complete'",
	deleteMaintenance:      "DELETE FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2",
	purgeSessionOperations: "DELETE FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND id>=$1 AND id<$2 AND kind=$3 AND astral_host.fields(data)->>'session_id'=$4",
	activityByParent:       "SELECT data FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2",
	activityBefore:         " AND revision<$3 ORDER BY revision DESC LIMIT $4",
	activityDescending:     " ORDER BY revision DESC LIMIT $3",
	activityAfter:          " AND revision>$3 ORDER BY revision ASC LIMIT $4",
	activityHeads: `WITH latest AS (
			SELECT MAX(revision) AS revision FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2
			GROUP BY astral_host.fields(data)#>>'{activity,child_session_id}'
		)
		SELECT v.revision, v.data FROM latest JOIN astral_host.versions v ON v.namespace_key=astral_host.scope() AND v.kind=$3 AND v.id=$4 AND v.revision=latest.revision
		ORDER BY v.revision`,
	directSubagentIDs: `SELECT id FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions'
			AND astral_host.fields(data)->>'subagent_parent_id'=$1 AND astral_host.fields(data)->>'agent_id'=$2
			AND (astral_host.fields(data)->>'archived') IS DISTINCT FROM 'true' AND astral_host.fields(data)->>'deletion' IS NULL`,
	addAuxiliaryUsage: `INSERT INTO astral_host.auxiliary_usage AS u(slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens)
			SELECT $1::bigint,$2,$3,$4,$5,$6,$7,$8::bigint,$9::bigint,$10::bigint,$11::bigint,$12::bigint,$13::bigint
			WHERE $3='' OR EXISTS (SELECT 1 FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions' AND id=$3
				AND astral_host.fields(data)->>'agent_id'=$2 AND astral_host.fields(data)->>'deletion' IS NULL)
			ON CONFLICT (namespace_key,session_id,slot,profile_id,provider_id,model_id,purpose) DO UPDATE SET
				requests=u.requests+excluded.requests,reported_requests=u.reported_requests+excluded.reported_requests,
				input_tokens=u.input_tokens+excluded.input_tokens,output_tokens=u.output_tokens+excluded.output_tokens,
				cached_input_tokens=u.cached_input_tokens+excluded.cached_input_tokens,
				cache_known_input_tokens=u.cache_known_input_tokens+excluded.cache_known_input_tokens`,
	scanAuxiliaryUsage: `SELECT slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens
			FROM astral_host.auxiliary_usage WHERE namespace_key=astral_host.scope() AND slot>=$1 AND slot<$2`,
	agentSessions: "SELECT data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions' AND astral_host.fields(data)->>'agent_id'=$1 ORDER BY id",
	sessionAncestors: `WITH RECURSIVE related(id,data) AS (
			SELECT id,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions' AND id IN (SELECT jsonb_array_elements_text($1::jsonb))
			UNION
			SELECT p.id,p.data FROM related r JOIN astral_host.documents p
			ON p.namespace_key=astral_host.scope() AND p.kind='sessions' AND p.id=astral_host.fields(r.data)->>'subagent_parent_id'
		) SELECT data FROM related ORDER BY id`,
	botSessions: `SELECT id, revision, data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions' AND astral_host.fields(data)->>'agent_id'=$1
			AND COALESCE(astral_host.fields(data)->>'subagent_parent_id','')=$2
			AND ($3<>'' OR (astral_host.fields(data)->>'private') IS DISTINCT FROM 'true')
			AND astral_host.fields(data)->>'deletion' IS NULL ORDER BY id`,
	subtreeIDs: `WITH RECURSIVE bot_children(id, parent) AS MATERIALIZED (
			SELECT id, astral_host.fields(data)->>'subagent_parent_id' FROM astral_host.documents
			WHERE namespace_key=astral_host.scope() AND kind='sessions' AND astral_host.fields(data)->>'agent_id'=$1 AND astral_host.fields(data)->>'deletion' IS NULL
			AND astral_host.fields(data)->>'subagent_parent_id' IS NOT NULL
			AND ($3::boolean OR (astral_host.fields(data)->>'archived') IS DISTINCT FROM 'true')
		), subtree(id, depth) AS (
			SELECT $2::text COLLATE "C", 0
			UNION ALL
			SELECT child.id, parent.depth+1 FROM subtree parent JOIN bot_children child ON child.parent=parent.id
		)
		SELECT id FROM subtree WHERE depth>0 ORDER BY depth,id`,
	visibleSessions: `SELECT id, astral_host.fields(data)->>'cwd', COALESCE(astral_host.fields(data)->>'title','')
			FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions' AND id>$1 AND astral_host.fields(data)->>'agent_id'=$2
			AND COALESCE(astral_host.fields(data)->>'subagent_parent_id','')=''
			AND (astral_host.fields(data)->>'archived') IS DISTINCT FROM 'true' AND (astral_host.fields(data)->>'private') IS DISTINCT FROM 'true'
			AND astral_host.fields(data)->>'deletion' IS NULL AND astral_host.fields(data)->>'cwd'<>''
			AND ($3='' OR astral_host.fields(data)->>'cwd'=$4)
			ORDER BY id LIMIT $5`,
	processSummaries: `SELECT COALESCE(doc->>'execution_id',''),(doc->>'exit_code')::integer,COALESCE(astral_host.fragment(doc->'error'),'""'),
			COALESCE(jsonb_typeof(doc->'output')='string' AND doc->>'output'<>'',false),
			COALESCE((doc->>'truncated')::boolean,false)
			FROM astral_host.documents CROSS JOIN LATERAL (SELECT astral_host.fields(data) AS doc OFFSET 0) projection
			WHERE namespace_key=astral_host.scope() AND kind='process_outputs' AND astral_host.fields(data)->>'session_id'=$1 ORDER BY id`,
	sessionProcesses: `SELECT kind,id,revision FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind IN ('process_outputs','process_handles') AND astral_host.fields(data)->>'session_id'=$1`,
	scheduleDeadlines: `SELECT id, CASE WHEN needs_review THEN NULL ELSE next_run_at END
			FROM (
				SELECT id,
					doc->>'pending_delivery' IS NOT NULL OR (doc#>>'{timing,kind}'='cron'
						AND COALESCE(doc->>'calculated_timezone','')<>$1) AS needs_review,
					CASE WHEN (doc->>'enabled')::boolean THEN doc->>'next_run_at' END AS next_run_at
				FROM (SELECT id,astral_host.fields(data) AS doc FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='schedules') schedules
			) deadlines
			WHERE needs_review OR next_run_at IS NOT NULL ORDER BY id`,
	conversationBinding: `SELECT data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='bindings'
			AND COALESCE(astral_host.fields(data)->>'conversation_id','')=$1
			AND astral_host.fields(data)->>'enabled'='true' ORDER BY id LIMIT 1`,
	outboxWork:  "SELECT id,revision,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='outbox' AND (astral_host.fields(data)->>'status') IS DISTINCT FROM 'accepted' ORDER BY id",
	outboxGroup: "SELECT id,revision,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='outbox' AND COALESCE(astral_host.fields(data)->>'group_id','')=$1 ORDER BY id",
	messageConversation: `SELECT c.data FROM astral_host.documents c
			WHERE c.namespace_key=astral_host.scope() AND c.kind='conversations' AND astral_host.fields(c.data)->>'connection_id'=$1
			AND ($2='' OR astral_host.fields(c.data)->>'external_id'=$3)
			AND EXISTS (SELECT 1 FROM astral_host.observations o WHERE o.namespace_key=astral_host.scope() AND o.conversation_id=c.id
				AND o.connection_id=$4 AND astral_host.fields(o.payload)->>'message_id'=$5
				AND astral_host.fields(o.payload)->>'kind' IN ('message.created','message.edited','message.deleted'))
			ORDER BY c.id LIMIT 2`,
	messageParts: `SELECT o.payload FROM astral_host.observations o
			WHERE o.namespace_key=astral_host.scope() AND o.conversation_id=$1 AND astral_host.fields(o.payload)->>'reply_id'=$2
			AND astral_host.fields(o.payload)->>'kind' IN ('message.created','message.edited')
			AND jsonb_array_length(astral_host.fields(o.payload)->'reply_parts')>0
			AND NOT EXISTS (SELECT 1 FROM astral_host.observations newer WHERE newer.namespace_key=astral_host.scope() AND newer.conversation_id=o.conversation_id
				AND newer.sequence>o.sequence AND astral_host.fields(newer.payload)->>'message_id'=astral_host.fields(o.payload)->>'message_id'
				AND astral_host.fields(newer.payload)->>'kind' IN ('message.created','message.edited','message.deleted'))
			ORDER BY o.sequence DESC LIMIT 1`,
	isDirectObservation: `SELECT EXISTS(SELECT 1 FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND id=$1 AND conversation_id=$2
			AND (astral_host.fields(payload)->>'self') IS DISTINCT FROM 'true' AND astral_host.fields(payload)->>'trigger' IN ('private','mention','reply','poke'))`,
	recentInbound: `SELECT astral_host.fields(payload)->>'message_id' FROM astral_host.observations
			WHERE namespace_key=astral_host.scope() AND conversation_id=$1 AND sequence>(SELECT GREATEST(0,COALESCE(MAX(sequence),0)-500) FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND conversation_id=$2)
			AND astral_host.fields(payload)->>'kind'='message.created' AND (astral_host.fields(payload)->>'self') IS DISTINCT FROM 'true'
			AND astral_host.fields(payload)->>'message_id'<>'' ORDER BY sequence DESC LIMIT 1`,
	conversationSizes: `SELECT conversation_id, SUM(octet_length(payload)) FROM astral_host.observations
			WHERE namespace_key=astral_host.scope() AND COALESCE(astral_host.fields(payload)->>'kind','')<>$1 GROUP BY conversation_id`,
	archiveInfo: `SELECT COUNT(*),COALESCE(SUM(octet_length(payload)),0),COALESCE(MIN(astral_host.fields(payload)->>'received_at'),''),
			COALESCE(MAX(astral_host.fields(payload)->>'received_at'),'') FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND conversation_id=$1 AND COALESCE(astral_host.fields(payload)->>'kind','')<>$2`,
	pruneObservations: `SELECT sequence,id,connection_id,conversation_id,external_id FROM astral_host.observations
			WHERE namespace_key=astral_host.scope() AND conversation_id=$1 AND sequence>$2 AND sequence<=$3 AND COALESCE(astral_host.fields(payload)->>'kind','')<>$4`,
	pruneBefore:  " AND COALESCE(astral_host.fields(payload)->>'received_at',astral_host.fields(payload)->>'sent_at')::timestamptz < $5::timestamptz",
	prunePayload: "UPDATE astral_host.observations SET payload=$1 WHERE namespace_key=astral_host.scope() AND sequence=$2 AND conversation_id=$3",
	pruneWakeReceipts: `DELETE FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND id IN (
			SELECT id FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND id>='wake_receipt:' AND id<'wake_receipt;' AND kind='wake_receipt'
			AND (astral_host.fields(data)->>'expires_at')::bigint<=$1 ORDER BY id LIMIT $2)`,
	purgeWakeStatus: `DELETE FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND id>='wake_status:' AND id<'wake_status;' AND kind='wake_status'
			AND astral_host.fields(data)->>'endpoint_id' IN (
				SELECT id FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='wake_endpoints' AND astral_host.fields(data)->>'computer_id'=$1
				UNION SELECT id FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind='wake_endpoints' AND astral_host.fields(data)->>'computer_id'=$2)`,
	purgeSessionUsage:         "DELETE FROM astral_host.auxiliary_usage WHERE namespace_key=astral_host.scope() AND session_id=$1",
	purgeSessionDeliveries:    "DELETE FROM astral_host.deliveries WHERE namespace_key=astral_host.scope() AND session_id=$1",
	purgeAgentUsage:           "DELETE FROM astral_host.auxiliary_usage WHERE namespace_key=astral_host.scope() AND agent_id=$1",
	purgeConnectionDeliveries: "DELETE FROM astral_host.deliveries WHERE namespace_key=astral_host.scope() AND event_id IN (SELECT id FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND connection_id=$1)",
	purgeObservations:         "DELETE FROM astral_host.observations WHERE namespace_key=astral_host.scope() AND connection_id=$1",
	purgeOutboxKeys:           "DELETE FROM astral_host.outbox_keys WHERE namespace_key=astral_host.scope() AND outbox_id IN (SELECT jsonb_array_elements_text($1::jsonb))",
	purgeAgentOperations:      "DELETE FROM astral_host.operations WHERE namespace_key=astral_host.scope() AND astral_host.fields(data)->>'agent_id'=$1",
	weixinWire:                "SELECT data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='weixin_wire' AND id=$1 UNION SELECT data FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind='weixin_wire' AND id=$2",
	weixinReferences: `SELECT count(*) FROM (SELECT data FROM astral_host.documents WHERE namespace_key=astral_host.scope() UNION ALL SELECT data FROM astral_host.versions WHERE namespace_key=astral_host.scope()) docs
			WHERE astral_host.fields(data)->>'credential_id'=$1 OR astral_host.fields(data)->>'headers_credential_id'=$2`,
	agentOwnership: `WITH records AS (
			SELECT kind,id,astral_host.fields(data) AS doc FROM astral_host.documents WHERE namespace_key=astral_host.scope()
			UNION ALL SELECT kind,id,astral_host.fields(data) FROM astral_host.versions WHERE namespace_key=astral_host.scope()
		)
		SELECT kind,id,COALESCE(doc->>'agent_id',''),COALESCE(doc->>'connection_id',''),
			COALESCE(doc->>'conversation_id',''),COALESCE(doc->>'binding_id',''),
			COALESCE((SELECT jsonb_agg(value)::text FROM jsonb_each(doc)
				WHERE jsonb_typeof(value)='string' AND (key='credential_id' OR right(key,14)='_credential_id')), '[]')
		FROM records`,
	purgeRecords:      [2]string{"DELETE FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2", "DELETE FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind=$1 AND id=$2"},
	purgeSessionWake:  [2]string{"DELETE FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='wake_endpoints' AND astral_host.fields(data)->>'session_id'=$1", "DELETE FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind='wake_endpoints' AND astral_host.fields(data)->>'session_id'=$1"},
	purgeComputerWake: [2]string{"DELETE FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='wake_endpoints' AND astral_host.fields(data)->>'computer_id'=$1", "DELETE FROM astral_host.versions WHERE namespace_key=astral_host.scope() AND kind='wake_endpoints' AND astral_host.fields(data)->>'computer_id'=$1"},
}
