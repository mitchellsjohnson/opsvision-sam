# Dev deployment security review, December 2026

## Summary

This review covers the code that runs in the dev deployment, ahead of the first monthly close. It found no P0. It found three P1s, and this change fixes all three:

- F-03. An access token, or an agent over MCP, could grant an admin role. The grant outlived the token's revocation.
- F-04. An access token could replace its owner's model key, and later prompts then went to whoever held the new key.
- F-05. A user id containing `#` let one member read, delete and write another member's assistant threads.

Cross-tenant isolation, access-token verification and revocation, credential sealing and RCA link validation held under code reading, the test suites, and live probes against a local server. The findings below qualify parts of that.

It also found 9 P2 and 14 P3 issues. One P3, F-26, is fixed by the F-05 change. Each of the others is either filed as a follow-up bug or accepted with a reason. Two P2s deserve attention before the close:

- F-02. An admin cannot remove a member, so a departed person's access token keeps working until it expires. This is P1 if departed people keep a route into the internal network (see its open question).
- F-12. Shipped client libraries carry high-score advisories, and patch upgrades exist.

## Scope

- **Code.** The API and web client at commit `e4ecb2d`. That commit is the dev deployment's pinned commit `11de0b8`, plus a dependency upgrade (`kin-openapi` v0.142.0 to v0.153.0) and changes to the README and a design document. The fixes for F-03, F-04 and F-05 in this change come on top.
- **Date.** 2026-12-07.
- **Method.**
  - Code reading in four slices: authentication and tenant isolation; access tokens and the MCP endpoint; the in-app assistant and its credentials; data handling, uploads and the web client.
  - Throwaway tests, deleted afterwards.
  - Live probes against a local dev server (memory store, dev sign-in, the demo tenant plus a second tenant made for the probe).
  - Dependency scanners.
- **Not run against the deployment.** Nothing ran against the dev deployment, and no cloud account was touched.
- **Infrastructure.** The deployment's infrastructure code was read but not run, at the revision that pins this app commit. Only generic statements about it appear here.

## Severity scale

| Severity | Meaning |
| --- | --- |
| P0 | An unauthenticated caller, or a user of one tenant, reads or changes another tenant's data, or bypasses authentication. |
| P1 | Inside one tenant: a role or scope bypass, a revoked or expired token that still works, credential exposure, or XSS or injection. |
| P2 | A defense-in-depth gap with a real but limited or preconditioned path, or a missing limit that lets an authenticated user exhaust resources. |
| P3 | Hardening and hygiene with no demonstrated path. |

A P0 or P1 needs a concrete trigger: the input, the code path, and what the attacker gains. Dispositions are:

- **Fixed.** Fixed in this change.
- **Filed.** To be filed as a follow-up bug with the `v1.1-fast-follow` label.
- **Accepted.** Kept as is, with the reason.

## Findings

