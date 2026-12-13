# Viewer guide

This guide is for people who read scorecards: what the numbers say, why they
moved, and what the monthly report contains. You do not need an admin role for
any of it. To set up or run the program, see the [admin guide](admin-guide.md).
SAM, the in-app guide, can also answer questions about anything below; open it
with the **Ask SAM** button at the top of the page.

## Contents

- [Finding your way](#finding-your-way)
- [Overview](#overview)
- [The status board](#the-status-board)
- [The Table](#the-table)
- [The cell drawer](#the-cell-drawer)
- [Why panels](#why-panels)
- [Comments and @mentions](#comments-and-mentions)
- [The close board](#the-close-board)
- [The Report and Report history](#the-report-and-report-history)
- [Downloads](#downloads)

## Finding your way

Each scorecard has a link in the left navigation. Inside a scorecard, the bar
at the top has five views: **Overview**, **Table**, **Report**, **Exec
summaries** and **Close**. Controls above them apply to all of them:

- **Scope.** One menu per org level, each starting at "All <level>". Choose a
  unit to see it and the units under it. **Clear** returns to the whole
  organization. You can save a scope as your default.
- **Period.** The **Period** button opens a picker: **View by** Month, Quarter,
  Half or Year, a **Fiscal year**, the month or quarter itself, and a **Year to
  date** checkbox. Periods are fiscal: `2026-M10` is the tenth month of fiscal
  year 2026, which is named for the calendar year it ends in.
- **View options.** By default numbers are **As reported**. **View under
  methodology…** shows every column under one chosen methodology version, so
  you can compare months like for like after a definition change. A banner
  reads "Restated under <name>". It changes the view only. The structure
  options **As of each month** and **Today's structure** show each period under
  the organization of its time, or all periods under today's.

You only see the org units and metrics your membership allows. SAM sees the
same.

## Overview

The **Overview** is the page to start from.

- **Health this month** counts metrics by status (Green, Yellow, Red, or your
  organization's own scale), plus "Not reported". Each count shows its change
  against the prior period. Press one to filter the whole page to that status;
  **Show all** removes the filter.
- **Needs attention** lists the metrics in the worst status, with the reason,
  trend and threshold. **Show all N** appears when there are more than shown.
- **Status board** shows the last periods at a glance; see below.
- **Metric tiles**, grouped by category, show the value, status, change, the
  threshold and a chart. **Expand** opens a larger view with the definition and
  a discussion thread.
- **Not reported** lists metrics with no value for the period, and why.
- **Customize layout** lets you hide and reorder tiles for yourself.

A status always has a label or symbol as well as a color. A blank cell has no
status and is not the same as zero.

## The status board

The board, titled for what it shows ("12-month status" for a month view), has
a row per metric and a column per period, plus a **Current** column. The
columns are colored and labeled by status. Each Current cell is a button:
press it (or press Enter on it) to open the [Why panel](#why-panels).

Next to a row you may see the state of its exec summary: "No exec summary yet",
"Needed for <month>" for a metric reported less often, or "Review" when a
written summary may be out of date.

Some metrics are reported only below the scope you are looking at, with no
company value. The board shows the worst status among the units under it, with
a caption such as "worst of 3 segments". Ask SAM about "Worst of N" to learn
more.

## The Table

The **Table** is a grid with a row per metric and subject, grouped by category,
and a column per period. The columns follow your **View by** choice: twelve
months, up to four quarters or two halves, or three fiscal years, with a **YTD**
column if you ticked Year to date. **Earlier** and **Later** move the window.

Above the grid:

- **Expand all** and **Collapse all** open or close the subjects under each
  metric. The arrow on a row opens it alone.
- **Only off track** keeps the rows whose status in the selected period is the
  worst one.
- **Expand** opens the table larger.
- **Download Excel** saves what you see. The file has one sheet named "Table"
  with the scorecard, selected period, scope, filter and export date, then a
  row per metric and subject with each period's value and status, and notes on
  overrides and metrics with no data. It follows the columns shown, the rows
  expanded and the **Only off track** filter, and is named for the scorecard and
  the period. Any member can download it.

Select a cell to open its drawer.

## The cell drawer

The drawer explains one number. It shows:

- **Result** with its status, or "No data" or "Not applicable" with the reason.
- **Components**, **Coverage**, **Target**, **Change** and **Methodology**: how
  the result was calculated and which methodology version applied.
- **Owner** and **Due date** for the data, if the organization uses them.
- Any **override** an admin set, with the computed value beside it.
- **Records** behind a value that is derived from records, and the **History**
  of stored revisions.
- **Why?** for a cell that is not at its best. It closes the drawer and opens
  the Why panel.
- **Discussion**, the comment thread for the cell. Year-to-date cells have none.

## Why panels

**Why?** explains a cell that is not perfect: what it is short by, what counts
against it, and what nothing explains. It opens as a card from the status board,
a tile or the drawer. A card shows, in order:

1. The **exec summary**: one or two sentences, written by an admin, with links.
   If it is missing the card says so, and why it is required. If it may be
   out of date it says that too.
2. **Attribution**: the gap, as a bar, and the evidence.
   - For downtime metrics, incidents counted to the minute at their impact.
     Overlapping incidents are counted once, so the parts never add up to more
     than the downtime reported. What incidents do not explain is shown as "Not
     explained by any incident".
   - For other metrics, the records behind the value: the epics that missed, the
     defects that weigh most, the spend over plan.
   - **Worst contributors**: the units or services that drive the result. Select
     one to drill in.
3. **Open in table** takes you to the records behind it.

An exec summary is a person's explanation. Attribution is computed from the data
and never changes the metric's value. Only admins write exec summaries; the
**Exec summaries** page lists them for the month (each metric, its state, why
it is required) and everyone can read them.

## Comments and @mentions

You can start a discussion in four places, and reply to it:

- **A cell**, in the cell drawer (not for year-to-date cells).
- **A metric**, in the expanded view of a tile.
- **A month**, on the close board.
- **The report** for a month, at the bottom of the Report.

Type in **Start a thread** and choose **Comment**; reply with **Reply**.
Comments are plain text, up to 1000 characters. A thread can be **Resolved**
and **Reopened** by anyone who can read it, and a reply to a resolved thread
reopens it. A thread can be assigned to a member with an optional due date, and
that person is emailed.

**To mention someone**, choose **@ Mention…** and pick a name; it is inserted
as `@Name`. Only active members who can read what the thread is about appear in
the list. Mentioned people are emailed with the comment and a link to the
thread. If your organization has a Slack webhook, one post names the people
notified. Nobody is notified of their own comment. Comments are written in the
web app, and cannot be deleted from it.

## The close board

**Close** shows, for one month, every number expected and where it stands:
Missing, Late, Received, Overridden or Not applicable. It shows the owner, the
due date and how late. Filter by state, or by owner (**My items** and **All
items**). The line above the list gives counts such as "N of M in", and the
banner "Everything expected for <month> is in" appears when nothing is
outstanding. Below it, **Exec summaries** says how many are still needed for
the month's report. Owners reminded of missing numbers are emailed. The **Tasks** tab, the to-do
list for a month, is for admins and contributors; viewers do not see it.

## The Report and Report history

The **Report** is one month at company scope, filtered to your access. It has a
**Summary** written by an admin, then **Needs attention** and the values by
category. A line at the top says whether you are reading:

- **Published on <date>**: a frozen copy. Numbers are as they were when
  published, including the summary and exec summaries.
- **Live data as of <date>**, or **Month to date**: current numbers, when
  nothing is published yet.

Use **View live** to compare a published report with today's data, and **View
published** to go back. If data changed after publication, a notice reads "Data
revised since publication" and lists each changed cell with its old and new
value. A month marked **Locked** can be changed only by admins.

**Report history** lists every month with "Published on <date>" or "Live". Pick
one to open it. Earlier revisions of a month are kept by the system, and
publishing again makes a new revision.

To explain why a number differs from what was reported, compare the published
report with the live one for the same month, then open the cells that changed.

## Downloads

On the Report, **Download PDF**, **Download PPTX** and **Download Excel** (one
**Download** menu on a phone) build a file for the month and revision on screen.
Names are the scorecard name and the period.

- **PDF.** `https` links from exec summaries are clickable, and an appendix
  lists every link with its title.
- **PPTX.** Link titles are clickable the same way, and an appendix table lists
  each metric's value, exec summary and links.
- **Excel.** Sheets for the Summary, the Metrics (with status and what needs
  attention) and the Table, plus Notes and Exec summaries when there are some.

The Table has its own **Download Excel** (see [The Table](#the-table)).
