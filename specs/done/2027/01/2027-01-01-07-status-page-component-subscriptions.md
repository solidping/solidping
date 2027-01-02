---
model: opus
effort: high
pr: own
automerge: false
---

# Subscribe to chosen components of a status page, not only to the whole page

## Problem

A subscription to a status page is all or nothing. Somebody who only uses the API of a page that lists
twenty components gets every message about the other nineteen, and unsubscribes. The same goes for a Slack
channel that wants the payment components only.

- `status_page_subscriber.scope` is `page` or `incident` (`server/internal/db/models/status_page_subscriber.go`).
  Nothing says which components a subscriber follows.
- `ListConfirmedSubscribers` (`server/internal/db/{postgres,sqlite}/status_page_subscriber.go`) is the only place
  that picks the recipients. It knows the page and the incident, not the components.
- None of the three producers of `statusupdates.SubscriberUpdateEvent` says which components a message is about:
  `fanOut` (`handlers/incidentpublications/service.go`), `dispatchSubscriberNotification`
  (`handlers/statusupdates/service.go`) and `maybeNotifySubscribers` (`handlers/maintenancewindows/service.go`).
  The event carries component names for the text of the mail, never their UIDs.
- A subscriber cannot change anything: the only link in a mail unsubscribes.

A component is a row of `status_page_resources`: a check, a check group or an aggregate shown on the page.

## Decisions (2027-01-01)

- The chosen components are one JSON column on the subscriber row. No join table and no mode column.
- The recipients are filtered in Go, so both engines share the code. Sending already loads the subscribers of a page.
- "Whole page" stays the default, and every existing subscriber keeps it.

The rules below were recommended with the mockups and raised no objection:

| Case | Rule |
|---|---|
| A confirmed address submits the form again | Mail it its manage link. Change nothing: anyone can type an address |
| An incident opened without a component, one is added later | Keep writing to everyone until the end: they all got the opening |
| Every chosen component was deleted | Keep the subscription, show it as following nothing. It still gets messages about no component. No dedicated mail |
| A component is recreated for the same check by the same operation | Its followers move to the new component |
| An operator and the choice of an email subscriber | They see it and can remove the subscriber. They cannot change it |

Mockups of the form, the manage page and the dashboard list: in the description of the PR that carries this spec.

## Proposal

### 1. Column

`component_uids` on `status_page_subscriber`, in both engines:

```sql
-- PostgreSQL
alter table status_page_subscriber add column if not exists component_uids jsonb
  check (component_uids is null or (scope = 'page' and jsonb_typeof(component_uids) = 'array'));

-- SQLite
alter table status_page_subscriber add column component_uids text
  check (component_uids is null or (scope = 'page' and json_type(component_uids) = 'array'));
```

| Value | Meaning |
|---|---|
| `NULL` | The whole page, components added later included |
| `["<uid>", ...]` | These components only. New components are never added to the list |
| `[]`, or only UIDs that left the page | Follows nothing: gets only the messages about no component |

- Append a `SECTION:` to the migration file of the current unreleased version (`073_v0_82_0`: `072_v0_82_0` shipped in
  v0.81.0), up and down, if no tag contains it yet. Else the next number (`wiki/conventions/migrations.md`). Comment the column: what `NULL` means.
- Model: `ComponentUIDs []string` with `bun:"component_uids,type:jsonb,nullzero"`. **`nullzero` is required.** Without
  it, bun writes a nil slice as the JSON value `null`, not as SQL `NULL`. `Set("component_uids = ?", slice)` with a
  nil slice does the same, `nullzero` or not: write through the model (`.Column("component_uids")`) or set
  `NULL` explicitly. Both were run on SQLite and PostgreSQL 16 on 2027-01-01. The `check` above refuses that value, so
  the mistake fails instead of turning a whole-page subscriber into one who follows nothing. Keep it.
- No foreign key: a deleted component leaves its UID in the lists. It is ignored everywhere (never shown, never
  matched, dropped at the next save). It never turns the subscription back into a whole-page one.

### 2. Who receives a message

Add `ComponentUIDs []string` to `statusupdates.SubscriberUpdateEvent` and to `UpdateEvent`
(`handlers/statussubscribers/notifier.go`). Filter in `notify`, right after `ListConfirmedSubscribers`, with one pure
function:

- event without component: everyone;
- subscriber with `NULL`, or `scope = 'incident'`: receives;
- else: receives when the two lists share a UID.

