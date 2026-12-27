package persistence

import "strings"

// Only the fixed, generated schema identifier is interpolated. Values always
// use native PostgreSQL bind parameters, even inside recursive queries.
func postgresQueries(schema string) *queries {
	q := func(query string) string { return strings.ReplaceAll(query, "@", schema) }
	return &queries{
		get:            q("SELECT data FROM @.documents WHERE kind=$1 AND id=$2"),
		version:        q("SELECT data FROM @.versions WHERE kind=$1 AND id=$2 AND revision=$3"),
		list:           q("SELECT id,revision,data FROM @.documents WHERE kind=$1 ORDER BY id"),
		retained:       q("SELECT id,revision,data FROM @.documents WHERE kind=$1 UNION SELECT id,revision,data FROM @.versions WHERE kind=$2"),
		insertDocument: q("INSERT INTO @.documents(kind,id,revision,data) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING"),
		updateDocument: q("UPDATE @.documents SET revision=$1,data=$2 WHERE kind=$3 AND id=$4 AND revision=$5"),
		insertVersion:  q("INSERT INTO @.versions(kind,id,revision,data) VALUES($1,$2,$3,$4)"),
		deleteDocument: q("DELETE FROM @.documents WHERE kind=$1 AND id=$2 AND revision=$3"),
		deleteVersions: q("DELETE FROM @.versions WHERE kind=$1 AND id=$2"),
		secret:         q("SELECT value FROM @.secrets WHERE id=$1"),
		putSecret:      q("INSERT INTO @.secrets(id,value) VALUES($1,$2)"),
		deleteSecret:   q("DELETE FROM @.secrets WHERE id=$1"),
		rotateSecret:   q("UPDATE @.secrets SET value=$1 WHERE id=$2"),
		archive:        q("INSERT INTO @.observations(id,connection_id,conversation_id,external_id,payload) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING"),
		searchObservations: q(`SELECT sequence,payload FROM @.observations
			WHERE conversation_id=$1 AND sequence>$2 AND COALESCE(@.fields(payload)->>'kind','')<>$3
			AND ($4='' OR strpos(lower(@.fields(payload)->>'text'), lower($5))>0)
			ORDER BY sequence LIMIT $6`),
		saveDelivery: q(`INSERT INTO @.deliveries(event_id,session_id,state,error) VALUES($1,$2,$3,$4)
			ON CONFLICT(event_id) DO UPDATE SET state=excluded.state,error=excluded.error WHERE deliveries.session_id=excluded.session_id`),
		delivery:            q("SELECT event_id,session_id,state,error FROM @.deliveries WHERE event_id=$1"),
		intentClaim:         q("INSERT INTO @.outbox_keys(intent_key,outbox_id) VALUES($1,$2) ON CONFLICT DO NOTHING"),
		intent:              q("SELECT outbox_id FROM @.outbox_keys WHERE intent_key=$1"),
		observationHead:     q("SELECT COALESCE(MAX(sequence),0) FROM @.observations WHERE conversation_id=$1"),
		observationSequence: q("SELECT sequence FROM @.observations WHERE id=$1"),
		message: q(`SELECT payload FROM @.observations WHERE conversation_id=$1 AND @.fields(payload)->>'message_id'=$2
			AND @.fields(payload)->>'kind' IN ('message.created','message.edited','message.deleted') ORDER BY sequence DESC LIMIT 1`),
		attachment: q(`WITH own AS MATERIALIZED (
			SELECT o.sequence,a.value FROM @.observations o, jsonb_array_elements(@.fields(o.payload)->'attachments') a
			WHERE o.conversation_id=$1 AND @.fields(o.payload)->>'message_id'=$2 AND a.value->>'ref'=$3
			ORDER BY o.sequence DESC LIMIT 1
		), reply AS (
			SELECT a.value FROM @.observations o, jsonb_array_elements(@.fields(o.payload)->'reply_attachments') a
			WHERE o.conversation_id=$4 AND o.sequence>COALESCE((SELECT sequence FROM own),0)
			AND @.fields(o.payload)->>'reply_id'=$5 AND a.value->>'ref'=$6
			ORDER BY o.sequence DESC LIMIT 1
		)
		SELECT @.fragment(value) FROM reply UNION ALL SELECT @.fragment(value) FROM own LIMIT 1`),
		observation:     q("SELECT payload FROM @.observations WHERE id=$1 AND COALESCE(@.fields(payload)->>'kind','')<>$2"),
		namespace:       q("SELECT kind,id,revision,data FROM @.documents WHERE kind>=$1 AND kind<$2 ORDER BY kind,id"),
		currentRevision: q("SELECT revision FROM @.documents WHERE kind=$1 AND id=$2"),
		saveMaintenance: q(`INSERT INTO @.operations(id,kind,state,data) VALUES($1,$2,$3,$4)
			ON CONFLICT(id) DO UPDATE SET state=excluded.state,data=excluded.data
			WHERE operations.kind=excluded.kind AND (operations.state,operations.data) IS DISTINCT FROM (excluded.state,excluded.data)`),
		maintenance:            q("SELECT data FROM @.operations WHERE kind=$1 AND id=$2"),
		pendingMaintenance:     q("SELECT data FROM @.operations WHERE id>=$1 AND id<$2 AND kind=$3 AND state<>'complete'"),
		deleteMaintenance:      q("DELETE FROM @.operations WHERE kind=$1 AND id=$2"),
		purgeSessionOperations: q("DELETE FROM @.operations WHERE id>=$1 AND id<$2 AND kind=$3 AND @.fields(data)->>'session_id'=$4"),
		activityByParent:       q("SELECT data FROM @.versions WHERE kind=$1 AND id=$2"),
		activityBefore:         " AND revision<$3 ORDER BY revision DESC LIMIT $4",
		activityDescending:     " ORDER BY revision DESC LIMIT $3",
		activityAfter:          " AND revision>$3 ORDER BY revision ASC LIMIT $4",
		activityHeads: q(`WITH latest AS (
			SELECT MAX(revision) AS revision FROM @.versions WHERE kind=$1 AND id=$2
			GROUP BY @.fields(data)#>>'{activity,child_session_id}'
		)
		SELECT v.revision, v.data FROM latest JOIN @.versions v ON v.kind=$3 AND v.id=$4 AND v.revision=latest.revision
		ORDER BY v.revision`),
		directSubagentIDs: q(`SELECT id FROM @.documents WHERE kind='sessions'
			AND @.fields(data)->>'subagent_parent_id'=$1 AND @.fields(data)->>'agent_id'=$2
			AND (@.fields(data)->>'archived') IS DISTINCT FROM 'true' AND @.fields(data)->>'deletion' IS NULL`),
		addAuxiliaryUsage: q(`INSERT INTO @.auxiliary_usage AS u(slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens)
			SELECT $1::bigint,$2,$3,$4,$5,$6,$7,$8::bigint,$9::bigint,$10::bigint,$11::bigint,$12::bigint,$13::bigint
			WHERE $3='' OR EXISTS (SELECT 1 FROM @.documents WHERE kind='sessions' AND id=$3
				AND @.fields(data)->>'agent_id'=$2 AND @.fields(data)->>'deletion' IS NULL)
			ON CONFLICT (session_id,slot,profile_id,provider_id,model_id,purpose) DO UPDATE SET
				requests=u.requests+excluded.requests,reported_requests=u.reported_requests+excluded.reported_requests,
				input_tokens=u.input_tokens+excluded.input_tokens,output_tokens=u.output_tokens+excluded.output_tokens,
				cached_input_tokens=u.cached_input_tokens+excluded.cached_input_tokens,
				cache_known_input_tokens=u.cache_known_input_tokens+excluded.cache_known_input_tokens`),
		scanAuxiliaryUsage: q(`SELECT slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens
			FROM @.auxiliary_usage WHERE slot>=$1 AND slot<$2`),
		agentSessions: q("SELECT data FROM @.documents WHERE kind='sessions' AND @.fields(data)->>'agent_id'=$1 ORDER BY id"),
		sessionAncestors: q(`WITH RECURSIVE related(id,data) AS (
			SELECT id,data FROM @.documents WHERE kind='sessions' AND id IN (SELECT jsonb_array_elements_text($1::jsonb))
			UNION
			SELECT p.id,p.data FROM related r JOIN @.documents p
			ON p.kind='sessions' AND p.id=@.fields(r.data)->>'subagent_parent_id'
		) SELECT data FROM related ORDER BY id`),
		botSessions: q(`SELECT id, revision, data FROM @.documents WHERE kind='sessions' AND @.fields(data)->>'agent_id'=$1
			AND COALESCE(@.fields(data)->>'subagent_parent_id','')=$2
			AND ($3<>'' OR (@.fields(data)->>'private') IS DISTINCT FROM 'true')
			AND @.fields(data)->>'deletion' IS NULL ORDER BY id`),
		subtreeIDs: q(`WITH RECURSIVE bot_children(id, parent) AS MATERIALIZED (
			SELECT id, @.fields(data)->>'subagent_parent_id' FROM @.documents
			WHERE kind='sessions' AND @.fields(data)->>'agent_id'=$1 AND @.fields(data)->>'deletion' IS NULL
			AND (@.fields(data)->>'archived') IS DISTINCT FROM 'true'
		), subtree(id, depth) AS (
			SELECT $2::text COLLATE "C", 0
			UNION ALL
			SELECT child.id, parent.depth+1 FROM subtree parent JOIN bot_children child ON child.parent=parent.id
		)
		SELECT id FROM subtree WHERE depth>0 ORDER BY depth,id`),
		visibleSessions: q(`SELECT id, @.fields(data)->>'cwd', COALESCE(@.fields(data)->>'title','')
			FROM @.documents WHERE kind='sessions' AND id>$1 AND @.fields(data)->>'agent_id'=$2
			AND COALESCE(@.fields(data)->>'subagent_parent_id','')=''
			AND (@.fields(data)->>'archived') IS DISTINCT FROM 'true' AND (@.fields(data)->>'private') IS DISTINCT FROM 'true'
			AND @.fields(data)->>'deletion' IS NULL AND @.fields(data)->>'cwd'<>''
			AND ($3='' OR @.fields(data)->>'cwd'=$4)
			ORDER BY id LIMIT $5`),
		processSummaries: q(`SELECT COALESCE(doc->>'execution_id',''),(doc->>'exit_code')::integer,COALESCE(@.fragment(doc->'error'),'""'),
			COALESCE(jsonb_typeof(doc->'output')='string' AND doc->>'output'<>'',false),
			COALESCE((doc->>'truncated')::boolean,false)
			FROM @.documents CROSS JOIN LATERAL (SELECT @.fields(data) AS doc OFFSET 0) projection
			WHERE kind='process_outputs' AND @.fields(data)->>'session_id'=$1 ORDER BY id`),
		sessionProcesses: q(`SELECT kind,id,revision FROM @.documents WHERE kind IN ('process_outputs','process_handles') AND @.fields(data)->>'session_id'=$1`),
		scheduleDeadlines: q(`SELECT id, CASE WHEN needs_review THEN NULL ELSE next_run_at END
			FROM (
				SELECT id,
					doc->>'pending_delivery' IS NOT NULL OR (doc#>>'{timing,kind}'='cron'
						AND COALESCE(doc->>'calculated_timezone','')<>$1) AS needs_review,
					CASE WHEN (doc->>'enabled')::boolean THEN doc->>'next_run_at' END AS next_run_at
				FROM (SELECT id,@.fields(data) AS doc FROM @.documents WHERE kind='schedules') schedules
			) deadlines
			WHERE needs_review OR next_run_at IS NOT NULL ORDER BY id`),
		conversationBinding: q(`SELECT data FROM @.documents WHERE kind='bindings'
			AND COALESCE(@.fields(data)->>'conversation_id','')=$1
			AND @.fields(data)->>'enabled'='true' ORDER BY id LIMIT 1`),
		outboxWork:  q("SELECT id,revision,data FROM @.documents WHERE kind='outbox' AND (@.fields(data)->>'status') IS DISTINCT FROM 'accepted' ORDER BY id"),
		outboxGroup: q("SELECT id,revision,data FROM @.documents WHERE kind='outbox' AND COALESCE(@.fields(data)->>'group_id','')=$1 ORDER BY id"),
		messageConversation: q(`SELECT c.data FROM @.documents c
			WHERE c.kind='conversations' AND @.fields(c.data)->>'connection_id'=$1
			AND ($2='' OR @.fields(c.data)->>'external_id'=$3)
			AND EXISTS (SELECT 1 FROM @.observations o WHERE o.conversation_id=c.id
				AND o.connection_id=$4 AND @.fields(o.payload)->>'message_id'=$5
				AND @.fields(o.payload)->>'kind' IN ('message.created','message.edited','message.deleted'))
			ORDER BY c.id LIMIT 2`),
		messageParts: q(`SELECT o.payload FROM @.observations o
			WHERE o.conversation_id=$1 AND @.fields(o.payload)->>'reply_id'=$2
			AND @.fields(o.payload)->>'kind' IN ('message.created','message.edited')
			AND jsonb_array_length(@.fields(o.payload)->'reply_parts')>0
			AND NOT EXISTS (SELECT 1 FROM @.observations newer WHERE newer.conversation_id=o.conversation_id
				AND newer.sequence>o.sequence AND @.fields(newer.payload)->>'message_id'=@.fields(o.payload)->>'message_id'
				AND @.fields(newer.payload)->>'kind' IN ('message.created','message.edited','message.deleted'))
			ORDER BY o.sequence DESC LIMIT 1`),
		isDirectObservation: q(`SELECT EXISTS(SELECT 1 FROM @.observations WHERE id=$1 AND conversation_id=$2
			AND (@.fields(payload)->>'self') IS DISTINCT FROM 'true' AND @.fields(payload)->>'trigger' IN ('private','mention','reply','poke'))`),
		recentInbound: q(`SELECT @.fields(payload)->>'message_id' FROM @.observations
			WHERE conversation_id=$1 AND sequence>(SELECT GREATEST(0,COALESCE(MAX(sequence),0)-500) FROM @.observations WHERE conversation_id=$2)
			AND @.fields(payload)->>'kind'='message.created' AND (@.fields(payload)->>'self') IS DISTINCT FROM 'true'
			AND @.fields(payload)->>'message_id'<>'' ORDER BY sequence DESC LIMIT 1`),
		conversationSizes: q(`SELECT conversation_id, SUM(octet_length(payload)) FROM @.observations
			WHERE COALESCE(@.fields(payload)->>'kind','')<>$1 GROUP BY conversation_id`),
		archiveInfo: q(`SELECT COUNT(*),COALESCE(SUM(octet_length(payload)),0),COALESCE(MIN(@.fields(payload)->>'received_at'),''),
			COALESCE(MAX(@.fields(payload)->>'received_at'),'') FROM @.observations WHERE conversation_id=$1 AND COALESCE(@.fields(payload)->>'kind','')<>$2`),
		pruneObservations: q(`SELECT sequence,id,connection_id,conversation_id,external_id FROM @.observations
			WHERE conversation_id=$1 AND sequence>$2 AND sequence<=$3 AND COALESCE(@.fields(payload)->>'kind','')<>$4`),
		pruneBefore:  q(" AND COALESCE(@.fields(payload)->>'received_at',@.fields(payload)->>'sent_at')::timestamptz < $5::timestamptz"),
		prunePayload: q("UPDATE @.observations SET payload=$1 WHERE sequence=$2 AND conversation_id=$3"),
		pruneWakeReceipts: q(`DELETE FROM @.operations WHERE id IN (
			SELECT id FROM @.operations WHERE id>='wake_receipt:' AND id<'wake_receipt;' AND kind='wake_receipt'
			AND (@.fields(data)->>'expires_at')::bigint<=$1 ORDER BY id LIMIT $2)`),
		purgeWakeStatus: q(`DELETE FROM @.operations WHERE id>='wake_status:' AND id<'wake_status;' AND kind='wake_status'
			AND @.fields(data)->>'endpoint_id' IN (
				SELECT id FROM @.documents WHERE kind='wake_endpoints' AND @.fields(data)->>'computer_id'=$1
				UNION SELECT id FROM @.versions WHERE kind='wake_endpoints' AND @.fields(data)->>'computer_id'=$2)`),
		purgeSessionUsage:         q("DELETE FROM @.auxiliary_usage WHERE session_id=$1"),
		purgeSessionDeliveries:    q("DELETE FROM @.deliveries WHERE session_id=$1"),
		purgeAgentUsage:           q("DELETE FROM @.auxiliary_usage WHERE agent_id=$1"),
		purgeConnectionDeliveries: q("DELETE FROM @.deliveries WHERE event_id IN (SELECT id FROM @.observations WHERE connection_id=$1)"),
		purgeObservations:         q("DELETE FROM @.observations WHERE connection_id=$1"),
		purgeOutboxKeys:           q("DELETE FROM @.outbox_keys WHERE outbox_id IN (SELECT jsonb_array_elements_text($1::jsonb))"),
		purgeAgentOperations:      q("DELETE FROM @.operations WHERE @.fields(data)->>'agent_id'=$1"),
		weixinWire:                q("SELECT data FROM @.documents WHERE kind='weixin_wire' AND id=$1 UNION SELECT data FROM @.versions WHERE kind='weixin_wire' AND id=$2"),
		weixinReferences: q(`SELECT count(*) FROM (SELECT data FROM @.documents UNION ALL SELECT data FROM @.versions) docs
			WHERE @.fields(data)->>'credential_id'=$1 OR @.fields(data)->>'headers_credential_id'=$2`),
		agentOwnership: q(`WITH records AS (
			SELECT kind,id,@.fields(data) AS doc FROM @.documents
			UNION ALL SELECT kind,id,@.fields(data) FROM @.versions
		)
		SELECT kind,id,COALESCE(doc->>'agent_id',''),COALESCE(doc->>'connection_id',''),
			COALESCE(doc->>'conversation_id',''),COALESCE(doc->>'binding_id',''),
			COALESCE((SELECT jsonb_agg(value)::text FROM jsonb_each(doc)
				WHERE jsonb_typeof(value)='string' AND (key='credential_id' OR right(key,14)='_credential_id')), '[]')
		FROM records`),
		purgeRecords:      [2]string{q("DELETE FROM @.documents WHERE kind=$1 AND id=$2"), q("DELETE FROM @.versions WHERE kind=$1 AND id=$2")},
		purgeSessionWake:  [2]string{q("DELETE FROM @.documents WHERE kind='wake_endpoints' AND @.fields(data)->>'session_id'=$1"), q("DELETE FROM @.versions WHERE kind='wake_endpoints' AND @.fields(data)->>'session_id'=$1")},
		purgeComputerWake: [2]string{q("DELETE FROM @.documents WHERE kind='wake_endpoints' AND @.fields(data)->>'computer_id'=$1"), q("DELETE FROM @.versions WHERE kind='wake_endpoints' AND @.fields(data)->>'computer_id'=$1")},
	}
}