| ID | Severity | Area | Finding | Disposition |
| --- | --- | --- | --- | --- |
| F-01 | P2 | Authorization | Contributor scope limits writes, not reads, but the UI and API text say it limits both | Filed |
| F-02 | P2 | Members, tokens | No way to remove a member or revoke another member's access tokens | Filed |
| F-03 | P1 | Members, MCP | Access tokens and MCP can grant roles, create tenants and change assistant settings | Fixed |
| F-04 | P1 | Assistant, tokens | An access token can replace or delete the user's model API key | Fixed |
| F-05 | P1 | Sign-in, store keys | A sign-in subject containing `#` reaches another member's assistant threads | Fixed |
| F-06 | P2 | Web, imports | Imported record URLs are rendered as links without the https-only check | Filed |
| F-07 | P2 | Imports | Import expansion is not bounded by file size (memory exhaustion) | Filed |
| F-08 | P2 | Uploads | The 20 MB upload limit is not part of the signed upload URL | Filed |
| F-09 | P2 | Records | A stored `where` condition is parsed before its length cap | Filed |
| F-10 | P2 | Assistant | No cap on assistant turns in flight per user | Filed |
| F-11 | P3 | Supply chain | `kin-openapi` v0.153.0 keeps CVE-2026-142245 (CVSS 7.4) in packages this app does not import | Accepted, tracked |
| F-12 | P2 | Supply chain | Shipped client libraries have advisories up to CVSS 9.2; patch upgrades exist | Filed |
| F-13 | P2 | Infrastructure | Load balancer ingress is wider than the design's VPN-only ingress | Filed |
| F-14 | P3 | Tokens | Small token and membership hygiene items | Filed |
| F-15 | P3 | MCP | The MCP tool list is a deny-list, some exposed tools spend the user's model key, and `docs/mcp.md` has drifted from the code | Filed |
| F-16 | P3 | Assistant | Assistant hardening: link rewrite gaps, host allowlist source, key fallback, input caps, unsigned queue messages | Filed |
| F-17 | P3 | Store keys | Scorecard ids with `#`, and org unit and item ids that can collide | Filed |
| F-18 | P3 | URLs, exports | URL and export hygiene: loose `httpsOnly`, CSV formula guard | Filed (userinfo part tracked by OPVSAM-20) |
| F-19 | P3 | HTTP | Security headers missing in API-only mode, and no `Cache-Control` on REST responses | Filed |
| F-20 | P3 | Dev server | The dev server only warns when dev sign-in runs against a real table on a non-loopback address | Filed |
| F-21 | P3 | Tests | Gaps in the tenant-isolation tests | Filed |
| F-22 | P3 | Infrastructure | Least-privilege hardening of roles, queue, key and bucket policies | Filed |
| F-23 | P3 | Supply chain | The build and dev server tool (`vite` 8.3.4) has an advisory (CVSS 9.1); it is not shipped in the bundle | Filed |
| F-24 | P3 | Supply chain | `golang.org/x/crypto` v0.58.0 carries a module-level advisory for `openpgp`, which nothing imports | Accepted |
| F-25 | P3 | Supply chain | `react` 19.3.0 carries a low advisory (CVSS 2.1) with no fixed version | Accepted |
| F-26 | P3 | Store keys | Token and layout keys use the same user-id pattern as F-05 | Fixed with F-05 |

## Findings in detail

Paths are relative to the repository root.

### F-01 (P2). Contributor scope limits writes, not reads

- **Where.** `api/internal/auth/authz.go:51`, which gives a contributor `data:read` everywhere and `data:write` inside its scope. `TestContributorReadsEverywhere` pins this behavior.
- **Why it matters.** The design gives contributors the data they enter and correct, so the code works as designed. But the API's `Scope` schema says it "restricts what a membership can see or edit", and the members page says "Choose which org units and metrics this person can see and edit". An admin who scopes a contributor to keep other units private gets no read limit.
- **Fix.** This is a product call. Either limit contributor reads to scope, or correct the two texts so scope describes edits only.

### F-02 (P2). No offboarding path

- **Where.** `/members/{userId}` has only PATCH. `DeleteMembership`, which already deletes a member's tokens, is called only to clean up pending invites (`api/internal/auth/middleware.go:257`). `DELETE /me/tokens/{id}` covers only the caller's own tokens.
- **Trigger.** A person leaves and loses access to the identity provider, but holds an access token valid for up to 365 days. Single-organization mode re-checks the trusted sign-in source on every web session token (`api/internal/auth/singleorg.go:137`), but never on an access token (`api/internal/auth/pat.go:46`). An admin can only demote the person to viewer.
- **Docs.** `docs/mcp.md` promises "If ... you are removed from the organization, the token follows", and no API does that.
- **Why P2, not P1.** The infrastructure code makes the load balancer internal-only, so the person also needs internal network access. This review did not check that offboarding removes network access. If departed people can keep it, rate this P1.
- **Open question.** When a person leaves, is every route they had into the internal network removed no later than the day their identity provider account is disabled? That covers their VPN account and any other network access to the dev environment (F-13). If the answer is no for any route, F-02 is P1 and needs the fix before the close.
- **Fix.** Add an admin action that removes a member and their tokens, and an admin list-and-revoke for other members' tokens. Stop removed users from being provisioned again on their next sign-in.

