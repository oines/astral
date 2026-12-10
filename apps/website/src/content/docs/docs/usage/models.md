---
title: "Models and web search"
description: "Connect model providers, manage model catalogs and reasoning options, and set up web search."
---

Model providers and web search are managed globally and then chosen per Bot. Every model and search request is sent from the **Astral Server host**—if you run a local or private model server, that host must be able to reach it.

## Add a model provider

Go to **Settings → Models → Add** and choose a preset or **Custom provider**:

- **API key:** Paste the key from your provider's developer console (matching the right region if applicable). **Import models automatically** is enabled by default.
- **Account login:** Providers supporting OAuth or account sign-in authorize in the browser and load their model catalog automatically.
- **Custom provider:** Enter the Base URL, API protocol, and key. Only fill custom headers or reasoning overrides when your provider requires them.

## Manage models and options

- **Refresh catalog:** Syncs the latest models from the provider. New models are added, removed ones are dropped, and manual overrides on existing models are preserved.
- **Add a model manually:** If a provider has no catalog, click **Add model** and enter the exact API model ID. Fill in **Context window** and **Max output tokens** from the model's documentation if prompted.
- **Disable vs. delete:** Disable a model or provider to pause it while keeping its place in Bot priority lists (it will be skipped automatically). Deleting a model or provider breaks existing Bot references permanently—even if you later recreate one with the same name.

### Images and reasoning

- If a model is marked as not supporting images, Astral substitutes a text placeholder so text turns still work while keeping original images in history for vision-capable models.
- Reasoning defaults to the model's setting and can be tuned per model, per row in a Bot's priority list, or per session.

## Configure web search (optional)

Web search is separate from model providers:

1. Go to **Settings → Web search** and add your search provider key or self-hosted URL.
2. Save and run a quick test to verify results come back.
3. Open your Bot's **Basic settings** and select that search provider to enable it.

Deleting a global search provider disables web search for Bots referencing it without affecting session history.

## Common connection issues

| Symptom | What to check |
| --- | --- |
| Invalid key or permission error | Verify the API key, region, and model entitlement; re-authorize OAuth accounts if needed. |
| Timeout or unreachable URL | Verify connectivity from the **Astral host**, not just your browser. |
| Text works, tool calls fail | Confirm the selected model and protocol support tool use. |
| Quota exhausted or rate limits | Check provider billing or add backups to the Bot's [Model priority](/docs/usage/bots/#model-priority-and-fallback). |
| Search test passes, Bot cannot search | Confirm the search provider is selected in that Bot's **Basic settings**. |
