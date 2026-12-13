---
id: access-tokens-and-mcp
title: Access tokens and MCP
keywords: token tokens access api mcp ingestion scoped scope measures org units bearer revoke expire script client
---
An **access token** lets a script or an MCP client call the API as you, with your current role and scope. Create one in **My settings → Access tokens** with **Create token**.

- The secret starts `ovs_pat_` and is shown once; copy it then. Treat it like a password.
- It lasts 7 to 365 days (90 by default). Each person can have 10 active tokens. **Revoke** stops one at once.
- **Measures** and **Org units** are optional limits. A token limited to some measure keys and some org unit IDs (with the units below them) can write only matching values; any other data write gets 403. Leave a field empty for no limit. The limit applies to data writes, not reads.
- Tokens cannot create tokens, write comments, change members, save an assistant key, or manage the Slack webhook. Those are web app only.
- Writes by a token are audited on the channel `api`; MCP writes on `mcp`.

An MCP client connects to `/v1/mcp` with the token as a bearer credential and gets the same operations the web app uses, minus the web-only ones.
