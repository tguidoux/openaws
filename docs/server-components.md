# Shared server components (`pkgs/v1/server`)

Every openaws server (`apps/go/<svc>/server`) is built from the same plumbing. A service only adds what is
specific to it: its AWS actions and wire protocol, its own metrics, and its own UI pages.

| Package | Provides | Used for |
|---------|----------|----------|
| [`serverbase`](../pkgs/v1/server/serverbase) | `serverbase.New(port, handler, tlsCfg, read, write, idle)`: HTTP server with `Start` and graceful `Shutdown`; `WithLLMDoc(doc, handler)` / `LLMDocHandler(doc)` serve a service's embedded `llm.txt` at `/llm.txt` and `/llms.txt` | The base of every listener below; public LLM docs on the API port |
| [`health`](../pkgs/v1/server/health) | `health.NewServer(port, tlsCfg)`: `/health` endpoint | Kubernetes probes (port `8001`) |
| [`metrics`](../pkgs/v1/server/metrics) | `metrics.NewServer(port, tlsCfg)` serves the default Prometheus registry. `NewServerForRegistry` takes a custom handler | Metrics port. Service-specific collectors live in `apps/go/<svc>/server/metrics` and register on the default registry |
| [`tls`](../pkgs/v1/server/tls) | `tls.Config{Enabled, CertFile, KeyFile}` and `LoadFromConfig` / `LoadTLSConfig` | Optional TLS on every listener |
| [`middleware`](../pkgs/v1/server/middleware) | `Middleware`, `Chain`, `RequestLogger`, `GlobalRateLimiter`, `PerKeyRateLimiter` (`PerActionRateLimiter`, `PerQueueRateLimiter`), `Auth(AuthOptions)` | API request pipeline |
| [`admin`](../pkgs/v1/server/admin) | Token-protected credentials API at `/openaws/admin/v1/`, plus a Go `Client` | Manage access keys without any UI (CLI, console) |
| [`iamauth`](../pkgs/v1/server/iamauth) | `iamauth.Setup(Options)` builds the OpenIAM `Enforcement` (caching client + `Authorizer`); `Apply(&authOpts)` plugs it into `middleware.Auth`; `ParseParams` / `RequestTags` help service `Mapper`s; `NewHandler` serves the internal API in OpenIAM | Optional OpenIAM authentication and authorization (see [iam/README.md](iam/README.md)) |
| [`console`](../pkgs/v1/server/console) | `console.Setup(cfg.OpenAWS, svc, apiHandler, log)`: mounts the admin API and registers with the console (heartbeat) | Optional console integration (see [console.md](console.md)) |
| [`ui`](../pkgs/v1/server/ui) | Shared layout, CSS/JS (`StaticFS`), credentials page (`NewCredentialHandler`), metrics page (`MetricRoutes`), `ParsePages`, `NewServer` (with security headers, CSRF protection and a sign-in gate configured by `SetAuth`) | Web UI |

## SigV4 authentication

`middleware.Auth` holds a single SigV4 implementation. Each service passes in its wire format and policy, so
AWS clients see exactly the same responses as before the code was shared:

```go
middleware.Auth(middleware.AuthOptions{
    CredStore:         credStore,         // pkgs/v1/common/credentials; nil disables auth
    Service:           "ssm",             // must match the SigV4 credential scope
    ExpectedRegion:    region,
    ExemptPrefixes:    []string{"/agent/", "/v1/data-channel/"}, // authenticated by other means
    WriteError:        writeAuthError,    // service wire format
    StrictSigV4Checks: true,              // clock skew, scope date, signed host/date/target
    WithCredential:    addCallerToContext,
    Log:               log,
})
```

| Option | ssm | sqs | flags | s3 |
|--------|-----|-----|-------|----|
| `Service` | `ssm` | `sqs` | `appconfig` (AppConfig and AppConfigData share it) | `s3` |
| `WriteError` | AWS JSON 1.1, HTTP 400 (`{"__type": ...}`) | Query XML `<ErrorResponse>`, HTTP 403 | restJson1 (`X-Amzn-ErrorType` header), HTTP 403 | S3 XML `<Error>`, HTTP 403 |
| `AllowLegacyQueryAuth` | no | yes (`AWSAccessKeyId` / `AWSSecretAccessKey`, used by awslocal and older SDKs) | no | no |
| `StrictSigV4Checks` | yes | no | yes | no |
| `EscapedPathSigning` | no | no | yes (restJson1: ARNs travel URL-encoded in paths) | no (S3 signs the path once) |
| `StreamingBody` | no | no | no | yes (object bodies are never buffered) |
| `AllowPresignedURLs` | no | no | no | yes |
| `ExemptPrefixes` | `/agent/`, `/v1/data-channel/` | none | `/openflags/v1/sdk/`, `/api/features/` (SDK keys) | none (`OPTIONS` preflights bypass auth in `auth_middleware.go`) |
| `Anonymous` | no | no | no | yes with `s3.anonymousAccess` (public bucket policies) |
| `WithCredential` | stores `types.Caller` (`LastModifiedUser`, session owner) | none | records the access key as the audit actor | none |

