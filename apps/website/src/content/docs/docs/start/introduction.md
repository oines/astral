---
title: "About Astral"
description: "What Astral is, its three core concepts, and how to choose between Desktop and Server."
---

Astral is an open-source personal AI assistant that works directly on your computers. Give it access to your laptop, desktop, Linux server, or Docker containers—and connect Telegram, QQ, WeChat, or Feishu when you want to send tasks from your phone.

## Three core concepts

- **Bot:** An assistant with its own persona, model list, computer access, and chat accounts. Astral starts with a default **Astral** Bot; create extra Bots when you want separate trust boundaries (such as personal work vs. a public group).
- **Session:** A continuous conversation for a line of work. One session can move across multiple computers while keeping its full history in one place.
- **Computer:** The actual machine where files live and commands run—your local machine, another computer, or a Docker container. Files always stay on their source machine and are not synced automatically.

## How it works

<figure class="astral-diagram" data-pagefind-ignore>
  <svg viewBox="0 0 720 250" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="How Astral works: entrypoints connect to Astral, which dispatches work to authorized computers or containers and calls your configured model providers">
    <defs>
      <marker id="astral-arr-en" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
        <path d="M 1 2 L 8 5 L 1 8" fill="none" stroke="var(--subtle)" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
      </marker>
    </defs>
    <text x="108" y="22" text-anchor="middle" fill="var(--muted)" font-size="11.5">Where you send tasks</text>
    <text x="360" y="22" text-anchor="middle" fill="var(--muted)" font-size="11.5">Astral</text>
    <text x="612" y="22" text-anchor="middle" fill="var(--muted)" font-size="11.5">Where work and files live</text>
    <rect x="20" y="38" width="176" height="54" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="108" y="61" text-anchor="middle" fill="var(--ink)" font-size="13" font-weight="500">Desktop / Browser</text>
    <text x="108" y="80" text-anchor="middle" fill="var(--muted)" font-size="11">Chat, inspect steps &amp; files</text>
    <rect x="20" y="108" width="176" height="54" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="108" y="131" text-anchor="middle" fill="var(--ink)" font-size="13" font-weight="500">Chat apps</text>
    <text x="108" y="150" text-anchor="middle" fill="var(--muted)" font-size="11">Telegram · QQ · WeChat · Feishu</text>
    <rect x="256" y="46" width="208" height="108" rx="8" fill="var(--surface)" stroke="var(--subtle)" />
    <text x="360" y="77" text-anchor="middle" fill="var(--ink)" font-size="14" font-weight="600">Astral</text>
    <text x="360" y="97" text-anchor="middle" fill="var(--muted)" font-size="11.5">Desktop or Linux Server</text>
    <line x1="278" y1="112" x2="442" y2="112" stroke="var(--line)" />
    <text x="360" y="133" text-anchor="middle" fill="var(--muted)" font-size="11">Bots · Sessions · Permissions · Schedules</text>
    <rect x="524" y="34" width="176" height="40" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="612" y="59" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">Host machine</text>
    <rect x="524" y="84" width="176" height="40" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="612" y="109" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">Other connected computers</text>
    <rect x="524" y="134" width="176" height="40" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="612" y="159" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">Docker containers</text>
    <rect x="236" y="194" width="248" height="42" rx="7" fill="var(--page)" stroke="var(--line)" stroke-dasharray="4 3" />
    <text x="360" y="213" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">Your model providers</text>
    <text x="360" y="228" text-anchor="middle" fill="var(--muted)" font-size="10.5">API keys · Account login · Custom endpoints</text>
    <path d="M 196 65 L 250 86" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-en)" />
    <path d="M 196 135 L 250 116" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-en)" />
    <path d="M 464 82 L 518 56" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-en)" />
    <path d="M 464 104 L 518 104" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-en)" />
    <path d="M 464 126 L 518 152" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-en)" />
    <path d="M 360 154 L 360 189" fill="none" stroke="var(--subtle)" stroke-width="1.25" stroke-dasharray="3 3" marker-end="url(#astral-arr-en)" />
  </svg>
  <figcaption>Tasks from Desktop, a browser, or chat apps all route through Astral to your authorized computers; model requests are sent from the host running Astral directly to your configured providers.</figcaption>
</figure>

Astral does not include model credits. You connect your own model providers via API keys, supported account logins, or custom compatible endpoints.

## Desktop or Server?

- **Try it on your own machine:** Install [Desktop](/docs/start/get-astral/). It bundles the local runtime and opens straight into setup without web login credentials. Closing the app or sleeping your machine pauses schedules and chat connections.
- **Keep Bots online 24/7:** Deploy [Server on a Linux host](/docs/hosting/server/). You access it from any browser; tasks run on the server by default, and you can [connect your laptop](/docs/computers/connect/) as an additional computer whenever you need it.

Next: follow [First-time setup](/docs/start/first-steps/) to connect a model and pick your first computer. If you plan to put a Bot in a shared group chat, read [Permissions and privacy](/docs/start/safe-use/) first.
