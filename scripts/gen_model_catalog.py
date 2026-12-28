#!/usr/bin/env python3
"""Build compact Ally catalogs from the models.dev V2 provider snapshot.

    python scripts/gen_model_catalog.py
    python scripts/gen_model_catalog.py --input snapshot.json

Only fields used by Ally are embedded. The desktop picker uses the recommended
supported route per model; the backend index covers all Chat Completions routes,
including retired models still present in saved configurations.
"""
import argparse
from collections import defaultdict
from datetime import date
import json
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit
import urllib.request

ROOT = Path(__file__).resolve().parent.parent
CATALOG = ROOT / "desktop" / "model_catalog.json"
TOKEN_CATALOG = ROOT / "internal" / "app" / "model_token_catalog.json"
SOURCE = "https://models.dev/experimental/v2.0/api.json"
API_FORMATS = {
    "chat-completions": "openai_chat",
    "responses": "openai_responses",
    "messages": "anthropic_messages",
}
SDK_FORMATS = {"@ai-sdk/openai-compatible", "@ai-sdk/openai", "@ai-sdk/anthropic"}
DEFAULT_PATHS = {
    "chat-completions": "/chat/completions",
    "responses": "/responses",
    "messages": "/messages",
}


def base_url(api, allow_template=False):
    raw = (api.get("base_url") or "").strip().rstrip("/")
    if not raw:
        return ""
    # Preserve provider URL templates in the picker for manual substitution.
    # Never add wildcard endpoints to the exact runtime lookup.
    if "{" in raw or "}" in raw:
        return raw if allow_template and "${" in raw else ""
    url = urlsplit(raw)
    if url.scheme not in ("http", "https") or not url.hostname or url.username or url.query or url.fragment:
        return ""
    return urlunsplit((url.scheme.lower(), url.netloc.lower(), url.path, "", ""))


def compatible_route(protocol, api, allow_template=False):
    return (protocol in API_FORMATS and base_url(api, allow_template)
            and api.get("path", DEFAULT_PATHS[protocol]) == DEFAULT_PATHS[protocol])


def picker_route(protocol, api):
    return compatible_route(protocol, api, allow_template=True) and api.get("sdk", {}).get("aisdk") in SDK_FORMATS


def usable(model):
    caps = model.get("capabilities") or {}
    modalities = model.get("modalities") or {}
    return (model.get("type") == "chat" and model.get("status") != "deprecated"
            and caps.get("tools", {}).get("supported") and "text" in modalities.get("output", []))


def build_catalogs(snapshot, retrieved):
    if not snapshot or not any(isinstance(m.get("api"), dict)
                               for p in snapshot.values() for m in p.get("models", {}).values()):
        raise ValueError("expected models.dev V2 provider snapshot")
    providers = []
    # Distinguish an explicit override from V2's implicit modern default.
    tokens = defaultdict(set)
    for provider_id, provider in sorted(snapshot.items()):
        groups = defaultdict(list)
        for key, model in sorted(provider.get("models", {}).items()):
            model_id = model.get("id") or key
            apis = model.get("api") or {}
            chat = apis.get("chat-completions")
            if model.get("type") == "chat" and chat and compatible_route("chat-completions", chat):
                field = (chat.get("compatibility") or {}).get("max_tokens_field")
                if field in (None, "max_tokens", "max_completion_tokens"):
                    tokens[base_url(chat)].add(field or "default")
            if not usable(model):
                continue
            # Keep one picker entry per model; the actual wire, not the SDK
            # package name, identifies the protocol.
            recommended = model.get("recommended_api")
            order = [recommended] + [name for name in apis if name != recommended]
            route = next(((name, apis[name]) for name in order
                          if name in apis and picker_route(name, apis[name])), None)
            if route is None:
                continue
            protocol, api = route
            limit = model.get("limit") or {}
            groups[(API_FORMATS[protocol], base_url(api, allow_template=True))].append({
                "id": model_id,
                "name": model.get("name") or model_id,
                "contextWindow": int(limit.get("context") or 0),
                "maxTokens": int(limit.get("output") or 0),
            })
        for index, ((api_format, endpoint), models) in enumerate(sorted(groups.items()), 1):
            identity = provider_id if len(groups) == 1 else f"{provider_id}/{api_format}/{index}"
            providers.append({
                "id": identity,
                "name": provider.get("name") or provider_id,
                "apiFormat": api_format,
                "baseUrl": endpoint,
                "doc": provider.get("doc") or "",
                "models": models,
            })
    # Provider-level policy: use the current OpenAI field if the endpoint
    # advertises both generations; only all-legacy routes force max_tokens.
    # An implicit default is distinct from an explicit modern declaration.
    token_index = {}
    for endpoint, fields in sorted(tokens.items()):
        if "max_completion_tokens" in fields:
            token_index[endpoint] = "max_completion_tokens"
        elif "default" in fields:
            token_index[endpoint] = "default"
        else:
            token_index[endpoint] = "max_tokens"
    return {
        "formatVersion": 2, "source": SOURCE, "retrievedAt": retrieved,
        "providers": providers,
    }, token_index


def load_snapshot(args):
    if args.input:
        return json.loads(Path(args.input).read_bytes())
    request = urllib.request.Request(SOURCE, headers={"User-Agent": "Ally-model-catalog/2"})
    with urllib.request.urlopen(request, timeout=120) as response:
        return json.load(response)


def write_json(path, data):
    path.write_text(json.dumps(data, ensure_ascii=False, separators=(",", ":")) + "\n",
                    encoding="utf-8", newline="\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", help="local models.dev V2 snapshot instead of downloading")
    parser.add_argument("--retrieved", default=date.today().isoformat())
    args = parser.parse_args()
    catalog, tokens = build_catalogs(load_snapshot(args), args.retrieved)
    if not catalog["providers"] or not tokens:
        raise ValueError("empty projected catalogs")
    write_json(CATALOG, catalog)
    write_json(TOKEN_CATALOG, tokens)
    print(f"picker: {len(catalog['providers'])} routes, "
          f"{sum(len(p['models']) for p in catalog['providers'])} models, {CATALOG.stat().st_size:,} bytes")
    print(f"Chat provider token index: {len(tokens)} endpoints, {TOKEN_CATALOG.stat().st_size:,} bytes")


if __name__ == "__main__":
    main()