`StreamingBody` leaves the request body unread: the payload hash comes from the required
`X-Amz-Content-Sha256` header. A hex hash is verified while the handler reads the body (the read fails with
`middleware.ErrContentSHA256Mismatch`); `UNSIGNED-PAYLOAD` and the `STREAMING-*` aws-chunked modes are
accepted, and the signing details are stored in the context (`middleware.SigV4FromContext`) so the handler
can decode the body with `middleware.NewChunkedReader`, which verifies every chunk and trailer signature.
`Authorize` then receives a nil body. `AllowPresignedURLs` accepts query-string SigV4 (`X-Amz-Signature`,
`X-Amz-Expires` up to 7 days), as produced by the SDK presigners.

`Anonymous` serves requests that carry no credentials at all (`middleware.IsUnsigned`: no `Authorization`
header, no security token, no presigned or legacy query credentials) instead of rejecting them with
`MissingAuthenticationToken`. The hook authorizes the request and returns it (its context may be decorated) or
an error written like an `Authorize` denial. S3 evaluates it with `iamauth.Authorizer.CheckAnonymous`, which
only honours resource-based policy statements granting `"Principal": "*"`. Requests with credentials, valid or
not, never reach the hook.

`EscapedPathSigning` builds the canonical URI from the escaped request path, URI-encoded once more, which is
how AWS SDKs sign REST services other than S3. Enable it for any restJson1/restXml service whose paths can
contain reserved characters.

The wiring lives in [`apps/go/ssm/server/auth_middleware.go`](../apps/go/ssm/server/auth_middleware.go),
[`apps/go/sqs/server/auth_middleware.go`](../apps/go/sqs/server/auth_middleware.go),
[`apps/go/flags/server/auth_middleware.go`](../apps/go/flags/server/auth_middleware.go) and
[`apps/go/s3/server/auth_middleware.go`](../apps/go/s3/server/auth_middleware.go).

## OpenIAM enforcement

With `openaws.iam.url` set, `middleware.Auth` authenticates access keys with OpenIAM instead of the local
credential store and authorizes every request. Services wire it the same way:

```go
iam := iamauth.Setup(iamauth.Options{               // nil (no-op) when openaws.iam.url is empty
    Token: cfg.OpenAWS.Token, Config: cfg.OpenAWS.IAM,
    Service: "sqs", Account: cfg.SQS.AccountID,     // IAM action prefix + resource owner
    Map: sqsResourceMapper(manager, region, account), // iam_authorizer.go
})
opts := middleware.AuthOptions{ /* as above */ }
iam.Apply(&opts)                                    // sets opts.IAM (KeyResolver) and opts.Authorize
```

| `AuthOptions` field | Purpose |
|---------------------|---------|
| `IAM` | `KeyResolver`: returns the SigV4 signing key (or checks a legacy secret) and the caller `iampolicy.Identity`. The secret never reaches the service |
| `Authorize` | Called after authentication with the request body (≤ 1 MiB, restored for the handler); a `*middleware.AuthError` becomes `WriteError(code, message)` |
| `AdditionalServices` | Extra SigV4 scope services accepted on the same endpoint (OpenIAM: `sts`) |
| `AccessDeniedCode` | Overrides the `AccessDenied` code for authorization failures (default `AccessDenied`) |

`WithCredential` still runs: it receives a synthetic credential (access key, account, principal name as
`Label`), and the identity is available with `iampolicy.IdentityFromContext`. When OpenIAM is
unreachable, requests fail with `ServiceUnavailable`, never open.

Each service's `iam_authorizer.go` holds a `iamauth.Mapper` that turns a request into an action
(without the prefix) and the resources it touches: ARNs, an optional resource-based policy (SQS queue
policy) and tags. Extra condition keys such as `cloudwatch:namespace` and `aws:RequestTag/*` go in
`Target.Context`. Returning `nil` skips authorization, which is right for requests the handler will
reject anyway (unknown routes).