### F-03 (P1, fixed). Access tokens and MCP can grant roles

- **Where.** `InviteMember` and `UpdateMember` (`api/internal/httpapi/members.go`) checked only the caller's role, not how the request arrived. MCP listed `invite_member`, `update_member`, `put_assistant_settings` and `create_operator_tenant` as tools (`api/internal/httpapi/mcp.go`).
- **Trigger.** Confirmed live. An admin's access token called `update_member` with `role: admin` for a viewer, and the viewer was an admin at once. `invite_member` with `role: admin` made a pending admin invite. The same calls worked over REST with the token. Revoking the token leaves either grant in place. An agent steered by injected record text can make the same calls.
- **Why P1.** It is a role grant by a credential that should not be able to make one, and it outlives that credential.
- **Fix.** Token creation already refused every channel but the web app. That check now also guards inviting and changing members, creating a tenant, and changing the assistant settings. Anything other than a person signed in to the web app gets 403. MCP no longer lists those four tools, and `docs/mcp.md` says so.
- **Left open.** The org-structure writes (`PutOrgLevels`, `CreateOrgUnit`, `UpdateOrgUnit` and `CreateOrgMove`, at `api/internal/httpapi/org.go:152`, `:231`, `:318` and `:431`) still accept an admin's access token. A unit move can widen what a scoped member sees, and it stays after the token is revoked. They stay open because automating org structure with a token is a plausible use, and each change is audited and can be reversed. A P3 follow-up will consider making them web-only. `DELETE /me/tokens/{id}` also stays open, because it only revokes the caller's own tokens.
- **Tests.** `TestAccessTokenCannotGrantOrChangeKeys` (REST with an access token), `TestMCPCannotGrantOrChangeSettings` (MCP) and `TestWebOnlyHandlersRefuseOtherChannels` (each handler, each channel) failed before the fix and pass after.
- **Live probe.** After the fix, an admin's access token got 403 on each REST call and "unknown tool" over MCP, and nothing changed. The web session could still change a role.

### F-04 (P1, fixed). An access token can replace or delete the model API key

- **Where.** `PutMyAssistantCredential` and `DeleteMyAssistantCredential` (`api/internal/httpapi/assistant_settings.go`) accepted any member channel. Token creation (`api/internal/httpapi/tokens.go`) is limited to the web app so that "a leaked token cannot outlive its own expiry", and these two handlers broke that rule.
- **Trigger.** Confirmed by test. A leaked token sets the attacker's own provider key. The key stays after the token is revoked, so the user's later prompts and tool results go to the attacker's provider account.
- **Why P1.** It is credential exposure that survives revocation.
- **Fix.** Both handlers now refuse every channel but the web app, with the same check as F-03. MCP already left them out.

### F-05 (P1, fixed). A sign-in subject containing `#` reaches another member's threads

