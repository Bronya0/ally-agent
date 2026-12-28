# Model catalog source

Generated from the official [models.dev V2 snapshot](https://models.dev/experimental/v2.0/api.json), retrieved 2026-12-27. The picker projects only supported API routes and active tool-capable text chat models; it uses each model's recommended compatible protocol. The backend token index projects one default per Chat Completions provider endpoint; explicit model-level customization remains available in advanced settings.

Regenerate both compact files with `python scripts/gen_model_catalog.py` (use `--input snapshot.json` to reuse a downloaded V2 snapshot). The full source JSON is never embedded or loaded at runtime.