## Rate limiting

`PerKeyRateLimiter(rps, burst, keyFunc)` runs one token bucket per key. Idle buckets are cleaned up, and the
returned stop function ends that cleanup. Each service picks its key:

- ssm: `PerActionRateLimiter` keys on the `X-Amz-Target` action.
- sqs: `PerQueueRateLimiter` keys on the queue name in the URL path.

`GlobalRateLimiter` shares a single bucket across all requests.

## Web UI

The shared layout renders the service name and navigation from `ui.Base`. Pages embed `ui.Page`:

```go
base := ui.Base{ServiceName: "OpenSQS", NavLinks: []ui.NavLink{{Key: "queues", Href: "/", Text: "Queues"}}}
templates := ui.ParsePages(map[string]string{"index": indexHTML}, nil) // pages are combined with the shared layout
creds := ui.NewCredentialHandler(store, log, endpointURL, region, accountID, renderCredentials)
ui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opensqs_", renderMetrics)
server := ui.NewServer(port, mux, tlsCfg) // adds security headers, CSRF protection and the sign-in gate
server.SetAuth(iamauth.UIAuth(iamauth.UIOptions{ // required: without it the UI denies every request
	Service: "sqs", Title: "OpenSQS", AuthEnabled: cfg.Auth.IsEnabled(),
	Token: cfg.OpenAWS.Token, Credentials: credStore, IAM: iam, Log: log,
}))
```

The `/credentials`, `/metrics` and `/terraform` pages, the stylesheet and the scripts come from the shared package. Services keep
their own routes and templates (for example sqs queue pages and ssm parameter, document, instance and session pages).

The layout is an app frame: a left sidebar on the page background and the page content in an inset panel. The
sidebar holds the brand, a collapse toggle and search (`ui.TopBar`, rendered by `ui.RenderTopBar`), the service's
navigation built from `NavLinks` (plus the built-in Credentials, Metrics and Terraform pages), the list of services and, at the
bottom, the account menu and theme switch. The panel starts with a breadcrumb from `Title`. The sidebar collapses to
an icon rail (remembered per browser, always a rail under 900px), and the page links then show as tabs at the top of
the panel. The openaws console sets `Base.TopBar` to list every registered service in the sidebar
(`ui.GroupServices` orders them by `ui.ServiceCategory`) and its proxy injects that bar into the service page's
`data-oa-bar-slot`; a new service gets a category by adding it to `serviceCategories` in
`pkgs/v1/server/ui/shell.go`.