- **Where.** The table store builds per-user sort keys as `prefix + userID + "#" + id` (under `api/internal/store`) for threads, messages, drafts, access tokens and layouts. It lists a user's threads and drafts by the `prefix + userID + "#"` prefix. The token's subject became the user id unchecked (`api/internal/auth/jwt.go`). Admin requests and invitations already refused `#` in user ids.
- **Trigger.** Two members `u` and `u#x` in one tenant. `u` listed the other member's thread, read it as thread `x#<id>`, and deleted it. The path id reaches the read and the write in the post-message handler too (`api/internal/httpapi/assistant_threads.go:283`, `:329`). A member whose subject is `<member>#<thread id>` planted a thread in that member's list. The memory store keys records differently, so the local server cannot show the collision itself.
- **Why P1.** It is a cross-member read, delete and write inside one tenant. The verdict does not depend on whether today's identity connections can issue such a subject.
- **Fix.** The middleware now refuses a token whose subject contains `#`, in every sign-in mode, with 401 and a warning log line. The line quotes the subject, cut to 256 bytes on a character boundary, and the quoting escapes control characters. An access token whose stored owner id contains `#`, issued before this check, is refused the same way. One rule, `store.ValidUserID`, covers every way a user id enters: the token subject, the admin's member requests and the bootstrap file. Invitations already refuse `#` in emails. When no user id contains `#`, the first `#` after a key's prefix ends the user id. So no two users' thread, message, draft, token (F-26) or layout keys can overlap.
- **Rows written before the fix.** The table store's thread, draft and layout reads and lists now keep only rows whose stored user id (and thread, draft or scorecard id) is the one asked for, as the token list already did. Thread and draft deletes and layout overwrites carry the same check in the write's own condition, so a row that is not the caller's stays in place. A row left under a `#` user id is no longer visible to the member whose id is its prefix, and that member cannot change it. No key changes.
- **Not done.** Escaping each key component was considered and not taken. It would change the stored keys of any existing user id that contains the escape character. That user's access tokens would then drop out of listing and revocation, while their hash lookup still let them sign in.
- **Tests.** Three tests drive the real middleware and handlers over the table layout, and each failed before its fix: `TestCraftedSubCannotReachAnotherMembersThreads`, `TestLegacyHashRowsStayWithTheirOwner` (rows seeded directly) and `TestAccessTokenOwnerWithHashIsRefused` (REST and MCP). `TestRejectsSubjectWithKeySeparator` covers the hosted, single-organization and dev sign-in modes and the warning line. `TestRejectedSubjectLogIsBounded` covers the length cap, and `TestRejectedSubjectLogIsReadable` covers a multi-byte cut and control characters. `TestOwnerDeletesAreConditional` and `TestLegacyHashLayoutStaysWithItsOwner` cover the owner checks in deletes and layout writes.
- **Live probe.** Before the fix, the local server answered 200 and 201 to two subjects containing `#`. After it, both got 401, and the server logged one warning per request. A plain subject was unaffected.
- **Residual.** Data written before the fix under a user id containing `#` stays in the table, and its owner can no longer sign in to reach it. This review touched no cloud account, so it did not check the dev table for such items.

### F-06 (P2). Imported record URLs are linked without the https-only check

- **Where.** Record URLs are stored as imported (`api/internal/records/normalize.go:465`) and returned as is. Two places in the web client render them as `<a href={c.url}>`:
  - `web/src/features/scorecard/CellDrawer.tsx:537`
  - `web/src/features/import/StoryPreview.tsx:42`
  Every RCA surface instead uses `safeHref`.
- **Trigger.** An admin-authored import template maps the URL to a file column, and the file carries a hostile URL.
- **What a render showed.**
  - `react-dom` 19.3.0 replaced every `javascript:` form with its blocking stub.
  - `data:`, plain `http:` and userinfo URLs rendered as given.
  - In a headless browser, clicking a `data:text/html` link ran no script.
- **Impact.** No XSS was shown. The gap is an open link to insecure or misleading targets.
- **Fix.** Pass both anchors through `safeHref`, and filter the URL server-side with the shared https validator.

### F-07 (P2). Import expansion is not bounded by file size

- **Where.** `api/internal/records/table.go:91,195` pads every row to the header width, up to 500 columns. `api/internal/records/normalize.go:380-436` splits a separator-delimited subject cell into one row per part, and the row cap does not apply after the split.
- **Trigger.** Confirmed by throwaway tests:
  - A 406 KB CSV used about 1.5 GB of heap.
  - One 7.9 MB cell produced 1,000,000 rows and about 4 GB of allocation.
  An admin can repeat this by calling inspect or preview.
- **Fix.** Count rows after the split, cap the parts per cell, and cap or lazily pad the total cells.

### F-08 (P2). The upload size limit is not signed

- **Where.** `PresignPut` in `api/internal/objects`. The signed upload URL covers `content-type` and `host`, not the length.
- **Trigger.** A throwaway test printed the signed headers. An admin can store objects far beyond 20 MB with a valid upload URL, which is reusable for 15 minutes. The read path still rejects anything over 20 MB, so memory is safe.
- **Fix.** Take the size in the create-upload request, reject anything over the limit, and sign the content length.

