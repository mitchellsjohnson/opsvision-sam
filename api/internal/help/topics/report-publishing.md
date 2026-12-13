---
id: report-publishing
title: Report publishing
keywords: report monthly publish published summary revision facts export download pdf pptx powerpoint excel xlsx link history company
---
The **monthly report** is one month of a scorecard at company scope. It shows short facts (metrics that turned to the worst status this month, a first best status after a run of months, metrics not reported), what needs attention, values by category, and a written summary.

- Admins write the summary. Saves are checked against the last version loaded, so two people cannot silently overwrite each other.
- An admin can ask SAM to **draft** the summary. SAM reads the live company report (its facts, what needs attention, and the values by category) with the admin's own Claude key and writes a few sentences from those numbers only. The draft is private to that admin, kept for 24 hours, and never saved as the summary until the admin reviews it and saves.
- An admin **publishes** a month. That freezes the report, with the summary saved at the time, as revision 1, then 2, and so on. Publishing does not lock the month's data; an admin locks a month separately so that only admins can change it (see live and locked periods).
- Opening a month shows its latest published revision, or the live report when none is published. Earlier revisions and the live report stay available. A published revision whose numbers no longer match the live data is marked as revised, with the changed cells listed.
- Each member sees the report filtered to their own access scope.
- **Report history** lists each month and whether it is published or live. **View live** compares a published month with current data.
- The report can be downloaded as PDF (**Download PDF**), PowerPoint (**Download PPTX**) or Excel (**Download Excel**). It is the month and revision on screen, and any member can download it. In the PDF, https links from exec summaries are clickable and an appendix lists every link; the PowerPoint file does the same with link titles. The Excel file has sheets Summary, Metrics and Table, plus Notes and Exec summaries when there are some.
- The Table has its own **Download Excel**, which saves the columns, expanded rows and filter shown.

The summary is the admin's words. Facts and values come from the data.
