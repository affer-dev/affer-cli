#!/usr/bin/env python3
"""Fake LSP server fixture: Content-Length framed JSON-RPC over stdio.

Behavior:
- Responds to `initialize` with capabilities.
- Records didOpen/didChange/didSave notifications to the file named by
  AFFER_LSP_LOG (one JSON object per line).
- On didOpen of a document whose URI contains "trigger", emits a
  textDocument/publishDiagnostics notification with 2 diagnostics.
- Ignores (never answers) requests with method "test/never" (used to test
  pending-request rejection on Close).
- Echoes any other request back as {"echo": params} (method test/echo).
"""
import json
import os
import sys

LOG = os.environ.get("AFFER_LSP_LOG", "")


def log(obj):
    if LOG:
        with open(LOG, "a") as f:
            f.write(json.dumps(obj) + "\n")


def read_frame(stream):
    length = None
    while True:
        line = stream.readline()
        if not line:
            return None
        line = line.strip()
        if not line:
            break
        name, _, val = line.partition(b":")
        if name.strip().lower() == b"content-length":
            length = int(val.strip())
    if length is None:
        return None
    return stream.read(length)


def send(obj):
    body = json.dumps(obj).encode()
    sys.stdout.buffer.write(b"Content-Length: %d\r\n\r\n" % len(body) + body)
    sys.stdout.buffer.flush()


def main():
    while True:
        raw = read_frame(sys.stdin.buffer)
        if raw is None:
            return
        try:
            msg = json.loads(raw)
        except Exception:
            continue
        method = msg.get("method", "")
        msg_id = msg.get("id")
        params = msg.get("params") or {}
        if method == "initialize":
            send({"jsonrpc": "2.0", "id": msg_id,
                  "result": {"capabilities": {"textDocumentSync": 1}}})
        elif method == "textDocument/didOpen":
            doc = params.get("textDocument", {})
            log({"method": method, "uri": doc.get("uri"),
                 "languageId": doc.get("languageId"), "version": doc.get("version")})
            if "trigger" in doc.get("uri", ""):
                send({"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics",
                      "params": {"uri": doc.get("uri"), "version": doc.get("version"), "diagnostics": [
                          {"severity": 1, "message": "fake error one"},
                          {"severity": 2, "message": "fake warning two"}]}})
        elif method == "textDocument/didChange":
            doc = params.get("textDocument", {})
            log({"method": method, "uri": doc.get("uri"), "version": doc.get("version")})
        elif method == "textDocument/didSave":
            doc = params.get("textDocument", {})
            log({"method": method, "uri": doc.get("uri")})
        elif method == "test/never":
            pass  # intentionally never respond
        elif msg_id is not None:
            send({"jsonrpc": "2.0", "id": msg_id, "result": {"echo": params}})


if __name__ == "__main__":
    main()
