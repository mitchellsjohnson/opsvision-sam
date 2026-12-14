# Admin guide

This guide is for people with the **Admin** role. It covers setting up your
organization, loading and entering data, running the monthly close, and
publishing the report. If you only read scorecards, see the
[viewer guide](viewer-guide.md). The same topics are available to SAM, the
in-app guide, so you can also ask it questions as you work.

The examples use made-up names, such as `tracker.example` for an issue tracker
and `oncall.example` for an incident tool. Steps that depend on your own
systems belong in your deployment's private notes, not here.

## Contents

- [Roles](#roles)
- [Org and items](#org-and-items)
- [Members](#members)
- [Methodology versions and publishing](#methodology-versions-and-publishing)
- [Importing data](#importing-data)
- [Record types and templates](#record-types-and-templates)
- [Entering data](#entering-data)
- [The close board, owners and due dates](#the-close-board-owners-and-due-dates)
- [Tasks: the work list](#tasks-the-work-list)
- [Locking a month](#locking-a-month)
- [Close reminders](#close-reminders)
- [Comments and @mentions](#comments-and-mentions)
- [Exec summaries and the publish gate](#exec-summaries-and-the-publish-gate)
- [The Report and downloads](#the-report-and-downloads)
- [API tokens and MCP](#api-tokens-and-mcp)
- [Ask SAM settings](#ask-sam-settings)

## Roles

Every member is an **Admin**, a **Contributor** or a **Viewer**. A membership
can also be limited to some org units, some metrics, or both. An empty list
means everything.

| | Admin | Contributor | Viewer |
|---|:--:|:--:|:--:|
| Read scorecards | everything | everything | inside their scope |
| Enter data and import from Excel | everywhere | inside their scope | no |
| Enter derived measures, override a result | yes | no | no |
| Change a locked month | yes | no | no |
| Lock or unlock a month, publish, write exec summaries | yes | no | no |
| Open the **Admin** pages | yes | no | no |
| Comment, make access tokens, save an Ask SAM key | yes | yes | yes |

Admin pages are in the left navigation under **Admin**: Org, Items, Members,
Close & owners, Methodology, Import, Record types, Templates, Notifications
and Ask SAM settings. Someone without the role who opens one sees "Only admins
can open this page."

## Org and items

**Admin → Org** (the page title is "Org structure") has three parts.

- **Hierarchy levels.** Name the levels of your organization, shallowest
  first, for example Company, Division, Team. Use **Add level**, reorder with
  the up and down buttons, then **Save levels**. A level's ID cannot change
  once saved, and a level that a unit uses cannot be removed.
- **Units.** Use **Add unit** to give a unit a name, an ID, a level, a parent
  and source keys. Source keys are the names the unit goes by in source
  systems, separated by commas; imports use them to match rows to the unit.
  Each unit in the tree has **Edit**, **Move…** and **Retire**.
- **Structure over time.** Pick a month in **Show structure as of** to see
  the organization as it was then.

**Move…** re-parents a unit from an *effective month*. Everything below the
unit moves with it, earlier months keep the old structure, and a preview shows
the result before you save. A unit can have one move per month, and the new
parent must be at a shallower level. **Retire** removes a unit from a month
onward; its earlier months and its data are kept. Move or retire a unit's
children first.

**Admin → Items** tracks things that are not org units, such as services or
vendors. Kinds are yours to define: **Add kind** (for example "Service"), then
**Add item** under it. An item has a name, an ID, an optional org unit it is
attached to, and source keys. Items have no effective dates; the org unit
attachment is the current one.

## Members

**Admin → Members** lists everyone. Use **Invite member** with an email, a
role (Viewer by default) and an optional scope. The person gets that role and
scope when they first sign in with that address. Change a role from the table;
it saves at once. **Edit scope** limits a person to some org units (and the
units below them) and some metrics.

Scope narrows what a viewer reads and what a contributor writes. It does not
narrow a contributor's reading. An organization must keep at least one admin.

## Methodology versions and publishing

The methodology is the set of categories, measures and metrics (formulas,
status rules, targets) that a scorecard uses. It is kept in versions.

**Admin → Methodology** lists a scorecard's versions with their status and
effective month. The statuses are Draft, Published and Superseded. (An "In
review" label exists, but nothing sets it today.) Published and superseded
versions are read only.

1. Choose **New draft from…**, name it, and start from a version or from an
   empty draft. Nothing changes for scorecards until you publish.
2. Edit categories, measures and metrics. Use **Add measures from records** to
   derive a measure from a record type (see
   [Record types](#record-types-and-templates)). **Save draft**, then
   **Validate**.
3. Open **Changes** and pick **Compare against** to see what was added,
   removed or changed.
4. **Publish…** and choose the **Effective month**: the first month
   scorecards use this version. Earlier months keep the version in force then,
   and the previous version becomes Superseded. After a publish, values
   derived from records in open months are recalculated, and locked months are
   left alone.

You can only publish a saved draft. To change a published version, create a
new draft from it. Anyone can view a scorecard under another version with
**View under methodology…** in the scorecard's view options; that is a view
only and changes nothing stored.

## Importing data

**Admin → Import** has two tabs.

### Records

Records are rows from a tracker, such as defects, epics or incidents exported
from `tracker.example` or `oncall.example`.

1. On the **Records** tab, drop one or more `.csv` or `.xlsx` files (up to
   20 MB each) or use **Choose files**.
2. If a saved template recognizes the file, it says "Set up as your <name>"
   and shows a preview. Set **As of** to the date of the export; records count
   up to it.
3. If it does not, choose **Set up this file** and follow the
   [setup wizard](#the-setup-wizard) once. Every later upload goes straight to
   the preview.
4. Read the preview. Answer any questions it asks, such as which org unit or
   item a product or team value means, or what a new status means. The answers
   are remembered in the template.
5. **Apply.** Nothing is stored until you do. Files apply one at a time, and a
   preview cannot be applied twice.

The preview counts new, changed, unchanged, skipped and unmatched records. A
record is identified by its source and its ID, and each upload is a snapshot
with an as-of date. See the in-app topic "Imports and duplicates" for the
rules. Months that are locked are skipped and listed as waiting.

### Legacy workbook

For a workbook in an older layout (`.xlsx`). Upload it, **Parse** it with a
template (a JSON mapping you edit under the **Templates** section of the tab),
review the findings and sample changes, then **Apply…**. An import can be
applied only once, and only when there are no error findings.

### The setup wizard

**Set up this export** has six steps: File type, Columns, Values, Products and
teams, Calculate and Preview. It guesses what it can from the file.

- **File type.** Choose an existing record type or **A new type**. Tick
  "This file lists every item, not only recent changes" for full exports, so
  that open records missing from a later upload can be marked cancelled.
- **Columns.** Map ID, Product or team and Created (required), plus Title,
  Type, Priority, Status, Due date, Completed and more.
- **Values.** Say what priorities and statuses mean (open, done, cancelled),
  and whether ambiguous dates are day-first or month-first.
- **Calculate.** Pick the scorecard whose draft methodology gets the
  calculations.
- **Preview.** Name the setup and **Apply**. Afterwards use **Publish now** to
  start the new calculations.

When the file looks like incidents (an ID column plus both a start and an end
column, such as "started at" and "resolved at"), the type step offers **Use the
incident preset**. It creates an Incident type, described below.

## Record types and templates

**Admin → Record types** defines the kinds of records you import.

- **Add standard types** creates the missing ones of Defect (priorities P1 to
  P4 and a "Customer ticket" yes-or-no field), Epic and Concept.
- **Add incident type** creates **Incident**, with priorities SEV1 to SEV4 and
  the fields Started, Ended, Minutes down and Impact (%). Impact must be above
  0 and at most 100, and defaults to 100. It is offered once; the button is
  disabled when an incident type exists.
- **Add record type** makes your own, with a name and an ID (lowercase letters,
  digits and `_`; it cannot change later).

Open a type to edit its priorities (highest first), custom fields (text,
number, yes or no, date, date and time), and **Tracked from**: for each source
system, the first month values derived from its records are calculated.
Earlier months keep the numbers that were typed or imported.

**Explains** links a type's records to a metric so that **Why?** can show
them. Mode **Downtime** counts the records' minutes against the metric's gap
and needs start and end times or minutes down. Mode **List** only lists the
records. Explaining changes no value.

**Admin → Templates** lists the saved records templates. **Edit mapping**
reopens the wizard on the columns step. **Advanced JSON** shows a settings
form above the raw JSON:

| Field | Meaning |
|---|---|
| **Time zone** (`timeZone`) | An IANA name such as `America/New_York`. Dates and times written without an offset are read in this zone. Empty means UTC. `Local` is not accepted. |
| **Separator for subjectKey** | The text that splits one cell into several org units or items (a comma, say). The row becomes one record per listed subject. Shown only when `subjectKey` is mapped. |
| **Separator for priorDueDates** | The text that splits earlier due dates in one cell. Shown only when that field is mapped. |
| **Unit** (per number field) | `s`, `min` or `h`. Values are converted to minutes. The default is minutes. |

In the JSON, each field takes one source: a `column`, a `constant`, or a
`template` with `{Column}` placeholders. A mapping can add a `map` to
translate raw values (with `*` as the fallback), a `default` for empty cells,
`dateFormats`, a `separator`, and a `transform` for custom fields. `skipRows`
drops rows whose column holds a listed value. `externalId`, `subjectKey`,
`state` and `createdAt` are required.

## Entering data

Open **Enter data** from the left navigation. Pick the scorecard, and the
month from the period picker (quarterly and yearly metrics are entered in the
last month of their period).

- Type a value, or paste tab-separated cells from a spreadsheet. `84%`, `1,234`,
  `$10k` and `n/a` are understood.
- Use Enter and Shift+Enter or the arrow keys to move between rows. Escape
  restores the saved value of a row.
- A not-applicable row needs a reason (up to 200 characters). A row cannot
  hold both a value and a reason.
- The **Preview** column shows the recomputed result and status as you type.
- **Save changes** saves everything at once (up to 500 values). If someone else
  changed a value meanwhile, choose **Use theirs** or **Keep mine**.
  **Discard changes** drops your edits.
- A badge shows whether a derived measure is "From records" or "Typed". **Use
  records** clears a typed value so the records count again. Only admins enter
  derived measures.

**Import from Excel** opens a dialog. **Download template** gives a sheet for
one metric and one fiscal year with the rows you can edit, filled with saved
values. Fill it in and upload it (or the scorecard workbook, up to 20 MB). The
preview lists the changes to the selected month, problems, skipped cells and
differences in other months, which are never written. **Apply** writes the
selected month only, as one change.

Admins can override a cell from the cell drawer on the Table, with **Override
this result**. The computed value stays beside the override. Year-to-date
cells cannot be overridden.

## The close board, owners and due dates

**Admin → Close & owners** says who enters each metric's monthly data and when
it is due.

- **Assign owners** sets or clears the owner of many metrics at once, by
  category and org unit. Without a unit it sets each metric's default owner.
  With one, the owner applies to that unit and the units below it.
- **Default due date** is a number of business days (Monday to Friday, holidays
  not skipped) after month end, from 1 to 25, or none. Each metric can use the
  default or its own. **Save due dates.**

Everyone then sees owners and due dates on **Close** in each scorecard's
navigation. The close board lists, for one month, every expected value as
Missing, Late, Received, Overridden or Not applicable, with a count and a
filter by owner. It also lists exec summaries still needed. Contributors see
their own items first.

## Tasks: the work list

**Tasks** in a scorecard's navigation lists what still needs doing for one
month, worked out from the scorecard as it is now. Nothing is stored: a task
clears by itself on the next refresh once its work is done. The badge on the tab
counts the open tasks of the month on screen. Tasks come most urgent first:
overdue ones, then by kind.

- **Missing data.** Each expected number that is missing or late, the rows of
  the close board. **Enter data** opens the cell. Late means past its due date.
  Numbers derived from records are not entered, so they are covered by uploads.
- **Uploads.** A saved records import template that feeds a number due this
  month and has no upload as of the month's last day or later. It is overdue
  once the numbers it feeds pass their due date. **Import** opens the import
  page. Workbook templates are not tracked, because the system does not record
  which month a workbook upload covered.
- **Explanations.** A Yellow or Red result with neither a written exec summary
  nor a comment thread (resolving the thread does not bring the task back), and
  any written exec summary that went stale because the numbers changed. A comment thread explains a result but does not
  replace a stale summary. By default these are company-level results. Turn on
  **Include org unit results** to add Yellow and Red cells of org units, each
  explained by a comment thread on the cell. They are overdue once the metric's
  due date has passed.
- **Comment threads.** Every open thread assigned to someone, with its due date;
  overdue when that date has passed. Resolving the thread clears it.

A locked month has no missing data or upload tasks, because it takes no more
edits or imports. Assigned threads, unwritten exec summaries and the publish
prompts still show, since publishing waits for the summaries.

- **Close and publish.** Once no data, upload or explanation task is open, a
  prompt to lock the month, then to publish the Report, or to publish it again
  when a notice reads "Data revised since publication". Publishing waits for
  every required exec summary to be written, because a comment thread does not
  satisfy the publish gate. Months that have not begun have none.

Admins see all tasks and filter by owner (**Everyone**, **Assigned to me**,
**Unassigned**, or one member) and by kind. Contributors see the tasks
assigned to them and can filter by kind. Viewers have no Tasks tab. The same
list is available to tools as `get_work_list` and over the API at
`GET /scorecards/{sc}/work-list`.

## Locking a month

On the **Report**, admins have **Lock month** and **Unlock month**. Locking
asks for an optional reason (up to 280 characters), shown to everyone who
opens the month. While a month is locked:

- Contributors cannot change it by entry, Excel import or API. Their rows are
  read only.
- Admins can still change it; each change is recorded as a revision.
- Recalculation leaves it alone: a records upload or a methodology publish
  does not change its derived values until you unlock and recalculate.

A quarter, half or year counts as locked when its last month is. Locking is
separate from publishing and both are recorded in the audit log.

## Close reminders

**Admin → Notifications** explains and configures reminders. Owners are
reminded by email before, on and after the due date of each number they still
owe. A locked month sends none.

- A reminder goes to each owner who has signed in and has an email address, one
  message per due date and stage. The stages are the business day before the
  due date, the due date, and the five business days after it.
- Email needs the deployment's mail settings; see
  [environment.md](deploy/environment.md).
- **Slack (optional).** Paste a Slack incoming webhook URL (it looks like
  `https://hooks.slack.com/services/…`) and choose **Save webhook**, and the
  same reminders are also posted to that channel. **Send test message** checks
  it, and **Remove webhook** goes back to email only. The URL is stored
  encrypted and never shown again; only its host and last characters are.
  Webhooks can only be managed in the web app, not by a token.

## Comments and @mentions

Anyone who can read a thing can comment on it. See
[Comments and @mentions](viewer-guide.md#comments-and-mentions) in the viewer
guide for how they work. As an admin, you also see assignments, and mentioned
people and assignees are notified by email, and in Slack when a webhook is
saved. Comments are written in the web app only; tokens and MCP clients can
read threads but not write them.

## Exec summaries and the publish gate

An **exec summary** is one or two sentences for each metric that is not
perfect in a month, with up to 25 links. Only admins write them, edit them or
delete them.

- Find what is missing on **Exec summaries** in the scorecard navigation. A red
  count shows how many are needed. Filter by Needed, To review or Written, and
  use **Copy reminder** to share the list.
- Open **Why?** on a cell and choose **Write exec summary**. **Draft with SAM**
  suggests text from the attribution; nothing is saved until you choose **Use
  this draft** and save.
- A summary is **stale** when the value, status or incidents changed since it
  was written. It still counts as written. **Still accurate** clears the flag.
- **The gate:** a month cannot be published while any required summary is
  missing. The Report's **Publish** button says how many are needed, and lists
  the missing ones with a **Write** link.

## The Report and downloads

The **Report** is one month of a scorecard at company scope.

- Write the **Summary** and **Save summary**. Saves check the version you
  loaded, so two admins cannot overwrite each other. **Draft with SAM** writes
  a private draft you can use, edit or discard.
- **Publish** freezes the report, with the summary and exec summaries as they
  are, as the next numbered revision. Opening the month shows the latest
  published revision; **View live** shows current data. When live data has
  moved since, the report lists the cells that changed under "Data revised
  since publication". Publish again to make a new revision.
- **Report history** lists the months and whether each is published or live.
- **Download PDF**, **Download PPTX** and **Download Excel** build the file for
  the month shown. In the PDF, `https` links in exec summaries are clickable,
  and an appendix lists every link. The PowerPoint link titles are clickable
  the same way. The Excel file has sheets Summary, Metrics, Table, and Notes and
  Exec summaries when present. Members see the report filtered to their scope.

The Table has its own **Download Excel**; see the
[viewer guide](viewer-guide.md#the-table).

## API tokens and MCP

Open **My settings → Access tokens** (from the account menu) and choose
**Create token**. A token acts as you, with your role and scope, from scripts
and MCP clients. You can have 10 active tokens, each lasting 7 to 365 days
(90 by default). The secret starts `ovs_pat_` and is shown once, with a ready
client configuration; copy it then and keep it like a password. **Revoke**
stops it at once.

**Limited to.** To make an ingestion token that can only load data, fill in
either or both optional fields when you create it:

- **Measures:** measure keys, separated by commas.
- **Org units:** org unit IDs, separated by commas. The token may write those
  units and the units below them.

The token can then write only values that match both lists; any other write
gets 403. Leave a field empty for no limit on it. The limit applies to data
writes. Reads, and everything your role allows, work as usual. The list shows
the limit in the **Limited to** column. Tokens can be created only in the web
app.

For MCP clients, setup, tools and limits, see [docs/mcp.md](mcp.md).

## Ask SAM settings

**Admin → Ask SAM settings** controls SAM for the organization.

- **Let members use Ask SAM** turns it on or off. It is on by default.
- **Model** is `claude-haiku-5-5` (the default, faster and lower cost),
  `claude-sonnet-5-5` (stronger, costs more) or **Another model** with its ID.
- Each member saves their own Claude API key in **My settings → Ask SAM key**,
  and their key pays for their answers. Keys are stored encrypted and never
  shown again. If the deployment has no encryption key set, saving a key fails
  and SAM is unavailable; see the [README](../README.md#stack).