### F-09 (P2). A stored `where` condition is parsed before its length cap

- **Where.** `api/internal/records/cond.go:72-76,138-142` parse the condition before the cap at `:202`. A draft scorecard version stores its content as sent.
- **Trigger.** Confirmed by throwaway tests. 200,000 `(` took 1.3 s to parse, and 250,000 overflowed the stack under a reduced stack limit. An admin stores the condition in a draft, and any member's `view?restate=<draft>` request then pays the cost.
- **Fix.** Check length and nesting depth before parsing, and validate conditions when a version is saved.

### F-10 (P2). No cap on assistant turns in flight

- **Where.** `api/internal/httpapi/assistant_threads.go:311` blocks only a second pending turn per thread. A user may hold 50 threads, and each turn may run 90 s with 8 tool rounds.
- **Impact.** One member can keep about 50 turns queued and starve the shared worker.
- **Fix.** Cap pending turns per user, and set reserved concurrency for the worker.

### F-11 (P3, accepted and tracked). `kin-openapi` CVE-2026-142245

- **Advisory.** The upgrade to v0.153.0 cleared the advisories in v0.142.0, which scored up to CVSS 9.1. The dependency service still reports CVE-2026-142245 (CVSS 7.4) for v0.153.0. It gives only the id and score, and this review did not read the advisory text. The flaw is reported to sit in the `openapi3filter` and router packages.
- **Reachability.** The build graph (`go list -deps ./...`) holds only `kin-openapi/openapi3` and its internal `nodeindex`. Nothing imports the filter or router packages. The only input `openapi3` ever sees is the API spec embedded in the binary. `GetSpec` (`api/internal/httpapi/gen.go:15827`) parses it at startup for the MCP tool catalog, and its loader resolves references only inside that embedded spec. No request data reaches the library, whichever package the flaw is in.
- **Scanner.** The Go vulnerability database has no entry for this CVE, so `govulncheck` says nothing about it either way.
- **Why P3.** No path reaches the affected packages, the same reasoning as F-24.
- **Disposition.** Accepted, with a tracking bug so the next release that fixes it gets picked up.

### F-12 (P2). Client library advisories

| Package | Version | Advisories | Upgrade the dependency service recommends |
| --- | --- | --- | --- |
| `react-dom` | 19.3.0 | Vendor advisory, CVSS 9.2, CWE-130 (length field mismatch) | 19.3.1, no breaking changes |
| `react-router` | 7.18.4 | Vendor advisories, CVSS 9.1 with CWE-502 (deserialization), and 7.5 with CWE-400 (resource exhaustion) | 7.18.5, no breaking changes |

- **Why P2.** The full advisory text could not be read during this review, so reachability is inferred, not shown. Length-field and deserialization flaws in these packages usually sit in server rendering and server data loading. This app renders only in the browser: no `react-dom/server`, and a browser data router with no loaders or actions. A P1 needs a concrete trigger, and none was found.
- **Not shipped.** `image-size` 1.2.1 (CVE-2025-71329 and CVE-2025-71330, CVSS 7.5 each) comes in through `pptxgenjs` 4.0.1. The `pptxgenjs` browser build maps `image-size` out, so the shipped bundle does not include it.
- **Recommendation.** Move `react-dom` and `react-router` to the recommended versions in a dedicated change, with `react` alongside `react-dom` and the full test gates, before the close.

### F-13 (P2). Load balancer ingress is wider than VPN-only

- **What.** The infrastructure code lets the internal load balancer accept traffic from more of the internal network than the VPN. The deployment's design calls for VPN-only ingress. Authentication still applies. The detail is in the private review notes.
- **Not checked.** The VPN's own client range and routing were not reviewed.
- **Fix.** Restrict ingress to the VPN client range, with a narrow separate rule for any health check source.

### F-14 (P3). Token and membership hygiene