The design system lives in `static/style.css` and follows the Vibe-Cyber guidelines: a quiet, dense tool UI on the
system font stack (no webfont), 11–14px type with 400/500 weights (550 for metrics), a 4/6/8px spacing rhythm, two
control heights (32px, 24px compact), 10px cards with a 1px border and no shadow (hover only changes the border),
7px soft-square status dots, underline tabs, notices without borders, faint two-layer shadows reserved for floating
menus, and one accent. Use the existing classes (`card`, `table`, `btn`,
`btn-primary`, `btn-secondary`, `btn-danger`, `btn-sm`, `badge-*`, `form-group`, `form-row`, `actions-bar`, `tabs`,
`details`, `empty-state`, `export-block`) and the tokens (`--surface-*`, `--ink*`, `--line*`, `--accent`, `--ok`,
`--err`, `--warn`) instead of new colours. Motion runs on [GSAP](https://gsap.com) (`static/lib/gsap.min.js`) in
`static/motion.js`: one gliding hover highlight per `[data-fluid]` list, menus (`details[data-menu]`), the search
palette (every `a[data-cmd]` link). Durations come from the motion tokens (`--dur-instant` 75ms with `scale(0.97)`, instant hover with a
75ms release, 140ms fades, 200ms enter, 260ms panels) on `--ease-out-soft`; exits are shorter, pages appear without an
entrance, nothing moves on scroll, and reduced motion keeps only the short fades. Everything works without
JavaScript.

Page conventions (follow them in new pages):

- One `btn-primary` per page: the page's main create or save. Section submits use `btn-secondary`; deletes use
  `btn-danger` in the page's `actions-bar`.
- List pages: the table on the page (no card), a header `Create …` button (`<a class="btn btn-primary"
  href="#create" data-open-create>{{icon "plus"}}Create …</a>` inside `.oa-page-head`) and the form in
  `<details class="card oa-create" id="create">`, open when the list is empty.
- The connect snippet lives once per service home, in `<details class="card oa-connect">` ("Connect with the AWS
  CLI").
- Validation errors re-render the form: set `Page.Form` (submitted values) and `Page.FieldErrors`, render
  `value="{{.FormValue "name" ""}}"`, `aria-invalid` and `{{template "fieldError" (list "name" (.FieldError "name"))}}`.
- Deep pages set `Page.Crumbs` (ancestors between the service home and the page). Template helpers: `icon`
  (`plus`, `close`, `back`, `up`, `down`), `humanize` (API enums), `plural`.
- Unknown routes get the shared HTML "Page not found" page (`ui.WithNotFoundPage`, applied by `ui.NewServer`).
- Long values never widen the page (see [Long values](#long-values)).

### Contrast and control boundaries
Text meets 4.5:1 and every control boundary meets 3:1 in both themes. A button whose fill is a faint tint
(`btn-secondary`, `btn-danger`, `btn-warning`) also draws a 1px edge from `--control-line` (hover:
`--control-line-hover`); semantic buttons use `--danger-line`, `--warning-line`, `--info-line`, `--ok-line`.
Service stylesheets use the tokens of `style.css` (`--line`, `--hover`, `--warn`, `--scrim`, ...) rather than
literal colours, so they follow the theme. Text inside a glyph is at least 11px: the sidebar service glyph is a
plain category swatch with no text.

### Long values

The page never scrolls sideways: `.container` and `.oa-page` have `min-width: 0`, and every table sits in
`<div class="table-wrap">`, which scrolls horizontally inside its own box with a sticky header row (add
`table-wrap-scroll` to also cap its height). Never put a bare `<table class="table">` on a page. Cells stay on one
line by default; mark the ones that can hold long values:

| Value | Markup |
|-------|--------|
| Free text (names, descriptions, reasons, tag values) | `<td class="cell-wrap">` wraps anywhere, at least 20ch wide |
| IDs, ARNs, digests, keys, URLs | `{{copyCell .Arn}}` (or `{{copyCell .Digest 24}}` for a width in ch): truncated with an ellipsis, the full value in `title`, and a copy button. `{{copyLink href value [width]}}` links the value |
| Bodies, JSON, parameter values | `<td class="cell-wrap"><span class="mono small cell-clamp" title="{{.Body}}">{{.Body}}</span></td>`: at most 3 lines |
| Lists of `key=value` (CloudWatch dimensions) | `.dim-chips` of `.dim-chip` links, long values shortened with `{{middle .Value 32}}` (`ui.MiddleEllipsis`, keeps both ends) |

On narrow screens (stacked `data-label` cards) every cell wraps, and chips and clamped values go under their label.

### Labels, hints and empty states

- Every `input`, `select` and `textarea` has a label: a visible `<label for>` where there is room, otherwise
  `aria-label` (or `aria-labelledby` pointing at the card heading). A placeholder is an example, never the label.
- Label AWS settings in plain words with their unit (`Visibility timeout (seconds)`), and keep the AWS name visible
  where users map it to the API: `<th>Visibility timeout<span class="api-name">VisibilityTimeout</span></th>`.
- Settings that need domain knowledge (bake time, hash attribute, approval timeout, ...) get a one-line
  `<p class="hint" id="…">` linked with `aria-describedby`.
- An empty state names the next action: `No users yet. Create one below.` When a filter is what hides every
  row, it says so and offers to clear the filter instead (`No parameters match "x". Clear the filter to see every
  parameter.`): the next action is not to create a row that would be hidden too.
- Buttons name their action and object (`Add tag`, `Run command`), not just `Add` or `Run`.
### Dates and times

A timestamp that is not set never shows as `0001-01-01` or as an absurd relative time. Use the shared helpers
(`pkgs/v1/server/ui/timefmt.go`) instead of `t.Format(...)`:

| Helper | Renders |
|--------|---------|
| `ui.FormatTime(t)` (template `fmtTime`) | `2006-01-02 15:04:05` in local time, `—` (`ui.NoTime`) for the zero time |
| `ui.FormatTimeOr(t, ui.Never)` (template `fmtTimeOr`) | the same, with the text for a zero time: `Never` for a "last used" / "last pulled" that has not happened yet |
| `ui.Ago(t, now)` (template `historyAgo`, in `history.go`) | `just now`, `5 min ago`, `3 h ago`, `yesterday`, `4 days ago`, then the date (`2006-01-02`) after 30 days; `Never` for a zero time and `just now` for a time in the future (clock skew) |

A service wraps a pointer type (`*types.Timestamp`, `*flags.Time`) to return `ui.NoTime` for `nil`, and keeps its
own precision only when it has a reason to (OpenIAM shows minutes). The shared `fmtGoTime` and the Credentials page
use `FormatTime`.

### Row selection and bulk actions

A list page lets the user select rows and apply one action to all of them (delete, archive, change a status, ...).
Wrap the table and the action bar in one POST form marked `data-bulk`, give every row a checkbox and put one submit
button per action in the bar:

```html
<form method="POST" action="/users/bulk" data-bulk data-bulk-name="users">
{{bulkBar "users" (bulkConfirm "delete" "Delete" "Delete the selected users?" true)}}
<div class="table-wrap"><table class="table">
    <thead><tr>{{selectCell ""}}<th>Name</th>…</tr></thead>
    <tbody>{{range .Items}}<tr>{{selectCell .Id (printf "user %s" .Name)}}<td>…</td></tr>{{end}}</tbody>
</table></div>
</form>
```

- `{{selectCell ""}}` is the header checkbox that selects or clears every row; `{{selectCell id label}}` is a row's
  checkbox (`ids` is posted with the selected ids, `label` names the row for screen readers).
- `{{bulkBar "users" actions…}}` renders the bar: a live count, the plural noun, and one button per action built with
  `{{bulkAction value label danger}}` or `{{bulkConfirm value label question danger}}` (asks before submitting).
  The form posts `action` (the pressed button's value) and `ids`.
- The handler reads the form with `ui.ParseBulk(r)` (`Action`, `IDs`; it rejects a missing action or an empty
  selection), applies the action to **every** selected row and reports the outcome in one flash: how many rows were
  handled and, when some were refused by the engine, which ones and why. Never stop at the first failure.
- `data-bulk-name` identifies the list in the browser (the selection is kept while the page is open); it must be
  unique on a page that shows several selectable lists.
- **Rows that hold forms of their own** (per-row buttons, tag forms) must not be nested in the bulk form. Put the
  form before the table with an `id`, and join the checkboxes to it with `{{selectCellForm "bulk-id" id label}}`
  (and `{{selectCellForm "bulk-id" "" ""}}` for the header). The shared JavaScript finds them through their `form`
  attribute.
- **Rows that are not table rows** (a list of cards or links): mark each row's wrapper with `data-select-row-wrap`
  so it is highlighted while selected. A checkbox must never sit inside a link.
- An action that needs a value (a status, an assignee) adds a `<select>` to the bar and a button with
  `data-needs="<field name>"`: the button stays disabled until the field has a value (`data-needs-empty="1"` when
  the empty value is allowed, e.g. unassign). Give such fields names that do not collide with the page's filter
  form (`bulk_state`, not `state`).

A list whose rows are **folders and objects** (OpenS3) selects both: the handler resolves a selected folder to the
objects it holds before applying the action.

`static/app.js` adds select all, shift-click ranges, the live count, actions enabled only while rows are selected,
and it keeps the selection when the page refreshes in place (auto-refresh pauses while rows are selected). Without
JavaScript the form still works: the buttons are always shown and submit the selected rows.

### Sorting and paging

A list page that can grow sorts and pages on the server, so it works without JavaScript and never stops at a
silent cap. The handler builds the list state from the request, sorts, slices, and the template renders the
headers and the pager:

```go
st := ui.NewList(r, "name", []string{"name", "modified"}, len(rows)).
    Columns("name", "Name", "modified", "Last modified")
ui.SortBy(rows, st.Sort, func(it row) ui.SortKey { return ui.SortKey{Text: it.Name} })
rows = ui.PageSlice(rows, st.List)
// page data: {"List": st, "Rows": rows}
```

```html
{{pager .List "parameters"}}
<form method="POST" action="/parameters/bulk" data-bulk data-bulk-name="parameters">
<div class="table-wrap"><table class="table">
<thead><tr>{{selectCell ""}}{{sortHeader .List "name" "Name"}}{{sortHeader .List "modified" "Last modified"}}</tr></thead>
…
</table></div>
</form>
```

Place `{{pager}}` **above** the table (and outside the bulk form: its page-size and sort controls are GET forms,
and a form cannot nest in another one), so the controls come before the rows on every screen.

- `ui.NewList(r, defaultSort, sortableKeys, total)` reads `?sort=key` (or `-key` for descending; an unknown key
  falls back to the default) and `?offset=` / `?pageSize=` (25, 50, 100, 250; 50 by default). The other query
  parameters (filters) are kept by every link and form it renders.
- `ui.SortBy` sorts by a `ui.SortKey` (`Text`, `Time`, `Number`, and `Tie` to keep a stable order between equal
  values). A missing date (`Time` zero) sorts last in either direction.
- `{{sortHeader .List key "Label"}}` renders a header that links to the page sorted by that column; the active
  column carries `aria-sort` and an arrow. Add `"num"` as the last argument for a numeric column.
- `{{pager .List "parameters"}}` renders the rows shown, a page-size select and the previous/next links; a list
  that fits on one page of the smallest size shows no pager. On phones the table header is hidden, so the pager
  also renders a sort select, whatever the list's size: call `.Columns(key, label, …)` on the state to list the
  sortable columns there.
- **List every row before paging.** When the engine pages by token, loop until `NextToken` is empty; a list cut
  at the engine's first page hides the rest.
- A page that updates its rows in place (a refresh hook that patches cells) keeps its own fixed list instead.
### Error messages

A flash or an inline error shows what went wrong in words, never the AWS wire code: the engines format their
errors as `Code: message` for the APIs, so a handler that shows an error to a user passes it through
`ui.MessageOf(err)` (the message of a coded error, or the error text without its leading `…Exception:` code).
Log the full error; show the message.

A request that fails before its page can be shown (a missing resource, a refused action) gets the shared error
page, the same in every service: the heading names the kind of failure ("Not found" for a 404, "Something went
wrong" otherwise), the message says what went wrong, and a link goes back to the list the resource came from.
The page template is one line, `{{template "errorPage" .V}}` (or the page data's field), and the handler renders
it with the HTTP status:

```go
func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	fe := ecr.AsError(err)
	status := fe.Status
	w.WriteHeader(status)
	h.render(w, "error.html", page(r, sharedui.ErrorTitle(status), "repos"), sharedui.ErrorPage{
		Message: fe.Message, NotFound: status == http.StatusNotFound, BackHref: "/", BackText: "Repositories",
	})
}
```

Never render a missing resource's page with its actions (a delete button on something that does not exist):
answer 404 with the error page.

### Confirmations and unsaved edits

Destructive actions ask before they run, with the shared in-app dialog (never `window.confirm()`):

- A POST form with `data-confirm="Delete queue x? This cannot be undone."` opens the dialog on submit; the first
  sentence is its title and the rest its description. The confirm button is named after the submit button's text
  (`data-confirm-label="Purge"` overrides it) and styled `btn-danger` for a destructive question (the submit button
  has `btn-danger`, or the question starts with delete, remove, purge, revoke, stop, discard, deregister, terminate;
  `data-confirm-safe` on the form or button forces the primary style). Without JavaScript the form submits as is.
  Bulk actions set it with `{{bulkConfirm …}}`.
- The dialog is a modal `<dialog>` (`dialog.oa-confirm`, built by `static/app.js`): focus moves to **Cancel** for a
  destructive question, Tab cycles between its two buttons, Esc, Cancel and a click on the backdrop dismiss it, and
  focus returns to the control that opened it.
- Page scripts ask with `window.openawsConfirm({message, confirmLabel, danger})` (or a string), which returns a
  Promise resolving to `true` when confirmed.

Leaving a page with unsaved input asks the browser's "Leave site?" question. Opt a form in with
`data-dirty-guard`: once one of its fields differs from the value the page was rendered with, the form is marked
`data-oa-unsaved` and `beforeunload` is cancelled until the form is submitted or the value is put back. Use it on
forms whose input is expensive to lose (edit forms, policy and JSON textareas, long documents), not on one-field
forms. A page script with its own edit state registers a check: `window.openawsGuardUnsaved('dashboard', () => dirty)`
(the CloudWatch dashboard editor does). Auto-refresh pauses while a guarded form is unsaved.

### Refresh control

Every page with a panel header shows a **Refresh** control on the right of the breadcrumb: a *Refresh* button, an
auto-refresh interval (Off, 5s, 10s, 30s, 1m) with a dot while it is on, and a "Last updated HH:MM:SS" status
(`aria-live="polite"`, relative time on hover). It is built into the shared layout and `static/app.js`, so a page
needs no JavaScript for it:

- A refresh fetches the current URL with the `X-OpenAWS-Partial: 1` header (`ui.PartialHeader`) and swaps the new
  `#main .oa-page` content in place: no navigation, and scroll position, focus, open `<details>`, scrolled tables and
  values typed into forms are kept. Inline scripts of the new content run again, and `openaws:refresh` is dispatched
  on `document` (`event.detail.root` is the new content) so page scripts can re-bind; prefer delegated listeners.
- The interval is remembered per service in `localStorage` (`openaws-refresh:<ServiceName>`). Without a saved choice
  it is the page's `Page.Refresh` (live pages such as a deployment in progress) or else the service's
  `Base.DefaultRefresh` (seconds, 0 = Off; OpenSQS uses 5).
- Auto-refresh pauses while the tab is hidden and while the user is editing: focus in a field, a POST form with
  unsaved input, a create form they opened, an open dialog, a text selection or a submit in flight.
- Errors show "Refresh failed: retry". The sign-in gates answer partial requests without a session with 401 (not a
  redirect, `ui.IsPartialRequest`), shown as "Session expired: sign in" instead of a login form in the panel.
- Through the openaws console the request goes to the proxied service URL, so only the service's panel is swapped.
- Opt in to in-place updates: a page may set `window.openawsRefresh` to a function (returning a Promise; reject
  with `{status: 401}` for an expired session) that updates cells from a JSON endpoint, as the OpenSQS queue list
  does with `/api/queues`; it can call `window.openawsRefreshPage()` to fall back to the swap. The hook is reset on
  every swap.
- Opt out: set `Page.HideRefreshControl` on static pages (Terraform, the console's CLI setup and Settings, create and
  edit forms). Pages that re-render a submitted form (`Page.Form`) and pages showing a secret only once (a
  `.credential-created-card`) hide it automatically.

### History

Detail pages show the change history the engine records with one shared timeline, newest first:

```html
<div class="card">
    <h2>History</h2>
    {{template "history" (history .V.History "No change recorded yet.")}}
</div>
```

Build the entries in Go as `[]ui.HistoryEntry` (`Time`, `Title`, optional `Detail`, `Actor`, `Source`, `Href` and
`Tone`: `ok`, `danger`, `warning`, `info` or neutral); `ui.NewHistoryMore(entries, empty, href, text)` adds a link
to the complete history (OpenFlags links its audit log). Each entry shows its relative time (`ui.Ago`, "—" for a
zero time) with the exact time in the `<time>` title. Only show what the engine actually records:

| Page | Source |
|------|--------|
| OpenCloudWatch alarm (`/alarm?name=`) | `DescribeAlarmHistory`: state changes, configuration updates, recorded actions |
| OpenFlags application, profile, environment | the audit log (`ListAudit`), filtered to the resource |
| OpenCodeDeploy deployment | the deployment's created, started (with its approval) and completed times |
| OpenTickets issue | its own Activity timeline (events and comments) |
| OpenSSM parameter, OpenS3 object, OpenIAM policy, OpenFlags profile versions | their version tables |

### Console overview

`console.Setup` takes an optional `Overview` (`admin.OverviewFunc`) that the admin API serves at
`GET /openaws/admin/v1/overview` and the console home shows (see [console.md](console.md#the-console)): `Stats`
(counts linking to the service's list pages), `Attention` (what needs someone now, most urgent first) and `Recent`
(the latest recorded changes, left empty when the service keeps no history). Hrefs are root-relative UI paths; the
console prefixes them with the service's proxy path. Each service builds it in `apps/go/<svc>/server/ui/overview.go`
from its engine, never from estimates.

### Terraform tab

`ui.TerraformRoutes` serves `GET /terraform`: how to manage the service with the `hashicorp/aws` provider. It takes
the service's runnable `examples/<svc>/terraform/main.tf` (embedded by the `examples/<svc>/terraform` Go package as
`terraform.MainTF`, so the tab cannot drift from the example) and shows its `terraform` block, credential variables
and provider block with the region and every `endpoints` entry pointed at the server's URL, then the example's
resources, data sources and outputs, with copy buttons. `TerraformOptions.Notes` adds caveats (S3 Control for s3);
a service without `hashicorp/aws` resources sets `Unsupported` instead of `Example` (tickets).

```go
sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
    Service: "sqs", EndpointURL: endpointURL, Region: region, Example: terraform.MainTF,
}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
    render(w, "terraform.html", &page{Page: tp.Page, TerraformPage: tp})
})
```

### UI sign-in

Service UIs call the domain engine directly, with full rights on the service's data. Every UI page therefore
requires a sign-in (`/login`, an in-memory session cookie valid 8 hours, `POST /logout`); only `/static/` and
`/login` are public. `iamauth.UIAuth` picks who may sign in:

| Setup | Sign-in |
|-------|---------|
| `auth.enabled: false` | None: the UI is open, like the API. |
| `auth.enabled: true` | An access key and secret from the service's credential store. |
| `openaws.iam.url` set | An OpenIAM access key whose principal is allowed `<svc>:*` on `*` (root, `AdministratorAccess`, `AmazonSQSFullAccess`, ...) with no `Deny` on the service. SSM also requires `kms:*`. |
| Any of the above | `Authorization: Bearer <openaws.token>`, which the console proxy sends behind its own login. |

`ui.allowedHosts` (env `UI__ALLOWEDHOSTS=sqs,localhost`) restricts the `Host` header of every UI request (`421
Misdirected Request` otherwise; entries without a port match any port, `*.example.com` matches subdomains). It stops DNS
rebinding, where a page on an attacker's domain re-resolves to the UI's address and passes the `Origin == Host` CSRF
check. The compose stacks set it to the in-network name.

`ui.Server.SetPublic(prefix, handler)` serves `GET`/`HEAD` requests under a path prefix without sign-in, for pages
that authenticate themselves with an unguessable token (OpenCloudWatch's read-only dashboard share links under
`/shared/`). Other methods are rejected; the handler gets the security headers but no principal.

The `/credentials` pages (root access keys on OpenIAM) are limited to root principals: local credential-store keys,
OpenIAM root keys and the console token. Sign-ins, failures and credential changes are logged with the principal and
the client address. A `ui.Server` without `SetAuth` denies every request, and `tools/services:check` requires
`SetAuth(` in every `main.go`.

With OpenIAM enforced, `iamauth.UIAuth` sets `ui.Auth.IAMManaged`. The gate stores it in the request context
(`ui.IAMManagedFromContext`): the sign-in page asks for an OpenIAM key, and the shared Credentials page
(`CredentialsPage.IAMManaged`) explains that the service's own keys are not used, lists them as unused, and refuses
`POST /credentials`. Services built on `NewCredentialHandler` and the shared templates need no change.

OpenIAM sign-ins keep the principal's identity (`ui.PrincipalFromContext(ctx).Identity`). A page that acts for the
user on one resource, where the action deserves a finer check than the sign-in's `<svc>:*` (OpenCodeDeploy's
**Approve** / **Reject**), calls `iam.AuthorizeUI(r, region, signingService, action, resources)`: it resolves the
identity again (so policy changes apply) and evaluates the action like the API would. It allows everything when
OpenIAM is off, for root principals and for the console token.

## LLM documentation (`/llm.txt`)

Every server embeds `apps/go/<svc>/server/llm.txt` (`llmdoc.go`: `//go:embed llm.txt`), a plain-text guide to its
API for LLMs and agents, and serves it at `/llm.txt` and `/llms.txt` without authentication:

```go
apiHandler, stopConsole := console.Setup(cfg.OpenAWS, svc, middleware.Chain(middlewares...)(mux), log)
apiHandler = serverbase.WithLLMDoc(llmDoc, apiHandler) // outermost: before SigV4 and rate limiting
uiServer.SetLLMDoc(llmDoc).SetAuth(iamauth.UIAuth(...))  // before the UI sign-in gate
```

Only `GET` and `HEAD` are served (`text/plain; charset=utf-8`, `ETag`, `Cache-Control: public, max-age=300`); other
methods reach the API. OpenS3 passes `isSigned` as a skip function so that signed requests for a bucket named
`llm.txt` stay S3 calls. `tools/services:check` requires both calls in `main.go` and fails when an action of
`docs/<svc>/api-reference.md` is not named in `llm.txt`.

## Adding a new server

1. Load the config with `pkgs/v1/common/config` and build listeners with `serverbase`, `health` and `metrics`.
2. Wire the API with `middleware.Chain(middleware.RequestLogger(log), rateLimiter, middleware.Auth(opts))`,
   where `opts` uses your service name and wire-format error writer.
3. Build the UI from `ui.Base`, `ui.ParsePages`, `ui.NewCredentialHandler` and `ui.MetricRoutes`, and configure
   its sign-in with `SetAuth(iamauth.UIAuth(...))`.
4. Write `llm.txt` and serve it with `serverbase.WithLLMDoc` and `SetLLMDoc` (see above).

`bazel run //tools/scaffold -- new <name>` generates a server wired exactly this way. See
[adding-a-service.md](adding-a-service.md).
