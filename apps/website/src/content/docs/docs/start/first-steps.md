---
title: "First-time setup"
description: "Connect a model provider, pick your first computer, and verify that Astral works."
---

The first time you open Astral, onboarding walks you through two steps: **connecting a model** and **picking a computer**.

## 1. Connect a model provider

Astral does not bundle model credits. Have one of the following ready:

- **API key:** Create a key in your provider's developer console (not your web chat password).
- **Account login:** Providers with a sign-in button in Astral (such as Codex or GitHub Copilot) authorize directly in your browser.
- **Custom provider:** Prepare the Base URL and key, and make sure the **host running Astral** can reach that URL.

After saving the provider, select at least one enabled model from its list so onboarding can continue. If the catalog is empty or missing parameters, see [Models and web search](/docs/usage/models/).

## 2. Pick your first computer

- **Desktop:** Select your current machine.
- **Server in a browser:** The “host machine” option refers to the **Linux server**, not the laptop running your browser. To work with files on your laptop, [connect it as another computer](/docs/computers/connect/) after onboarding.

Finishing setup grants the default Bot file and command access on that machine. Review [Permissions and privacy](/docs/start/safe-use/) before handling sensitive data or connecting public group chats.

## 3. Verify it works

Start a conversation and ask Astral to check the current working directory or system info. Expand the tool execution row to confirm it actually ran a tool on the computer you expected.

If anything fails, note whether the error comes from the model connection or an offline computer, then check [Troubleshooting](/docs/hosting/troubleshooting/).