- **Store query per bogus token.** Any bearer value that starts with the token prefix costs a store lookup by hash (`api/internal/auth/middleware.go:134`, `api/internal/auth/pat.go:50`), with no length or character check first. Invalid web session tokens cost no store read.
- **No token id in audit entries.** Audit entries do not record which access token made a change.
- **One-time secret caching.** The response that carries the one-time token secret has no `Cache-Control: no-store`.
- **Expired tokens.** Expired tokens are never purged.
- **Races.** The 10-token cap and the last-admin guard check, then write, so concurrent requests can pass both.

### F-15 (P3). MCP tool list and docs

- **Deny-list.** A new API operation becomes an MCP tool by default (`api/internal/mcp/catalog.go:80`). A test that classifies every operation, with a reason for each exclusion, would have caught F-03.
- **Model key spend.** `draft_report_summary`, `create_assistant_thread` and `post_assistant_message` stay MCP tools and run on the user's model key. That conflicts with the stated reason for excluding the metric summary drafts.
- **Doc drift.** `docs/mcp.md` has drifted from the code:
  - It omits several exclusions.
  - Its structured-result size does not match the code's combined result budget (`api/internal/mcp/server.go:38`).
  - It promises that member removal revokes tokens (F-02).

### F-16 (P3). Assistant hardening

- **Link rewrite.** The server-side rewrite leaves `javascript:` and `data:` in reference definitions nested in block quotes (`api/internal/assistant/links.go:30`, `:122`). The web renderer shows them as plain text.
- **Host allowlist source.** Allowed link hosts come from any URL-named field in a tool result. They should come only from known record and incident fields.
- **Key fallback.** The API falls back to a local sealing key when no cloud key id is set, with no production guard (`api/cmd/api/main.go:280`).
- **Input caps.** A thread's metric key has no length cap.
- **Prompt hygiene.** The tenant name goes into prompts unfiltered.
- **Duplicate delivery.** Two deliveries of one turn both call the provider.
- **Queue messages.** Turn queue messages are not signed, so the worker trusts the tenant and user they name. The worker re-checks membership and ownership, so a forged message can only run an existing pending turn.

### F-17 (P3). Id hygiene in store keys

- **Scorecard ids.** A scorecard id containing `#` can match a version item of the same tenant (`api/internal/httpapi/methodology.go:113`). This causes key confusion inside one tenant. There is no cross-tenant path.
- **Unit and item ids.** Org unit ids and tracked item ids are not disjoint, and the unit wins on lookup.
- **Thread and draft ids.** Ids from the path are not validated. Since the F-05 fix, such an id reaches only the caller's own keys.

### F-18 (P3). URL and export hygiene

- **`httpsOnly`.** `httpsOnly` (`api/internal/httpapi/rca_explain.go:1591`) checks only the prefix. It keeps whitespace, empty hosts and unbounded length, which the write validator rejects. Userinfo rejection is already tracked by OPVSAM-20.
- **CSV formula guard.** The CSV export formula guard misses a leading tab or carriage return (`web/src/features/scorecard/exports.ts:21-25`).

### F-19 (P3). HTTP header hygiene

- **API-only mode.** It returns before the security headers are set (`api/cmd/api/main.go:369-371`).
- **Caching.** REST responses under `/v1` carry no `Cache-Control`. MCP and health check responses do send `no-store`.
- **CSP.** The content security policy allows inline styles and has no explicit `object-src 'none'`.

### F-20 (P3). Dev server guard

The dev server allows dev sign-in against a real table on a non-loopback address and only warns. The deployment never runs the dev server.

### F-21 (P3). Tenant-isolation test gaps

- **Store suite.** It lacks a second-tenant check for report revisions. Report summaries have one.
- **HTTP tests.** Cross-tenant tests exist for scorecard view, entry and history (`TestCrossTenantScorecard`), record contributions and record-type values, org units and imports. They are missing for layouts, reports, metric summaries, attribution and import templates. The live probe below covered these by hand.