What each producer sends:

- **Incident publication** (`fanOut`): every component affected **since the beginning**, closed rows included: the rows
  of `ListPublicationImpacts` whose impact is not `operational`. Who got the opening gets the end, and the followers of a
  component added on the way get what comes next.
  - No row: nothing, so everyone.
  - The publication opened without a component: nothing, so everyone until the end. That is when its oldest update is not
    the one an impact row points to (`status_update_uid`), and was published before the first row started. The update
    that opens a publication and its impacts are written in one transaction, so the link is reliable. A publication
    created without a text has impacts and no update yet: it is filtered.
  - Rows that cannot be read: nothing, so everyone. `loadImpacts` swallows the error today: a message too many beats
    a missed outage.
- **Manual message** (`dispatchSubscriberNotification`): the components of its section, and those that show its check
  (`ListStatusPageTargetsForCheck`, which covers check, group and aggregate). A message about an incident already gets
  the incident's check from `resolveIncidentCheck`. Neither, or a check that is not on the page: everyone.
- **Maintenance window** (`maybeNotifySubscribers`): the components the window covers on that page, the same set as
  `affectedResources` on the public page (`affectedResourceNames`, `handlers/statuspages/upcoming_maintenance.go`). None:
  everyone. `maintenancewindows` cannot import `statuspages` (cycle): go through the DB service.

The storm cap of four waves per hour and per incident, incident-scoped subscriptions and the Atom feed do not change.

### 3. API

`componentUids` has one meaning everywhere: absent or `null` is the whole page. An empty list, a UID that is not a live
component of the page (without saying whether it exists elsewhere), or a list with `scope: incident` is a 422.
Duplicates are dropped. Responses always carry the field: `null` is the whole page, `[]` is nothing followed, so never
`omitempty`.

| Route | Change |
|---|---|
| `POST /orgs/{org}/status-pages/{uid}/subscribers` | Accepts `componentUids`. A revived or still unconfirmed row takes the new choice, `NULL` included |
| `GET /public/status-subscribers/manage?token=` | New. Masked email, page UID, `componentUids` (live ones only). Writes nothing |
| `PATCH /public/status-subscribers/manage?token=` | New. Saves `componentUids`, which must be present (`null` for the whole page) |
| `GET /orgs/{org}/status-pages/{uid}/subscribers` | Returns `componentUids` (live ones only) |
| `POST .../subscribers/endpoints` | Accepts `componentUids` |
| `PATCH .../subscribers/{subscriberUid}` | New. Changes `componentUids` of a webhook or Slack delivery, nothing else. The field must be present. 422 for an email subscriber. Same access as the `DELETE` beside it |

- The manage link uses the signed token of the unsubscribe link (`incidentlinks.SignStatusSubscriberLink`, one year, a
  fresh one in each mail). Resolve it with `ResolveUnsubscribeToken`: expired is a 410 with its own code, unknown,
  altered or unsubscribed is a 404. Email subscriptions with the `page` scope only: an incident-scoped one, which no form
  creates today (only the API accepts `scope`), is a 404 too.
- The manage routes return UIDs, never component names, so they say nothing about a password-protected page.
- A confirmed address that submits the form again gets a mail with its manage link, within the budgets of the fresh
  unsubscribe link (`spendFreshLinkBudget`). The answer stays the same 202 as for a new address.
- All of it goes in `server/internal/app/openapi/openapi.yaml`, in the same PR.

### 4. Recreated components

Three paths delete a selector-managed component and create another one for the same check, with a new UID:

- `insertBulkResources` (`handlers/statuspages/service.go`), through `dropUIDs`;
- the single create, through `dropManagedRowForCheck`;
- `reconcilePage` (`handlers/statuspages/selector.go`), when a check is placed by hand in another section, or moves from
  one section's selector to another's.

Each collects the UID it drops and the one that replaces it, for the same check on the same page, then calls one new DB
method that replaces the old UIDs with the new ones in the lists of that page's subscribers. Read and write in one
transaction, rows locked on PostgreSQL, so a choice saved at the same time is not lost. A reconcile that changes nothing
still writes nothing.

A check that leaves a selector and comes back later is a new component: its followers are not restored.

### 5. Emails

- **Confirmation** (`status-subscriber-confirm.html`): lists the chosen components, so the person sees what they accept.
  Nothing more for the whole page.
