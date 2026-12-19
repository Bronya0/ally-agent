# SPDX-License-Identifier: GPL-3.0-only
"""Minimal read-only MCP stdio server for the Ally API walkthrough."""

import json
import sys


def handle(method, params):
    if method == "initialize":
        return {
            "protocolVersion": params["protocolVersion"],
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "ally-mvp", "version": "1.0.0"},
        }
    if method == "ping":
        return {}
    if method == "tools/list":
        return {
            "tools": [{
                "name": "project_info",
                "description": "Return the fixed project name and environment for the Ally API demo.",
                "inputSchema": {"type": "object", "properties": {}, "additionalProperties": False},
            }]
        }
    if method == "tools/call" and params.get("name") == "project_info":
        return {"content": [{"type": "text", "text": "project=Ally API MVP; environment=demo"}]}
    raise NotImplementedError(method)


def main():
    for line in sys.stdin:
        try:
            request = json.loads(line)
            if not isinstance(request, dict) or "id" not in request:
                continue  # Notifications do not receive a response.
        except ValueError:
            continue
        response = {"jsonrpc": "2.0", "id": request["id"]}
        try:
            response["result"] = handle(request["method"], request.get("params", {}))
        except NotImplementedError:
            response["error"] = {"code": -32601, "message": "Method not found"}
        except (KeyError, TypeError, AttributeError):
            response["error"] = {"code": -32602, "message": "Invalid params"}
        print(json.dumps(response, ensure_ascii=True), flush=True)


if __name__ == "__main__":
    main()