### F-22 (P3). Infrastructure least privilege

Least-privilege hardening of the infrastructure roles and policies. The details are tracked privately.

### F-23 to F-26

- **F-23 (P3, filed).** `vite` 8.3.4 has an advisory (CVSS 9.1, CWE-116). It runs as the local dev server and builds the bundle, but none of its code ships in the bundle. 8.3.7 is recommended.
- **F-24 (P3, accepted).** The module-level `openpgp` advisory in `golang.org/x/crypto` v0.58.0 does not apply, because the build imports only `pbkdf2` from that module.
- **F-25 (P3, accepted).** The `react` 19.3.0 advisory scores 2.1, covers every version up to 19.3.1, and has no fixed version yet.
- **F-26 (P3, fixed with F-05).** The token and layout sort keys use the same user-id pattern as F-05. The F-05 fix keeps `#` out of every user id, which closes these too. The token list also filters by user id.

## What was checked and held

- **Sign-in.**
  - The deployed function refuses any sign-in mode other than the hosted identity provider (`api/cmd/api/main.go:141`).
  - Web session tokens are pinned to RS256 and need issuer, audience, expiry and subject, with 60 s of clock skew.
  - Tokens with `alg: none`, HS256-with-RSA-key, a wrong audience, a wrong issuer or an unknown key id are rejected.
- **Tenant derivation.** The tenant comes only from the verified organization claim, the single-tenant configuration, or the access token's own record. No header, path, query or body value can choose it.
- **Single-tenant sign-in.**
  - Each trusted subject prefix must end in `|`, so a prefix cannot match the start of another connection's name (`api/internal/auth/singleorg.go:49`).
  - The tenant is fixed by configuration, and every web session token is re-checked against the trusted prefixes.
  - Bootstrap admins apply only on a person's first sign-in, and a pending invite takes precedence over them.
  - A trusted connection's email counts as verified. That rests on the identity provider not letting people set their own email, which this review did not check.
- **Cross-tenant isolation.**
  - Every store key starts with the tenant id, and every handler passes the tenant from the principal.
  - Live probe: an operator token created a second tenant (201). That tenant's admin then requested 20 of the demo tenant's objects by id and got 404 on every one. The objects covered views, entry, history, reports, attribution, summaries, record contributions, record values, layouts, org units, items, members, tokens, imports and data writes. The admin's scorecard list was empty. The demo tenant was unchanged afterwards (26 of 26 checks passed).
- **Roles.** All 80 routes were tabulated, and every write handler checks a role (admin, method admin, summary admin or override admin) or checks per-row access.
- **Operators.** An operator needs an explicit membership for tenant access, and an access token is never an operator.
- **Access tokens.**
  - Each token carries 256 random bits, and only its SHA-256 hash is stored.
  - Lookup is by hash. Expiry, revocation, role changes and the tenant are checked on every request, with no cache.
  - Live probe: a revoked token got 401 on the next REST and MCP request. A token could not create a token (403). Listing returned neither the secret nor the hash.
  - Since the F-03 and F-04 fixes, a token cannot grant roles, create tenants, or change the assistant settings or its owner's key.
- **MCP endpoint.**
  - It sits behind the same authentication as the API.
  - The body limit is 4 MiB, batches are refused, and only declared path and query arguments are forwarded.
- **Assistant credentials.**
  - Keys are sealed with the context `{tenant, user, purpose: assistant-credential}` on both seal and open.
  - Settings return only `configured`, `last4` and the update time. No log line carries a key.
  - Provider errors are redacted, and provider redirects are not followed.
- **Assistant worker and tools.**
  - The worker re-reads the tenant, membership and key for each turn.
  - The model's tools are 22 read-only calls plus help. Writes, members, tokens, audit and operator paths are refused, and the tools run as the asking user.
  - Untrusted titles and notes reach the model only as tool results, marked as data.
