---
id: close-board-and-reminders
title: Close board, owners and reminders
keywords: close board owner owners due date late missing received reminder reminders email slack webhook notification overdue business days
---
The monthly **close** is the process of getting every expected number in. **Close** in a scorecard's navigation shows one month: each expected value is **Missing**, **Late**, **Received**, **Overridden** or **Not applicable**.

- **Late** means a value is blank and its due date has passed. **Missing** is blank and not yet late. **Received** means every input has a value.
- Admins set owners and due dates in **Admin → Close & owners**. **Assign owners** sets many metrics at once by category and org unit. The default due date is a number of business days (Monday to Friday, holidays not skipped) after month end, from 1 to 25, or none, and each metric can have its own.
- The board can be filtered by state and owner, and lists the exec summaries still needed for the month's report.

**Reminders** go by email to each owner who has signed in, once per due date and stage: the business day before the due date, the due date, and each of the five business days after. A locked month sends none. If an admin saved a Slack incoming webhook in **Admin → Notifications**, the same reminders are also posted to that channel. Reminders only cover recent months, and only numbers with an owner and a due date.

A month can be **locked** by an admin; see live and locked periods.
