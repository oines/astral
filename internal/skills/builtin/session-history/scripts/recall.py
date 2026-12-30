#!/usr/bin/env python3
"""Read session history through the Astral Computer API."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from datetime import datetime, timedelta, timezone
import http.client
import json
import math
import os
import re
import sys
import traceback
from urllib.parse import parse_qsl, quote, urlencode, urlsplit, urlunsplit


ERROR_LIMIT = 8 * 1024
_AUTO = object()


class RecallError(Exception):
    pass


def loopback_port(value):
    match = re.fullmatch(r"http://127\.0\.0\.1:([1-9][0-9]{0,4})/?", value)
    if not match or int(match[1]) > 65535:
        raise argparse.ArgumentTypeError("use the current http://127.0.0.1:<port> base URL")
    return int(match[1])


def timeout_seconds(value):
    try:
        seconds = float(value)
    except ValueError:
        seconds = 0.0
    if not math.isfinite(seconds) or seconds <= 0:
        raise argparse.ArgumentTypeError("timeout must be a positive finite number of seconds")
    return seconds


def clean_path(path):
    if not isinstance(path, str) or not path.startswith("/v1/") or any(c in path for c in "\r\n "):
        raise RecallError(f"invalid API path: {path!r}")
    return path


def reference_url(ctx):
    path = ctx.get("history_references_url")
    if not path:
        raise RecallError("use a history read_url or a session_id and ref")
    return path


def make_client(port, token, timeout):
    def api(method, path, body=None):
        method = method.upper()
        path = clean_path(path)
        headers = {"Authorization": "Bearer " + token, "Connection": "close"}
        payload = None
        if body is not None:
            payload = json.dumps(body, ensure_ascii=False).encode("utf-8")
            headers["Content-Type"] = "application/json"
        # Direct HTTPConnection avoids proxies, redirects, and cookies.
        try:
            with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)) as conn:
                conn.request(method, path, body=payload, headers=headers)
                with conn.getresponse() as resp:
                    raw = resp.read()
                    if not 200 <= resp.status < 300:
                        detail = raw[:ERROR_LIMIT].decode("utf-8", errors="replace").strip()
                        raise RecallError(f"HTTP {resp.status} {resp.reason}: {detail}")
                    if not raw:
                        return {}
                    return json.loads(raw.decode("utf-8"))
        except ValueError as err:
            # http.client may include a malformed Authorization header in ValueError.
            raise RecallError("Invalid HTTP request or header.") from None

    cached_ctx = [None]

    def context():
        if cached_ctx[0] is None:
            cached_ctx[0] = api("GET", "/v1/context")
        return cached_ctx[0]

    def current_session():
        return (context().get("session") or {}).get("id", "")

    def sessions(*, limit=20, source=None, computer_id=None, cwd=None,
                 conversation_id=None, archived=None, title=None, cursor=None):
        params = {}
        if cursor:
            params["cursor"] = cursor
            if limit:
                params["limit"] = str(limit)
        else:
            if limit:
                params["limit"] = str(limit)
            for key, val in (("source", source), ("computer_id", computer_id), ("cwd", cwd),
                             ("conversation_id", conversation_id), ("title", title)):
                if val:
                    params[key] = val
            if archived is not None:
                params["archived"] = "true" if archived else "false"
        qs = urlencode(params)
        return api("GET", "/v1/sessions" + ("?" + qs if qs else ""))

    def search(query=None, *, scope=None, group_by=_AUTO, max_per_session=2, order=None,
               limit=10, session_ids=None, source=None, computer_id=None, cwd=None,
               conversation_id=None, archived=None, roles=None, kinds=None, tool_names=None,
               after=None, before=None, match=None, case_sensitive=False,
               context_chars=400, cursor=None):
        if cursor:
            body = {"cursor": cursor}
            if limit:
                body["limit"] = limit
            return api("POST", "/v1/sessions/search", body)
        if not query:
            raise RecallError("query is required unless cursor is set")
        if group_by is _AUTO:
            group_by = None if (session_ids and len(session_ids) == 1) else "session"
        body = {"query": query}
        if limit:
            body["limit"] = limit
        if context_chars:
            body["context_chars"] = context_chars
        if scope:
            body["scope"] = scope
        if order:
            body["order"] = order
        if group_by:
            body["group_by"] = group_by
            if max_per_session:
                body["max_per_session"] = max_per_session
        if match:
            body["match"] = match
        if case_sensitive:
            body["case_sensitive"] = True
        if archived is not None:
            body["archived"] = bool(archived)
        for key, val in (("session_ids", session_ids), ("source", source),
                         ("computer_id", computer_id), ("cwd", cwd),
                         ("conversation_id", conversation_id), ("roles", roles),
                         ("kinds", kinds), ("tool_names", tool_names),
                         ("after", after), ("before", before)):
            if val:
                body[key] = val
        return api("POST", "/v1/sessions/search", body)

    def resolve(target, session_id):
        if not isinstance(target, str) or not re.fullmatch(r"[wure]_[a-zA-Z0-9_-]+", target):
            return session_id, target
        location = api("GET", reference_url(context()) + "/" + quote(target, safe=""))
        if session_id and session_id != location["session_id"]:
            raise RecallError("the reference belongs to a different session")
        return location["session_id"], location["ref"]

    def outline(session_id=None, *, view="steps", around=None, limit=None,
                before_count=None, after_count=None, after=None, before=None, cursor=None):
        session_id, around = resolve(around, session_id)
        if not session_id:
            raise RecallError("session_id is required")
        params = {}
        if view:
            params["view"] = view
        if around:
            params["around"] = around
            if before_count is not None:
                params["before_count"] = str(before_count)
            if after_count is not None:
                params["after_count"] = str(after_count)
        else:
            if cursor:
                params["cursor"] = cursor
            if limit is not None:
                params["limit"] = str(limit)
            if after:
                params["after"] = after
            if before:
                params["before"] = before
        qs = urlencode(params)
        path = f"/v1/sessions/{quote(session_id, safe='')}/outline" + ("?" + qs if qs else "")
        return api("GET", path)

    def _build_read_path(target, session_id=None, before=0, after=0, offset=None, length=4000):
        if isinstance(target, dict):
            target = target.get("read_url") or target.get("ref") or ""
        if not isinstance(target, str) or not target:
            raise RecallError(f"invalid read target: {target!r}")
        session_id, target = resolve(target, session_id)
        if target.startswith("/v1/"):
            parts = urlsplit(target)
            query = dict(parse_qsl(parts.query, keep_blank_values=True))
            if before is not None:
                query["before"] = str(before)
            if after is not None:
                query["after"] = str(after)
            if offset is not None:
                query["offset"] = str(offset)
            if length is not None:
                query["length"] = str(length)
            return urlunsplit(("", "", parts.path, urlencode(query), ""))
        if not session_id:
            raise RecallError("session_id is required when passing a raw ref instead of read_url")
        query = {"around": target, "before": str(before), "after": str(after), "length": str(length)}
        if offset is not None:
            query["offset"] = str(offset)
        return f"/v1/sessions/{quote(session_id, safe='')}/history?{urlencode(query)}"

    def read(targets, *, session_id=None, before=0, after=0, offset=None, length=4000, max_workers=6):
        single = isinstance(targets, (str, dict))
        items = [targets] if single else list(targets)
        if not items:
            return {} if single else []
        paths = [_build_read_path(t, session_id=session_id, before=before, after=after,
                                  offset=offset, length=length) for t in items]
        if len(paths) == 1 or max_workers <= 1:
            results = [api("GET", p) for p in paths]
        else:
            workers = min(max_workers, len(paths))
            with ThreadPoolExecutor(max_workers=workers) as pool:
                results = list(pool.map(lambda p: api("GET", p), paths))
        return results[0] if single else results

    def read_full(target, *, session_id=None, max_chars=32000, chunk_size=12000):
        offset = 0
        chunks = []
        meta = None
        while offset < max_chars:
            step = min(chunk_size, max_chars - offset)
            page = read(target, session_id=session_id, before=0, after=0, offset=offset, length=step)
            items = page.get("items") or []
            if not items:
                break
            item = items[0]
            if meta is None:
                meta = item
            text = item.get("text", "")
            chunks.append(text)
            end = item.get("end", offset + len(text))
            total = item.get("total_chars", end)
            if end >= total or end <= offset:
                break
            offset = end
        text = "".join(chunks)
        if meta is None:
            return {"text": "", "total_chars": 0, "truncated": False}
        total = meta.get("total_chars", len(text))
        return {
            "entry_id": meta.get("entry_id", ""),
            "role": meta.get("role", ""),
            "kind": meta.get("kind", ""),
            "tool_name": meta.get("tool_name", ""),
            "time": meta.get("time", ""),
            "total_chars": total,
            "truncated": len(text) < total,
            "text": text,
        }

    return api, context, current_session, sessions, search, outline, read, read_full


def _short_time(iso):
    if not iso:
        return ""
    # Keep the Server's event-specific offset even on a remote Computer.
    return re.sub(r"\.\d+(?=Z$|[+-]\d\d:\d\d$)", "", iso).replace("T", " ", 1)


def show_sessions(page):
    items = page.get("items") or []
    print(f"sessions: {len(items)}" + (" (has next_cursor)" if page.get("next_cursor") else ""))
    for i, s in enumerate(items):
        meta = [s.get("source", ""), _short_time(s.get("last_activity_at"))]
        if s.get("archived"):
            meta.append("archived")
        if s.get("cwd"):
            meta.append(s["cwd"])
        print(f"[{i}] {s['id']} | {' | '.join(m for m in meta if m)} | {s.get('title', '')}")


def _related_ids(item):
    return [key[:-4] + "=" + ",".join(ids) for key, ids in item.items()
            if key.endswith("_ids") and ids]


def show_hits(page, max_text=240, current_sid=None):
    hits = page.get("hits") or []
    print(f"hits: {len(hits)}" + (" (has next_cursor)" if page.get("next_cursor") else ""))
    for i, h in enumerate(hits):
        who = h.get("tool_name") or h.get("sender") or h.get("role", "")
        cnt = f" ({h['session_match_count']}x)" if h.get("session_match_count") else ""
        cur = " [current]" if current_sid and h.get("session_id") == current_sid else ""
        text = " ".join((h.get("text") or "").split())
        if len(text) > max_text:
            text = text[:max_text] + "…"
        print(f"[{i}] {h['session_id']}{cur}{cnt} | {_short_time(h.get('time'))} | {who} | {h.get('session_title', '')}")
        print(f"    {text}")
        for link in _related_ids(h):
            print("    " + link)
        if h.get("ref"):
            print(f"    ref={h['ref']}")


def show_outline(page, show_refs=False):
    items = page.get("items") or []
    header = f"outline: {page.get('session_id', '')} view={page.get('view', '')} items={len(items)}"
    if page.get("session_title"):
        header += f" title={page['session_title']!r}"
    if page.get("older_cursor"):
        header += " [has_older]"
    if page.get("newer_cursor"):
        header += " [has_newer]"
    print(header)
    for i, it in enumerate(items):
        tag = it.get("tool_name") or it.get("sender") or it.get("role") or it.get("kind", "")
        size = f"{it.get('chars', 0)}c"
        if it.get("result_chars"):
            size += f"->{it['result_chars']}c"
        extras = _related_ids(it)
        if it.get("child_session_id"):
            extras.append(f"child={it['child_session_id']}")
        if it.get("is_error"):
            extras.append("ERR")
        tail = (" [" + " ".join(extras) + "]") if extras else ""
        print(f"#{i} {_short_time(it.get('time'))} [{tag}] ({size}){tail} {it.get('preview', '')}")
        if show_refs:
            ref_line = f"    ref={it.get('ref', '')}"
            if it.get("result_ref"):
                ref_line += f" result_ref={it['result_ref']}"
            print(ref_line)


def show_reads(pages, max_chars_each=4000):
    if isinstance(pages, dict):
        pages = [pages]
    for idx, page in enumerate(pages):
        for it in page.get("items") or []:
            tag = it.get("tool_name") or it.get("sender") or it.get("role", "")
            print(f"=== [{idx}] {it.get('entry_id', '')} | {_short_time(it.get('time'))} | {tag} | {it.get('start', 0)}..{it.get('end', 0)}/{it.get('total_chars', 0)} ===")
            text = it.get("text") or ""
            if max_chars_each and len(text) > max_chars_each:
                print(text[:max_chars_each] + "\n... (truncated by show_reads; use read_full for more)")
            else:
                print(text)


def build_parser():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", required=True, type=loopback_port, metavar="URL")
    parser.add_argument("--timeout", type=timeout_seconds, default=60.0, metavar="SECONDS")
    sub = parser.add_subparsers(dest="command", required=True)

    run_p = sub.add_parser("run", help="execute a CodeAct Python script with session history helpers preloaded")
    run_p.add_argument("script", help="path to Python script or '-' for stdin")

    ctx_p = sub.add_parser("context", help="show current Bot, session, and Computer context")
    ctx_p.add_argument("--json", action="store_true")

    sess_p = sub.add_parser("sessions", help="list sessions")
    sess_p.add_argument("--limit", type=int, default=20)
    sess_p.add_argument("--source")
    sess_p.add_argument("--computer-id")
    sess_p.add_argument("--cwd")
    sess_p.add_argument("--conversation-id")
    sess_p.add_argument("--title")
    sess_p.add_argument("--archived", choices=("true", "false"))
    sess_p.add_argument("--cursor")
    sess_p.add_argument("--json", action="store_true")

    search_p = sub.add_parser("search", help="search history")
    search_p.add_argument("query", nargs="?")
    search_p.add_argument("--scope", choices=("dialogue", "all", "tool", "event"))
    search_p.add_argument("--group-by", choices=("session", "none"), default=None)
    search_p.add_argument("--max-per-session", type=int, default=2)
    search_p.add_argument("--order", choices=("relevance", "newest", "oldest"))
    search_p.add_argument("--match", choices=("all", "any", "phrase"))
    search_p.add_argument("--limit", type=int, default=10)
    search_p.add_argument("--context-chars", type=int, default=400)
    search_p.add_argument("--session-id", action="append", dest="session_ids")
    search_p.add_argument("--tool", action="append", dest="tool_names")
    search_p.add_argument("--computer-id")
    search_p.add_argument("--cwd")
    search_p.add_argument("--source")
    search_p.add_argument("--after")
    search_p.add_argument("--before")
    search_p.add_argument("--cursor")
    search_p.add_argument("--json", action="store_true")

    out_p = sub.add_parser("outline", help="inspect compact session outline")
    out_p.add_argument("session_id", nargs="?")
    out_p.add_argument("--view", choices=("steps", "dialogue", "user"), default="steps")
    out_p.add_argument("--around")
    out_p.add_argument("--limit", type=int)
    out_p.add_argument("--before-count", type=int)
    out_p.add_argument("--after-count", type=int)
    out_p.add_argument("--after")
    out_p.add_argument("--before")
    out_p.add_argument("--cursor")
    out_p.add_argument("--json", action="store_true")

    read_p = sub.add_parser("read", help="concurrently expand one or more read_urls or refs")
    read_p.add_argument("targets", nargs="+")
    read_p.add_argument("--session-id")
    read_p.add_argument("--before", type=int, default=0)
    read_p.add_argument("--after", type=int, default=0)
    read_p.add_argument("--offset", type=int)
    read_p.add_argument("--length", type=int, default=4000)
    read_p.add_argument("--json", action="store_true")
    return parser


def main():
    for stream in (sys.stdin, sys.stdout, sys.stderr):
        if hasattr(stream, "reconfigure"):
            stream.reconfigure(encoding="utf-8", errors="replace")
    args = build_parser().parse_args()
    token = os.environ.get("ASTRAL_API_TOKEN", "")
    if not token:
        print("Use this script inside an authorized Astral exec_command with ASTRAL_API_TOKEN.", file=sys.stderr)
        return 1
    api, context, current_session, sessions, search, outline, read, read_full = make_client(args.base_url, token, args.timeout)

    try:
        if args.command == "run":
            if args.script == "-":
                code = sys.stdin.read()
                filename = "<recall-codeact>"
            else:
                with open(args.script, "r", encoding="utf-8") as fh:
                    code = fh.read()
                filename = args.script
            def cite(target):
                """Cite an existing history passage by its source reference."""
                ref = target["ref"] if isinstance(target, dict) else target
                return api("POST", reference_url(context()), {"ref": ref})["id"]

            env = {
                "__name__": "__main__",
                "api": api, "context": context, "current_session": current_session,
                "sessions": sessions, "search": search,
                "outline": outline, "read": read, "read_full": read_full, "cite": cite,
                "show_sessions": show_sessions, "show_hits": show_hits,
                "show_outline": show_outline, "show_reads": show_reads,
                "json": json, "re": re, "os": os, "sys": sys,
                "datetime": datetime, "timedelta": timedelta, "timezone": timezone,
                "ThreadPoolExecutor": ThreadPoolExecutor,
            }
            exec(compile(code, filename, "exec"), env, env)
            return 0

        if args.command == "context":
            res = context()
            if args.json:
                print(json.dumps(res, ensure_ascii=False, indent=2))
            else:
                sess = res.get("session") or {}
                print(f"session_id={sess.get('id', '')} title={sess.get('title', '')!r} source={sess.get('source', '')} cwd={res.get('cwd', '')}")
            return 0

        if args.command == "sessions":
            archived = None if args.archived is None else (args.archived == "true")
            res = sessions(limit=args.limit, source=args.source, computer_id=args.computer_id,
                           cwd=args.cwd, conversation_id=args.conversation_id, archived=archived,
                           title=args.title, cursor=args.cursor)
            print(json.dumps(res, ensure_ascii=False, indent=2)) if args.json else show_sessions(res)
            return 0

        if args.command == "search":
            gb = _AUTO if args.group_by is None else (None if args.group_by == "none" else args.group_by)
            res = search(args.query, scope=args.scope, group_by=gb, max_per_session=args.max_per_session,
                         order=args.order, match=args.match, limit=args.limit, context_chars=args.context_chars,
                         session_ids=args.session_ids, tool_names=args.tool_names,
                         computer_id=args.computer_id, cwd=args.cwd, source=args.source,
                         after=args.after, before=args.before, cursor=args.cursor)
            print(json.dumps(res, ensure_ascii=False, indent=2)) if args.json else show_hits(res)
            return 0

        if args.command == "outline":
            res = outline(args.session_id, view=args.view, around=args.around, limit=args.limit,
                          before_count=args.before_count, after_count=args.after_count,
                          after=args.after, before=args.before, cursor=args.cursor)
            print(json.dumps(res, ensure_ascii=False, indent=2)) if args.json else show_outline(res)
            return 0

        if args.command == "read":
            res = read(args.targets, session_id=args.session_id, before=args.before,
                       after=args.after, offset=args.offset, length=args.length)
            print(json.dumps(res, ensure_ascii=False, indent=2)) if args.json else show_reads(res)
            return 0
    except SystemExit:
        raise
    except Exception as err:
        msg = traceback.format_exc() if args.command == "run" else (str(err) or type(err).__name__)
        msg = msg.replace(token, "[redacted]")
        msg = "".join(c if c.isprintable() or c in "\n\t" else "?" for c in msg)
        print(msg.rstrip(), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