- **Answer links.** The web renderer drops raw HTML and images, and allows links only to hosts named in the turn's tool results.
- **RCA links.**
  - Live probe: the server rejected 11 hostile URLs with 400. They were `javascript:` in three spellings, `data:`, `vbscript:`, plain `http:`, userinfo, a bidi override, an empty host, a space in the host, and a protocol-relative URL.
  - Markup in titles is stored as text, and every RCA surface renders links through `safeHref`.
- **Web sinks.** The client has no `dangerouslySetInnerHTML`, `innerHTML` or `document.write`. SVG and PDF exports escape their text.
- **Slide export.** Links in the slide export pass through `safeHref`, so only https URLs become hyperlinks (`web/src/features/scorecard/report/pptx.ts:199`). Other URLs are written as plain text.
- **Uploads.**
  - Object keys are built on the server under the caller's tenant, and the content type is signed.
  - Signed URLs expire after 15 minutes.
  - There is no download URL a caller can mint for another tenant's object.
- **Spreadsheet parsing.** Each part is limited to 20 MB, each workbook to 200 MB and 3M cells. Path traversal and duplicate entries are rejected, and no XML entities are expanded.
- **Formulas and conditions.** Both use AST allow-lists, and their environments hold only referenced fields. Formulas have a size cap and a depth cap. Conditions have a 1,000-character cap but no depth cap, and two paths check that cap only after parsing (F-09).
- **CORS, CSP and errors.**
  - CORS allows one exact origin and sends no credentials header.
  - The CSP restricts scripts to the app's own origin and forbids framing. HSTS, `nosniff` and a referrer policy are set.
  - Internal errors return generic text.
- **Infrastructure (generic).**
  - The load balancer is internal-only, drops invalid headers, and offers only TLS 1.2 or later.
  - Every role the deploy pipeline creates carries a permissions boundary. The pipeline cannot create public load balancers or function URLs, and cannot read tenant data, uploads or queue messages directly.
  - Data at rest uses a customer-managed key with rotation and point-in-time recovery.
  - The upload bucket blocks all public access and denies plain-HTTP requests.

## What was not checked

- The hosted identity provider's tenant configuration: connections, MFA, token lifetimes, whether email verification can be self-asserted, and who can hold the operator permission.
- The live dev deployment itself. All probes ran against a local server built from the same code.
- The network and VPN configuration behind the load balancer, the deploy environment's approval rules, and account-wide controls such as audit trails and threat detection.
- The full text of the vendor advisories in F-12, and the internals of the slide and PDF libraries.
- The legacy spreadsheet adapter's parsing beyond its loop bounds, and the import planner's business rules.
- Rate limiting in front of the API, and the function memory and concurrency settings, which bound F-07, F-09 and F-10.

## Supply chain

- **Go.** Every direct module was checked against the dependency service. Only `kin-openapi` has an open advisory (F-11). The vulnerability scanner `govulncheck` v1.10.0 reports no called vulnerable symbol. Its one module-level advisory is F-24, and its database has no entry for the F-11 CVE.
- **npm.** `npm audit` against the configured registry flags 85 packages, through 50 distinct advisories, 34 of them critical. Most are in dev-only tooling, such as the linter, the test runner, the dev server and the spec generator. Every direct dependency was also checked against the dependency service. The shipped packages with advisories are in F-12 and F-25, and the build tool is F-23.
- **Findings service.** The organization's findings service has no record of this application.

## Reproducing the live probes

The probes ran against `go run ./cmd/devserver -seed demo -auth dev` on a loopback address. They covered:

- the access token lifecycle (create, use, the token-creates-token guard, listing, MCP `invite_member`, revoke, reuse);
- cross-tenant requests from a second tenant that an operator token creates on a fresh server;
- hostile RCA link URLs;
- sign-in subjects containing `#`, before and after the F-05 fix;
- role grants and key changes with an access token over REST and MCP, after the F-03 and F-04 fixes.

The cross-tenant and RCA link probes print a pass or fail line per request. The token lifecycle, subject and grant probes print each request with its status. The F-06 render check ran the cell drawer under the test runner and in a headless browser. The transcripts are kept with the review record, outside this repository.