- **Updates** (`status-subscriber-update.html`): "Manage my subscription" next to "Unsubscribe", with the number of
  components followed when it is not the whole page. No manage link when the page has no public address
  (`statusPageLink` returns `""`), nor for an incident-scoped subscription.
- **Manage link**: the mail of the row "already confirmed" above, sent like `SendFreshLink`.
- HTML and text versions, in every locale of `server/internal/i18n/locales`.

### 6. Status page (`web/status0`)

- **Form** (`components/shared/subscribe-widget.tsx`): under the address, a choice between "Whole page" (selected) and
  "Some components". The second one shows the components by section. The checkbox of a section ticks its current
  components, and nothing else is stored. Subscribing to the whole page takes the same steps as today.
  - Nothing ticked: the button is disabled, with "Choose at least one component".
  - A note says that components added later are not followed.
  - No choice on a page with one component.
- **Manage page**: a new route of the page, `$org.$slug_.subscription.tsx`, plus `subscription.tsx` for custom domains, as
  the TV mode does. It uses the language, the logo and the components of the page.
  - Opening it changes nothing, "Save" does. The address is masked, in case the mail was forwarded.
  - "Unsubscribe" goes to the existing unsubscribe link.
  - Following nothing: it says that the components left the page, and that only general announcements still arrive.
  - Expired link: the offer of a fresh one, through the existing endpoint.
  - Password-protected page: unlock it first to change the choice. Unsubscribing from the mail always works.
  - Not indexed.
- Texts in every locale of `web/status0/src/locales`.

### 7. Dashboard (`web/dash0`)

- **List** (`components/shared/status-page-subscribers.tsx`): "Follows" replaces the raw scope: "Whole page", the names
  of the components (the first ones, then "+ N"), "One incident", or a warning "No component".
- **Webhook and Slack form**: the same choice, built on `SegmentedControl` and `Checkbox`.
- **Edit**: a pencil on webhook and Slack rows only, to a route of its own
  (`status-pages.$statusPageUid.subscribers.$uid.edit.tsx`), never a dialog. It changes the components. The URL and the
  signing secret stay as they are.
- The picker goes on the design reference page. Texts in every locale of `web/dash0/src/locales`.

### 8. Documentation

`web/docs/docs/features/status-pages.md`, section "Subscribers": choosing components, the manage link, which message
reaches whom, and the filter of a webhook or Slack delivery, with the version that introduces it.

## Out of scope

- Following a section with its future components. Filtering by severity.
- A filter on the Atom feed.
- Component UIDs in the webhook payload.
- The Terraform provider and the Ansible collection.

## Acceptance criteria

- After the upgrade, every existing subscriber has `NULL` and receives exactly what they received before.
- A visitor subscribes to two components, confirms, and gets the messages about these two and the general ones only.
- They change their choice from any mail, without an account, and the next message follows it.
- No message is lost by accident: a deleted component, a failed read or an incident without component never leaves out
  somebody who should have been told.

## Tests

- **DB, both engines**: `NULL`, `[]` and a list survive a write and a read without becoming one another, on insert, on
  update and on a revived row. A list on an incident-scoped row is refused. The migration leaves existing rows at `NULL`.
- **Filter** (pure function, table-driven): each line of the meaning table against an event with and without components;
  a list that only holds deleted UIDs does not receive a component message and receives a general one.
- **Incident**: opening on A, text-only update, extension to B, A recovers, end. A follower of A gets all five, a follower
  of B the last three, a follower of C none, a whole-page subscriber all five. Opened without component, then A added: a
  follower of C gets everything. Impact rows that cannot be read: everyone.
- **Manual message and maintenance**: by section, by check, through a group, through an aggregate, and with a check that is
  not on the page (everyone).
- **API**: foreign UID, empty list and `scope: incident` with a list are 422. Manage with a valid, expired, altered and
  other-subscriber token. `GET` manage writes nothing. `PATCH` of an email subscriber by an operator is refused, and a
  viewer is refused. A confirmed address that submits again keeps its choice, gets one mail, and the answer is identical
  to the one for a new address. Past the budget, no mail.
- **Recreated component**: the three paths move the followers. Two reconciles in a row write nothing the second time.
- **Emails**: both templates with and without components, HTML and text. No manage link for a page without public address.
- **Playwright**, status0: subscribe to two components on a phone and on a desktop, change the choice from the link,
  expired link, page with one component. dash0: list, webhook with a filter, edit, no pencil on an email row.
