---
id: live-and-locked-periods
title: Live and locked periods
keywords: lock locked unlock live frozen published snapshot revised revision change after month closed admin
---
Every scorecard value is **live**: it is computed when you look, from the data, methodology and org structure stored now. A late import, a corrected entry or an override can change any open month, including past ones.

An admin can **lock** a month of a scorecard, with an optional reason, and unlock it again. Every member can see which months are locked. While a month is locked:

- Only admins can change its data. A contributor's save, Excel import or API call that would write the month is refused, and nothing in it is saved. The rows show as read only, and Import from Excel is not offered on the month. A contributor's downloaded sheet leaves out locked months. An import preview skips, with the reason `locked`, every value of a locked month the contributor can see, including one outside their write scope, and a value for another month that falls in a locked month is skipped the same way instead of being listed among the differences in other months.
- A quarter, half or fiscal year counts as locked when its last month is locked.
- An admin's change is saved and recorded in the audit log as a revision of the locked month.
- Automatic recalculation leaves the month alone. A records upload or a methodology publish does not change its derived values; the record import preview lists those changes as waiting for locked months, and they are made after the month is unlocked and records are recalculated again.
- Overrides stay with admins, as on any month.

Locking and unlocking are recorded in the audit log. Locking a month that is already locked keeps the first lock.

Periods are fiscal: `2026-M10` is the tenth month of fiscal year 2026, and a fiscal year is named for the calendar year it ends in. Quarters (`Q1`–`Q4`), halves (`H1`, `H2`) and years (`FY`) are made of those months. Year-to-date columns run from the first fiscal month through the month named.

Locking is separate from publishing. What does not change is a **published report**. Publishing a month freezes a copy of that month's company report as a numbered revision. Reading it later shows the numbers as published; if the live data has moved since, the report says the data was revised and lists the cells that changed. Publishing again creates the next revision; earlier revisions are kept.

So, to explain why a number differs from what was reported: compare the published revision with the live report for the same month, then look at the history of the cells that changed. An admin's revision of a locked month marks that month's published report as revised in the same way.
