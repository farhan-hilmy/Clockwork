---
layout: home

hero:
  name: Clockwork
  text: Transcend Beyond the Clock.
  tagline: A lightweight, self-hosted automation and task scheduling platform for developers. Define an automation once, schedule it, and let Clockwork run it reliably.
  actions:
    - theme: brand
      text: Get started
      link: /guide/getting-started
    - theme: alt
      text: API reference
      link: /reference/api
    - theme: alt
      text: GitHub
      link: https://github.com/farhan-hilmy/Clockwork

features:
  - title: HTTP and shell tasks
    details: Call an endpoint or run a command on a cron schedule, in any timezone, or on demand. Every attempt is recorded with its output.
    link: /guide/tasks
  - title: Reliable by design
    details: Retries with backoff, leases that survive crashes, misfire and concurrency policies, at-least-once execution on Postgres.
    link: /guide/runs
  - title: Applications and API keys
    details: Other services integrate with their own keys and only ever see their own tasks, with limits so one cannot exhaust the server.
    link: /guide/applications
  - title: Signed webhooks
    details: Get execution events as HMAC-signed JSON, retried for up to a day, with a delivery log and redelivery.
    link: /guide/webhooks
  - title: AI agents (MCP)
    details: clockwork-mcp lets agents such as Claude Code create, run and inspect an application's tasks through MCP tools.
    link: /guide/mcp
  - title: One container and Postgres
    details: A single Go binary with an embedded web UI. docker compose up, sign in with your admin token, done.
    link: /guide/getting-started
---
