# Changelog

All notable changes to this project will be documented in this file.
Each service is versioned independently and released with tags of the form `<service>/vX.Y.Z`.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- **ecr**: the blob garbage collector opened every blob it swept (a `Get` whose result it discarded)
  and never closed the reader, leaking one file descriptor per removed blob. On the filesystem
  store the removed file's blocks stayed allocated until the server restarted: after the image
  retention of a registry expired 298 images, the hourly GC removed 640 blobs and the blob store
  went from 19 GB to 5.5 GB on disk, but the root disk stayed at 73 % until `ecr-server` was
  restarted (640 deleted-but-open files). The GC now deletes without opening.
- **ui**: the in-app confirm dialog had no styling on screens wider than a phone (its styles were nested in the
  phone media query), and the page-size and sort controls of a list were dropped by the browser when rendered
  inside the bulk-actions form. The controls now sit above the table, outside the form, and the sort select stays
  available on phones for short lists too.
- **ui**: a page that cannot be shown (a missing resource, a refused request) looks the same in every service:
  the heading names the failure ("Not found" or "Something went wrong"), the message says what went wrong in words
  and a link goes back to the list. OpenSQS answers 404 for a queue that does not exist instead of showing its page
  with a purge and a delete button, and OpenSSM error messages no longer start with their wire code.
- **ui**: a timestamp that is not set shows "—" or "Never" instead of `0001-01-01` or "55 years ago" (shared
  `ui.FormatTime`, `ui.FormatTimeOr` and `ui.Ago` helpers, used by every service UI).
- **s3**: the bucket page of the web UI was slow on large buckets. The folder view read every key of every folder to
  list the folders, and the version listing loaded the whole bucket to return one page. On a bucket of 10,000
  objects the folder view goes from 7.4 ms to 0.2 ms and the version listing from 86 ms to 2.4 ms, both now
  independent of the size of the bucket.

### Added
- **console**: the home page opens on an overview of every connected service: what needs attention (alarms in
  ALARM, deployments waiting for approval, dead-letter queues holding messages, environments rolling back, instances
  that lost their connection, urgent issues), a few counts per service and the latest recorded changes. Each service
  serves it at the new admin endpoint `GET /openaws/admin/v1/overview`; services that cannot answer are named with
  the reason instead of guessed.
- **ui**: a shared History timeline (`{{template "history"}}`) on detail pages. OpenCloudWatch alarms get a detail
  page with their state, configuration and action history; OpenFlags applications, profiles and environments show
  their audit trail; OpenCodeDeploy deployments show when they were created, approved, started and completed.
- **ui**: destructive actions ask with an in-app dialog instead of the browser's `confirm()` box: the question as
  its title, a confirm button named after the action (styled as destructive when it is), Cancel focused first, Tab
  cycling between the two buttons, Esc to dismiss and focus returning to the control that opened it.
- **ui**: edit forms, policy and JSON textareas warn before leaving the page with unsaved input (shared
  `data-dirty-guard`; the CloudWatch dashboard editor uses the same guard).
- **s3**: the bucket page of the web UI paginates (25 to 1000 objects per page, previous and next page) and lets
  you select objects and folders to delete them in one request; a selected folder deletes every object inside it.

### Changed
- **ui**: an empty list that a filter hides says so and offers to clear the filter (OpenSSM parameters,
  OpenTickets issues) instead of proposing to create a row; OpenSQS says "No queues yet." like every other list.
- **ui**: sorting and paging on every main list page: OpenSQS queues, OpenIAM groups, roles and policies, and
  OpenSSM documents and KMS keys join the lists that already had them (parameters, Run Command, Session Manager,
  users, repositories, buckets, applications). The bucket page's pager uses the same "Next" label.
- **ui**: every service UI and the console meet the 3:1 contrast floor on control boundaries in the dark and light
  themes: secondary, danger and warning buttons, the OpenFlags switch and the OpenTickets controls carry a visible
  edge. The sidebar service glyph is a plain category swatch (its 7.5px label was unreadable), the brand mark and
  the console tile glyphs are 11px, and the OpenTickets and OpenCloudWatch dashboard styles use the shared tokens.
- **ui**: clearer labels and help text in every service UI and the console. The SQS queue page shows plain
  attribute names with units (seconds, bytes) and keeps the AWS attribute name as a hint; every form control has
  a label; settings like bake time, growth factor, hash attribute, approval timeout, parameter tier and the IAM
  simulator inputs get a short hint; empty lists say what to do next; generic buttons name their action
  (`Run command`, `Add tag`, `Create key`, ...).
- **ui**: list pages sort by column and page (25 to 250 rows per page): OpenSSM parameters, Run Command and
  Session Manager, OpenIAM users, OpenECR repositories, OpenS3 buckets, OpenFlags and OpenCodeDeploy applications.
  The Run Command and Session Manager lists and the OpenFlags application list no longer stop at their first
  engine page. OpenECR pull-through cache rules can be deleted in bulk.

### Added
- **ui**: shared sorting and paging for list pages (`ui.NewList`, `ui.SortBy`, `ui.PageSlice`,
  `{{sortHeader}}`, `{{pager}}`); see docs/server-components.md.

- **ui**: an error shown by a page (a refused action, a failed save) says what went wrong in words; the AWS
  error code (`ApplicationDoesNotExistException: …`) no longer leads the message in OpenCodeDeploy, OpenSQS and
  OpenCloudWatch.
- **kv**: `Scan` and `ScanReverse` hand their callback a `skip` function that jumps over keys the caller does not
  need, without reading them.
- **s3, kv**: on the PostgreSQL backend, every OpenS3 request that touches object data (`ListObjectsV2`,
  `PutObject`, `DeleteObject`, the version listings) failed with HTTP 500 since v0.12.0
  (`ERROR: invalid byte sequence for encoding "UTF8": 0x00 (SQLSTATE 22021)`). Object keys hold a NUL byte, and
  the key range was sent to PostgreSQL as text; it is sent as bytes again. Bucket-level calls were not affected (#81).

### Changed
- **ci**: the kv conformance suite and an OpenS3 regression test now run against a real PostgreSQL 17 in CI and in
  the release checks. They were skipped before, because no database was available, which is how the regression
  above reached a release.

### Added
- **all UIs**: row selection with bulk actions on list pages. Select rows (select all, shift-click ranges), then
  apply one action to all of them; the result says how many were handled and which ones were refused and why.
  OpenIAM (users, groups, roles, customer managed policies, identity providers: delete), OpenSSM (parameters and
  documents: delete; instances: deregister; activations: delete; commands: cancel; sessions: terminate), OpenTickets
  (issues: set status, assign, archive, restore, delete), OpenFlags (applications, deployment strategies, SDK keys:
  delete), OpenSQS (queues: purge, delete), OpenS3 (buckets: delete), OpenCloudWatch (dashboards: delete), OpenECR
  (repositories and images: delete) and OpenCodeDeploy (applications: delete). Shared helpers `ui.SelectCell`,
  `ui.SelectCellForm`, `ui.BulkBar` and `ui.ParseBulk`; see `docs/server-components.md`.
- **performance**: list pages read one page instead of every record. `kv.Reader.Scan`, `ScanReverse` and
  `ScanJSON` stream records and stop early; IAM entity listings, CloudWatch dashboards, AppConfig deployments and
  hosted configuration versions, and OpenTickets webhook deliveries and issue events paginate with a key cursor
  (tokens issued before stay valid). IAM policy attachment counts come from a maintained index, OpenSSM parameter
  and command listings no longer re-read each row, `ListIssues` decodes a compact header, and webhook deliveries
  are found through a due index and claimed with a lease so concurrent workers never deliver one twice.
- **cloudwatch**: dashboards (#68). `PutDashboard`, `GetDashboard`, `ListDashboards` and `DeleteDashboards` on the
  three wire protocols, in the CloudWatch dashboard body format with AWS validation (`InvalidParameterInput` with
  `DashboardValidationMessages`); bodies are stored byte for byte so the Terraform `aws_cloudwatch_dashboard`
  resource (provider v5 and v6) creates, reads without drift, imports and destroys them. OpenIAM actions on
  `arn:aws:cloudwatch::<account>:dashboard/<name>`. `GetMetricData` accepts Metrics Insights `SELECT` queries
  (`FROM` / `SCHEMA`, `WHERE`, `GROUP BY`, `ORDER BY`, `LIMIT`), usable by metric math as arrays. Widgets mix
  CloudWatch metrics, metric math, Metrics Insights and PromQL (`"queryLanguage": "PromQL"`, an openaws extension).
  Web UI: dashboard list, drag-and-drop grid editor with widget picker, live preview and query builder, time series,
  single value, gauge, bar, pie, table, heatmap, text, alarm and explorer widgets, template variables, time range
  and variables in the URL, alarm annotations, JSON tab, *Export as Terraform*, *Add to dashboard* from a metric,
  built-in Host / Kubernetes / Proxmox / OpenCloudWatch dashboards, and revocable read-only share links. New
  `docs/cloudwatch/dashboards.md`; the Terraform example and tab include a dashboard.
- **all UIs**: `sharedui.Server.SetPublic` serves a path prefix without sign-in (GET only), for pages that
  authenticate themselves (OpenCloudWatch dashboard share links).
- **all UIs**: a **Refresh** control in the panel header of every service and console page (#69): *Refresh*
  re-renders the page content in place (`X-OpenAWS-Partial: 1`, no full reload; scroll, focus, open sections and
  typed values are kept), an auto-refresh interval (Off / 5s / 10s / 30s / 1m, remembered per service; OpenSQS
  defaults to 5s) that pauses while the tab is hidden or a form is being edited, and a "Last updated" status with
  retry and "Session expired" states. It works inside the console without reloading it. Static pages (Terraform,
  CLI setup, forms) opt out with `Page.HideRefreshControl`. It replaces the OpenSQS side-bar *Auto-refresh* toggle
  (`Base.ShowRefreshToggle` is now `Base.DefaultRefresh`) and the pages' `<meta http-equiv="refresh">` reloads
  (`Page.Refresh` now sets the live page's auto-refresh interval).
- **all services**: STS temporary credentials (SigV4 + session token, e.g. IRSA / Kubernetes pod identity from
  `AssumeRoleWithWebIdentity`) are accepted on every route that takes an access key, not only the SigV4 API (#64):
  - **cloudwatch**: remote_write, OTLP/HTTP, Datadog and the Prometheus query API accept AWS SigV4 (signing service
    `monitoring`, or `aps`, the default of the Prometheus / Grafana Alloy `sigv4` clients); OTLP/gRPC accepts SigV4
    in the gRPC metadata; temporary keys also work as API keys with the `X-Amz-Security-Token` header. With OpenIAM,
    writes require `cloudwatch:PutMetricData`, the query API `cloudwatch:GetMetricData` (it required
    `PutMetricData` before), and metrics go to the identity's account. New example
    `examples/cloudwatch/alloy-irsa` (Alloy `prometheus.remote_write` + `sigv4` with IRSA env vars).
  - **ecr**: registry basic auth (`ecr.registryBasicAuth`) accepts the session token in the `X-Amz-Security-Token`
    header; `GetAuthorizationToken` tokens keep carrying it.
  - **all UIs**: the sign-in form has an optional *Session token* field; the UI session ends when the credentials
    expire.
  - **server**: `iamauth.SigV4Verifier` verifies SigV4 (header or presigned) for routes outside the API middleware
    and authorizes an action (shared `middleware.VerifyRequest`, same checks as the middleware);
    `iamauth.Enforcement.CheckKey` takes the session token; test helper `iamauth/iamauthtest` (real OpenIAM with
    an OIDC provider).
- **all services**: a **Terraform** tab in every service web UI, next to Credentials and Metrics: the
  `hashicorp/aws` provider block with the endpoint filled in from the server's URL, credential variables and the
  `skip_*` flags, plus the service's runnable `examples/<svc>/terraform/main.tf` (embedded, so the tab cannot drift)
  with copy buttons. OpenTickets explains it has no `hashicorp/aws` resources. The tab and the example are part of
  the service pattern: the scaffold generates the tab and `tools/services:check` enforces it.
- **all services**: LLM-oriented API documentation at `/llm.txt` (alias `/llms.txt`) on the API and UI ports of
  every service and the console, served without sign-in: endpoint, SigV4, protocol, every action with its key
  parameters, examples and doc links (`apps/go/<svc>/server/llm.txt`, shared `serverbase.WithLLMDoc`). The file is
  part of the service pattern: the scaffold generates it and `tools/services:check` fails when it is missing or does
  not name every action of `docs/<svc>/api-reference.md`.
- **codedeploy**: deployments waiting for approval are easy to find in the console: a count in the home page
  header and per application, a *Waiting for approval* list (application, group, revision, creator, time left
  before the deployment stops) with inline **Approve** / **Reject** on the home, application and group pages,
  and the time left on the deployment page. With OpenIAM, the buttons require `codedeploy:ContinueDeployment`
  / `codedeploy:StopDeployment` for the signed-in principal (#54).
- **codedeploy**: auto-approved deployments (#55): `CreateDeployment` accepts `autoApprove: true` (or the
  `X-Openaws-Auto-Approve: true` header for AWS SDKs) to skip a group's approval gate, allowed only for callers
  that also hold `codedeploy:ContinueDeployment` on the group (`AccessDenied` otherwise); the console's group
  create and edit forms set *Require approval* (with the wait) or *Auto-approve*; deployments record
  `createdBy`, `approvalMode` (`manual` | `auto-deployment` | `auto-group`) and `approvedBy`, returned by
  `GetDeployment` with `readyUntil` and shown in the console.
- **server**: `iamauth.Enforcement.AuthorizeUI` authorizes one action for the principal signed in to a service
  UI (OpenIAM sign-ins keep their identity in `ui.Principal.Identity`).
- **docs**: a **Terraform** section in every service README (provider setup, example resources, supported
  resources, caveats) and a runnable `examples/<svc>/terraform/main.tf` per service, tested with provider v5 and v6.
- **sqs**: the `RedriveAllowPolicy` queue attribute (`aws_sqs_queue_redrive_allow_policy`).
- **s3**: anonymous (unsigned) requests authorized by public bucket policies, like AWS. With `s3.anonymousAccess`
  (default `true`, env `S3__ANONYMOUSACCESS`), a request without credentials is evaluated as the anonymous
  principal: only bucket policy statements granting `"Principal": "*"` (or `{"AWS": "*"}`) allow it, an explicit
  `Deny` wins, identity policies never apply and bucket administration (policy, ACLs, deletion, ...) is always
  denied. `GetObject`/`HeadObject` of a missing key returns 403 unless `s3:ListBucket` is also public (then 404),
  so nginx `proxy_pass` to a public bucket works. Without a public policy unsigned requests still get 403;
  signed requests are unchanged. The shared SigV4 middleware gains the `AuthOptions.Anonymous` hook and
  `iamauth.Authorizer.CheckAnonymous`.

### Fixed
- **sqs**: OpenSQS stays fast with many messages, and its message counts are right (#75). The web UI no longer
  times out ("The sqs service UI is unreachable: EOF") while workers poll.
  - SQLite: the `visible_at` index never matched (it was `(queue_name, visible_at)`), so every receive, count and
    peek scanned the whole table; it is replaced by covering `visible_at`, `sent_timestamp` and received-message
    indexes. A receive claims its messages in one transaction. Every connection now gets `busy_timeout`, WAL,
    `synchronous=NORMAL` (commits no longer wait for an fsync, which took 200-800 ms per request on slow disks)
    and `_txlock=immediate` (only the first connection had WAL before). Counts and peeks no longer wait behind
    receives.
  - All stores: `DeleteMessage` and `ChangeMessageVisibility` find the message from its receipt handle instead of
    scanning the queue (badger, memory), the three counts come from one read (`GetQueueAttributes`, web UI),
    retention expiry runs at most every 30s instead of on every receive, and a send wakes every long-polling
    receiver (the memory store woke one, SQLite and badger polled every 200 ms); a long poll also returns a delayed
    message as soon as it becomes visible, and a FIFO group as soon as its in-flight message is deleted.
  - Counts: messages past their retention period are no longer counted (nor received or peeked) before they are
    deleted, and the memory store no longer shares the sent message with the caller (data race).
  - `kvsqlite.OpenDB` applies the same pragmas for every service on SQLite.
- **all UIs**: long values (CloudWatch dimensions, ARNs, S3 keys, ECR digests, SSM values, SQS bodies, CodeDeploy
  revisions, flag values) no longer make the whole page scroll sideways (#70). Every table scrolls inside its own
  box with a sticky header, and the content panel never grows past the viewport. Long cells wrap (`.cell-wrap`),
  clamp to 3 lines (`.cell-clamp`) or are truncated with the full value in their title and a copy button (new
  `copyCell` / `copyLink` template helpers, replacing `.url-cell` and `.body-cell`); `middle` shortens a value
  keeping both ends.
- **cloudwatch**: dimensions are shown as wrapping `name=value` chips on the namespace, alarm and metric pages,
  long values shortened in the middle (full value on hover), the rest behind "+N more"; clicking a chip adds it to
  the filter, which now matches every space-separated term.
- **s3**: the web UI no longer double-encodes the prefix in folder links (`enola/` became `enola%2F`, so every
  folder looked empty), the **Next page** link, the upload form and object/download links; bucket names in links
  are path-escaped (#63).
- **cloudwatch**: the web UI no longer double-encodes the `account` query parameter in its links and forms.
- **s3**: S3 Control requests (`ListTagsForResource`, `TagResource`, `UntagResource`) from the AWS SDK and
  Terraform provider v6 no longer fail with `SignatureDoesNotMatch`: like the SDK (its s3control endpoint rules
  disable double encoding), OpenS3 verifies the escaped path encoded once. The docs no longer claim that
  `skip_requesting_account_id` avoids S3 Control.
- **sqs**: `SetQueueAttributes` with an empty `RedrivePolicy` removes the dead-letter queue instead of failing
  (Terraform deletes `aws_sqs_queue_redrive_policy` this way), and a `RedrivePolicy` set, changed or removed
  after creation now takes effect immediately (the stores kept the redrive settings of `CreateQueue`).
- **codedeploy**: `CreateDeploymentGroup`/`UpdateDeploymentGroup` read the AWS member
  `onPremisesInstanceTagFilters` (on-premises tag filters were dropped), and tag actions accept ARNs without an
  account (`arn:aws:codedeploy:<region>::application:<name>`, what Terraform builds with
  `skip_requesting_account_id`).
- **flags**: tag actions accept ARNs without an account (Terraform with `skip_requesting_account_id`), and like
  AppConfig a hosted configuration version that is still deployed can be deleted: environments keep serving it
  until the next deployment (Terraform destroy of `aws_appconfig_hosted_configuration_version` failed with 409).
- **codedeploy**: deployment groups store and return `outdatedInstancesStrategy` (default `UPDATE`, like AWS) and
  `terminationHookEnabled`, so Terraform `aws_codedeploy_deployment_group` shows no drift.

## v0.7.0 (2026-12-02) and the earlier releases since 2026-11-29

### Added
- **terraform**: the official Terraform `hashicorp/aws` provider (v5 and v6) works against openaws with custom
  endpoints; see the new [docs/terraform.md](docs/terraform.md) (supported resources, provider block, S3 state
  backend on OpenS3).
- **cloudwatch**: metric alarms over RPCv2 CBOR, JSON 1.0 and Query: `PutMetricAlarm` (single metric or metric math,
  `ThresholdMetricId`), `DescribeAlarms`, `DescribeAlarmsForMetric`, `DeleteAlarms`, `SetAlarmState`,
  `EnableAlarmActions`/`DisableAlarmActions`, `DescribeAlarmHistory`, and `TagResource`/`UntagResource`/
  `ListTagsForResource` on alarm ARNs, so Terraform `aws_cloudwatch_metric_alarm` works. A background evaluator
  (`alarms.evaluationIntervalSeconds`, default 60s) honours `EvaluationPeriods`, `DatapointsToAlarm` and
  `TreatMissingData`; actions are recorded in the history but not delivered. OpenIAM authorizes alarm actions on
  alarm ARNs; the web UI has an Alarms page.
- **iam**: instance profiles (`CreateInstanceProfile`, `GetInstanceProfile`, `DeleteInstanceProfile`,
  `ListInstanceProfiles`, `ListInstanceProfilesForRole`, `AddRoleToInstanceProfile`,
  `RemoveRoleFromInstanceProfile`, `TagInstanceProfile`, `UntagInstanceProfile`, `ListInstanceProfileTags`).
  `DeleteRole` returns `DeleteConflict` while the role is in an instance profile, like AWS. Terraform
  `aws_iam_role` destroy and `aws_iam_instance_profile` now work.
- **s3**: the S3 Control `ListTagsForResource`, `TagResource` and `UntagResource` operations on bucket ARNs
  (including the SDK's `<account>.` host prefix), sharing tags with Get/Put/DeleteBucketTagging, so Terraform
  provider v6 manages `aws_s3_bucket`. `CreateBucket` applies `CreateBucketConfiguration` `Tags`. OpenIAM checks
  them as `s3:ListTagsForResource`/`s3:TagResource`/`s3:UntagResource`.
- **ecr**: static registry login. With `ecr.registryBasicAuth: true` the `/v2/` endpoint also accepts HTTP Basic
  `<AccessKeyId>:<secret>` (`docker login -u <key> -p <secret>`), authenticated like SigV4 (OpenIAM when enabled)
  and authorized per request: CI, k3s `registries.yaml` and Kubernetes pull secrets no longer expire every
  `authTokenTtlHours`.
- **ecr**: create-on-push. With `ecr.createOnPush: true` the first push to a missing repository creates it
  (authorized as `ecr:CreateRepository`), so `docker push` / crane / rules_oci `oci_push` work without a
  `create-repository` step.
- **iam**: `sts:AssumeRoleWithWebIdentity` (IRSA for Kubernetes, k3s, kind, ...). Pods exchange their projected
  ServiceAccount token for role credentials with the standard `AWS_ROLE_ARN` / `AWS_WEB_IDENTITY_TOKEN_FILE`
  variables; the call is unsigned, the token (RS256/ES256, `kid`, `iss`, `aud`, `exp`) and the role trust policy
  (`Principal.Federated`, conditions on `<issuer>:sub`, `:aud`, `:kubernetes.io/namespace`, ...) authorize it.
  Rate-limited to 60 calls per minute per provider and subject.
- **iam**: OpenID Connect providers: `CreateOpenIDConnectProvider`, `Get`, `List`, `Delete`, client IDs,
  thumbprints and tags. Signing keys are fetched from the issuer's discovery document like AWS (thumbprints trust
  self-signed issuers); the `PutOpenIDConnectProviderJWKS` extension, the new **Identity providers** UI page and
  `openaws iam put-oidc-jwks` upload them for issuers OpenIAM cannot reach.
- **iam**: the policy language supports `"Principal": {"Federated": ...}` and `aws:FederatedProvider`.
- **codedeploy**: AWS SDK compatibility. The API accepts the AWS `CodeDeploy_20141006.` `X-Amz-Target` prefix and
  Smithy RPCv2 CBOR (`POST /service/CodeDeploy_20141006/operation/<Action>`, what current AWS SDKs send) besides
  AWS JSON 1.1 with `OpenCodeDeploy.`. Responses follow the AWS shapes (`application`, `deploymentInfo`,
  `deploymentGroupInfo`, `deploymentConfigInfo`, name lists for `List*`, tags as `[{Key, Value}]`).
- **codedeploy**: external lifecycle hooks. A deployment group tagged `openaws:lifecycle=external` no longer
  simulates lifecycle events: each event waits for `PutLifecycleEventHookExecutionStatus` (addressed by
  `lifecycleEventHookExecutionId` = `<targetId>/<lifecycleEventName>`), and an event still running after
  `openaws:hook-timeout-seconds` (default 3600) fails the deployment. CI or a custom agent drives the deployment.
- **codedeploy**: approval gate. A deployment group's
  `blueGreenDeploymentConfiguration.deploymentReadyOption` with `actionOnTimeout: STOP_DEPLOYMENT` makes new
  deployments wait in `Ready` until `ContinueDeployment` (or **Approve** in the web UI); **Reject** /
  `StopDeployment` stops them, and they stop after `waitTimeInMinutes` (0: wait forever).
- **codedeploy**: the deployment page shows String revisions and links a deployment to its rollback; a hook
  reported `Failed` without a reason gets a default one.
- **codedeploy**: automatic rollback. `autoRollbackConfiguration` (on the group or the deployment) with
  `DEPLOYMENT_FAILURE` / `DEPLOYMENT_STOP_ON_REQUEST` starts a rollback deployment of the group's last successful
  revision (creator `codeDeployRollback`, no approval) and links both through `rollbackInfo`.
- **console**: a CLI setup page (`/cli-setup`, also in the account menu and on the home page) that generates an AWS
  CLI/SDK profile for the connected services: `aws configure set` commands, `~/.aws/config` and
  `~/.aws/credentials` blocks with a `services` section (`endpoint_url` per AWS service ID: `iam` + `sts` for
  OpenIAM, `appconfig` + `appconfigdata` for OpenFlags) and `AWS_ENDPOINT_URL_<SERVICE>` variables. The secret
  access key never reaches the console.
- **ui** (every service): when OpenIAM is enforced, the sign-in page asks for an OpenIAM key and the Credentials
  page explains that OpenIAM manages access keys and the service's own keys are not used; it no longer offers to
  create keys there (`POST /credentials` is refused with an explanation). Services register `iamManaged` with the
  console, which redirects `/services/<svc>/credentials` to OpenIAM's Credentials page and labels the tile
  "Keys managed by OpenIAM".

### Changed
- **codedeploy** (breaking, AWS wire compatibility): `GetApplication`/`GetDeployment`/`GetDeploymentGroup`/
  `GetDeploymentConfig` wrap their result (`application`, `deploymentInfo`, `deploymentGroupInfo`,
  `deploymentConfigInfo`); `ListApplications`/`ListDeploymentGroups`/`ListDeploymentConfigs` return names;
  `ListTagsForResource` returns `[{Key, Value}]`; `StopDeployment` returns `{status, statusMessage}`;
  `GetApplicationRevision`/`ListApplicationRevisions` return AWS `RevisionLocation`s; deployments report `creator`
  (stored `deploymentCreator` records are still read); `rollbackInfo.rollbackTriggeringInstances` became
  `rollbackTriggeringDeploymentId`; deployment groups no longer echo `tags` (use `ListTagsForResource`).
- **ui** (every service and the console): a cloud-console redesign of the shared Web UI. An app frame with a left
  sidebar (brand, search across every service and page with `/` or Ctrl/Cmd+K, the service's pages, every connected
  service, the account menu and the theme switch) that collapses to an icon rail, and the content in an inset panel
  with a breadcrumb; a console home with service tiles by category. The design system follows the Vibe-Cyber guidelines (system fonts, 11–14px type, 4/6/8px spacing,
  32/24px controls, borderless-shadow 10px cards, underline tabs, soft-square status dots, graphite with a
  safety-orange accent) in light and dark, and motion runs on GSAP and CSS motion tokens (75ms press, 140ms fades,
  200/260ms panels on a soft ease-out) with a designed reduced-motion variant. GSAP is served from the binary, so the
  UI makes no external requests. Existing service templates render unchanged.
- **ui**: review fixes across the console and every service: AA contrast in both themes, forced-colors edges, an
  inline field error that keeps the submitted values (`Page.Form`/`Page.FieldErrors`), a busy state on submit, an
  HTML "Page not found" page, multi-level breadcrumbs (`Page.Crumbs`), one collapsed "Connect with the AWS CLI"
  block per service home, collapsed create forms behind a header "Create …" button, one primary action per page,
  menus and search that can be reopened mid-close, and an accessible CloudWatch chart (text summary, data table,
  range and statistic in the URL).
- **console**: the Access keys page lists every key once with the services that hold it; the home page drops the
  stat strip and status badges; page names match their nav entries.

### Fixed
- **sqs**: `GetQueueAttributes` with `All` returns `RedrivePolicy`, `Policy` and the KMS/FIFO throughput attributes
  when they are set (Terraform's redrive waiter no longer hangs), and omits unset optional attributes like AWS.
- **sqs**: `CreateQueue` applies its tags (`tags` in JSON, `Tag.N.*` in Query) when it creates the queue, so
  Terraform no longer shows perpetual tag drift. Queue URLs use `https://` when `server.tls.enabled`.
- **ecr**: `DescribeRepositories`/`CreateRepository` always return `imageScanningConfiguration` and
  `encryptionConfiguration`, like AWS (no Terraform drift on `image_scanning_configuration`).
- **codedeploy**: `ListTagsForResource`/`TagResource`/`UntagResource` accept the AWS deployment group ARN form
  `deploymentgroup:<app>/<group>` (what Terraform builds); `minimumHealthyHosts` is serialized as
  `{type, value}` like AWS, so `GetDeploymentConfig` no longer returns it empty to the SDKs.
- **sqs**: viewing a queue in the web UI no longer receives its messages (it raised their receive count on every
  view and refresh and could push them to a dead-letter queue). Stores gain `PeekMessages` and
  `DeleteMessageByID`; the UI deletes a shown message by ID. The queue list keeps a stable order and its
  auto-refresh now updates the counts.
- **codedeploy**: the Applications page shows the API endpoint.
- **ecr**: image pushes no longer hang. The API server had 30 s read/write deadlines, so any layer upload (or
  download) taking longer — a large layer, a slow link, a reverse proxy in front — was cut off with `400
  BLOB_UPLOAD_INVALID` and docker/crane/`oci_push` waited forever. The API server now has no read/write deadline
  (like OpenS3); AWS JSON API request bodies keep a 30 s read deadline, and the 5 s header and 120 s idle
  timeouts still bound idle clients. A go-containerregistry
  push/pull integration test covers the registry path used by crane and rules_oci.

### Added
- **s3** (OpenS3): a new service that replicates Amazon S3 on the S3 REST API (restXml, path-style and
  virtual-hosted-style), so `aws s3`, `aws s3api` and the AWS SDKs work unchanged. It covers buckets
  (versioning, tags, policies, CORS, location; ACLs disabled), objects (`PutObject`, `GetObject`,
  `HeadObject`, `DeleteObject`, `DeleteObjects`, `CopyObject`, tagging, `GetObjectAttributes`) with user
  metadata, range and `partNumber` reads, conditional reads and writes (`If-Match`, `If-None-Match: *`, ...),
  versioning with delete markers, multipart uploads (including `UploadPartCopy`, composite and full-object
  checksums), `ListObjects`/`ListObjectsV2`/`ListObjectVersions`/`ListMultipartUploads`/`ListParts` with
  delimiters and pagination, flexible checksums (CRC32, CRC32C, CRC64NVME, SHA1, SHA256, header or aws-chunked
  trailer) and Content-MD5. Metadata uses the shared kv store; object bodies live in a memory or filesystem
  data store with a background GC. It ships a bucket/object browser UI, a Helm chart, examples, an OpenIAM
  mapper (`s3:GetObject`, `s3:ListBucket`, ... on bucket/object ARNs with bucket policies) and the
  `AmazonS3FullAccess` / `AmazonS3ReadOnlyAccess` managed policies.
- **server/middleware**: `AuthOptions.StreamingBody` (S3-style signed `X-Amz-Content-Sha256` without
  buffering the body, `UNSIGNED-PAYLOAD`, aws-chunked with chunk/trailer signature verification through
  `NewChunkedReader`) and `AuthOptions.AllowPresignedURLs` (query-string SigV4).
- **ecr** (OpenECR): a new service that replicates Amazon ECR on the AWS JSON 1.1 protocol and
  serves the OCI Distribution API (`/v2/`) on the same port, so `aws ecr` and
  `docker login / push / pull` work unchanged. It covers repositories (tag immutability,
  scan-on-push, encryption configuration, tags), images (`PutImage`, `ListImages`,
  `DescribeImages`, `BatchGetImage`, `BatchDeleteImage`, `BatchCheckLayerAvailability`,
  `GetDownloadUrlForLayer`), `GetAuthorizationToken` (HMAC-signed 12h tokens used as the
  `docker login` password), repository and registry policies, lifecycle policies with preview and
  a background evaluator, image scan state, pull-through cache rules (Docker Hub, GHCR, Quay,
  any OCI registry), registry settings, and a background blob GC. Image blobs live in a
  pluggable store (filesystem, S3-compatible, memory) while metadata uses the shared kv store.
  It ships a web UI (repositories, images with push commands, policy and lifecycle editors,
  pull-through rules, registry settings), a Helm chart, examples and IAM managed policies
  (`AmazonEC2ContainerRegistryFullAccess`, `...ReadOnly`, `...PowerUser`).
- **codedeploy** (OpenCodeDeploy): a new service that replicates AWS CodeDeploy on the AWS JSON 1.1
  protocol, compatible with the AWS CLI and SDKs. It covers applications, deployment groups (EC2 tag
  filters, Auto Scaling group names, alarm and trigger configurations), deployment configurations
  (the `CodeDeployDefault.*` built-ins plus custom minimum-healthy-hosts configurations),
  application revisions (S3, GitHub, String and AppSpecContent locations), and deployments with the
  full in-place lifecycle event list per instance (`ApplicationStop` … `ValidateService`), batch
  progression respecting minimum healthy hosts, `PutLifecycleEventHookExecutionStatus`,
  `StopDeployment`, `BatchGetDeployments`, deployment targets and tags. It ships a web UI
  (applications, deployment groups, deployments with per-instance lifecycle events, deployment
  configurations), a Helm chart and examples.
- **Release all** workflow (`.github/workflows/release-all.yml`) and `tools/release --all vX.Y.Z`. They release every
  service and component of `services.yaml` at one version. One commit bumps every chart, the umbrella chart and its
  lock. Then the tool creates the tags `vX.Y.Z` and `<name>/vX.Y.Z` in one atomic push, pushes every image as
  `:vX.Y.Z` and `:latest`, and creates one GitHub Release with the changes of each service. The workflow runs the
  services check, the tests and the Helm tests first, and supports dry-run, draft, pre-release and resume.
- **iam** (OpenIAM): a new service that replicates AWS IAM and STS on the Query protocol, compatible with the
  AWS CLI and SDKs. It covers users, groups, roles, customer and AWS managed policies (with versions),
  inline policies, permissions boundaries, tags, access keys, `SimulatePrincipalPolicy` /
  `SimulateCustomPolicy`, `GetAccountSummary`, and STS `GetCallerIdentity`, `AssumeRole` (trust policies,
  session policies, session tags, source identity, external ID, role chaining), `GetSessionToken` and
  `GetFederationToken`. It ships a web UI with a policy simulator, a `startup:` seeding section, a Helm
  chart and examples.
- OpenIAM enforcement on every service: with `openaws.iam.url` (`OPENAWS__IAM__URL`) and the shared
  token, ssm, sqs, cloudwatch, tickets and flags authenticate access keys with OpenIAM (SigV4 signing keys;
  the secret never leaves OpenIAM) and authorize each request as `<service>:<Action>` on the resource
  ARNs. Evaluation covers explicit deny, permissions boundaries, session policies, resource policies
  (SQS queue policies), resource and request tags, and the global condition keys. The CloudWatch
  intakes require `cloudwatch:PutMetricData`. The Helm umbrella chart enables it with
  `iam.enabled` + `global.openaws.iamEnabled`; the compose stacks with `OPENAWS_IAM_URL`.
- `pkgs/v1/common/iampolicy` (shared policy language and evaluator) and `pkgs/v1/server/iamauth`
  (OpenIAM client, internal API, request authorizer).

### Changed
- `pkgs/v1/server/middleware`: `AuthOptions` gained `IAM` (key resolver), `Authorize`, `AdditionalServices`
  and `AccessDeniedCode`; the legacy query-auth secret comparison is now constant-time.
- sqs: authentication errors use the protocol of the request (JSON for AWS JSON clients, XML for Query).
- The service pattern includes `apps/go/<svc>/server/iam_authorizer.go` and `iamauth.Setup` in `main.go`
  (generated by the scaffold, enforced by `tools/services:check`).
- `tools/scaffold`: generated services now follow the full service pattern: storage on the shared kv store
  (memory, SQLite, Badger, Postgres) with the domain engine on a `kv.Store`, sqlite + persistence in
  `values.prod.yaml`, compose / Kubernetes / quick-start examples, and registration in the local compose stack
  (`apps/docker_compose/openaws`) and `examples/openaws/docker-compose.yml`. Generated `.sh` files are executable.
- `tools/services:check` also enforces the chart `NOTES.txt`, `docs/<svc>/AGENTS.md`, `examples/<svc>/README.md`,
  the shared config sections (`requestLogging`, `rateLimit`, `auth`, ..., `<svc>.storageType`) in `config.yaml` and
  the chart values, and that every service runs in both compose stacks.
- `AGENTS.md`, `.github/copilot-instructions.md` and `docs/adding-a-service.md` describe the service pattern and
  require changing it everywhere at once.
- `tools/release`: when the Helm chart version bump cannot be pushed to a protected `main`, the release tool pushes
  it to `release/<tag>`, opens a pull request and merges it (the release workflows get `pull-requests: write`).

### Security
- **All services: the web UIs now require a sign-in.** Until now every service UI (ports `93x1`/`94x1`) served
  every page and action without authentication and bypassed OpenIAM: anyone who could reach the IAM UI could create
  root access keys (root on every service when OpenIAM is enforced), and anyone who could reach the SSM, SQS, S3,
  ... UIs could read decrypted SecureStrings, message bodies and objects, or change and delete data. The shared UI
  server (`pkgs/v1/server/ui`) now has a sign-in gate (`/login`, session cookie, `/logout`) configured with
  `SetAuth(iamauth.UIAuth(...))`, and denies every request when it is not configured:
  - with `auth.enabled: true`, sign in with an access key from the service's credential store;
  - with OpenIAM (`openaws.iam.url`), sign in with an OpenIAM key whose principal is allowed `<svc>:*` on `*`
    (SSM also `kms:*`) with no `Deny` on the service; the IAM UI requires `iam:*`;
  - the console proxy signs in with `Authorization: Bearer <openaws.token>`, so proxied UIs keep working;
  - `/credentials` (root access keys on OpenIAM) is limited to root principals and the console token;
  - with `auth.enabled: false`, the UI stays open like the API.

  Sign-ins, failures and credential changes are logged with the principal and client address.
  `tools/services:check` and the scaffold enforce `SetAuth` on every service. If you exposed a UI port, follow
  "If a web UI was exposed" in `SECURITY.md` (rotate the secrets, audit access keys and OpenIAM).
- **All services: `ui.allowedHosts`** (env `UI__ALLOWEDHOSTS=a,b`) restricts the `Host` names a UI answers to
  (`421` otherwise), which defeats DNS rebinding. Config env overrides now accept comma-separated string lists.
- **Console proxy:** a service accepts its `openaws.token` and `openaws.console.token` from the console; when the
  console's token matches neither, the page says so (and the service logs it) instead of a bare sign-in form.
- **Safer deployment defaults:**
  - Helm: `networkPolicy.enabled` is now `true`. The API, metrics, health and extra ports stay open; the UI port only
    accepts the openaws console pods and `networkPolicy.ui.from` (`ingress.allowAll: true` restores allow-all).
  - Helm: the UI port is only on the Service when the service registers with a console or `service.exposeUI: true`;
    an ingress to `port: ui` requires `ingress.allowUI: true`. NOTES show `kubectl port-forward deploy/...` instead.
  - Compose: `examples/openaws` no longer publishes UI ports (UIs go through the console) and sets
    `UI__ALLOWEDHOSTS`; the dev stack and the per-service examples bind UI ports to `127.0.0.1`.
  - The Kubernetes examples bootstrap the first access key with the admin API (`OPENAWS__TOKEN`) instead of the UI.
- **ecr**: fixed a path traversal through OCI blob digests. A digest such as `sha256:..%2F..%2Fetc%2Fpasswd`
  on `/v2/<name>/blobs/<digest>` (GET/HEAD/DELETE) or in the `mount`/`digest` upload parameters reached the
  filesystem blob store unvalidated, letting any registry token holder read, probe or delete files outside the
  blob root. The registry now answers `400 DIGEST_INVALID` for any digest that is not `sha256:<64 lowercase hex>`,
  the engine (`GetBlob`, `PutBlob`, `MountBlob`, `CompleteLayerUpload`, `BatchCheckLayerAvailability`,
  `GetDownloadUrlForLayer`, pull-through) rejects it with `InvalidParameterException`, and the memory, filesystem
  and S3 blob stores fail closed with `blob.ErrInvalidDigest`.
- **s3**: with OpenIAM enabled, `CopyObject` and `UploadPartCopy` now also authorize `s3:GetObject`
  (`s3:GetObjectVersion` for a `versionId`) on the `x-amz-copy-source` object with the source bucket policy.
  Before, only `s3:PutObject` on the destination was checked, so any writer could copy (and then read) objects
  from buckets it had no read access to.
- **server/iamauth**: `Resource.Action` overrides the request action for one resource.
- **ecr**: the OCI Distribution endpoint (`/v2/`) now authorizes every request. Authorization tokens
  from `GetAuthorizationToken` are bound to the caller's access key (and STS session token; they no
  longer outlive temporary credentials) instead of `anonymous`, and are sealed with AES-GCM. Each `/v2/`
  request checks that the key still exists (local credential store, or OpenIAM) and, with OpenIAM, is
  authorized like the ECR API on the repository ARN with the repository policy and tags:
  `ecr:BatchGetImage` (manifest pulls), `ecr:GetDownloadUrlForLayer` / `ecr:BatchCheckLayerAvailability`
  (blobs), `ecr:InitiateLayerUpload` / `ecr:UploadLayerPart` / `ecr:CompleteLayerUpload` (uploads; mounts
  also need pull access to the source repository), `ecr:PutImage`, `ecr:BatchDeleteImage`,
  `ecr:ListImages` (tags) and `ecr:DescribeRepositories` (`_catalog` is filtered). Denied requests get
  OCI `DENIED` (403). Previously a principal allowed only `ecr:GetAuthorizationToken` could push,
  overwrite and delete images in any repository. `DELETE /v2/<name>/blobs/<digest>` now refuses blobs
  still referenced by an image. Tokens issued before the upgrade are invalid: run `docker login` again.
- **server/iamauth**: `Enforcement.ResolveIdentity` / `CheckIdentity` resolve and authorize the current
  identity of an access key for endpoints authenticated by a service-issued token.

## 2026-11-29: ssm v0.2.1, sqs v0.2.2, console v0.2.1, cloudwatch v0.1.0, tickets v0.1.0, flags v0.1.0

Charts: `ssm` 0.2.1, `sqs` 0.2.2, `console` 0.2.1, `cloudwatch` 0.1.0, `tickets` 0.1.0, `flags` 0.1.0,
umbrella `openaws` 0.3.0.

### Added
- **cloudwatch** (OpenCloudWatch): new service. CloudWatch Metrics API (`PutMetricData`, `ListMetrics`,
  `GetMetricData` with metric math, `GetMetricStatistics` with percentile/trimmed statistics) over the Smithy RPC v2
  CBOR, JSON 1.0 and Query protocols; metric intakes for Datadog (`/api/v1/series`, `/api/v2/series` JSON/protobuf,
  distribution points, agent sketches), OpenTelemetry (OTLP/HTTP and OTLP/gRPC), Prometheus remote_write and
  DogStatsD/StatsD (UDP); a Prometheus query API (PromQL subset) for Grafana; per-account storage on the shared kv
  backends with 1-second / 1-minute / 1-hour tiers and mergeable percentile sketches; web UI with metric browser,
  charts and intake setup; Helm chart, compose stack and examples (see [docs/cloudwatch](docs/cloudwatch/README.md)).
- `openaws-common` Helm library: `extraPorts` value for additional container and Service ports (TCP or UDP).
- **tickets** (OpenTickets): new service, a Linear-style issue tracker with an AWS-style API (AWS JSON 1.1
  `OpenTickets.<Action>`, SigV4 signing name `tickets`, ARNs, `MaxResults`/`NextToken`, `ClientToken`
  idempotency, AWS error codes, resource tags). Workspaces, members with roles (linked to access keys),
  teams with `ENG-123` identifiers and workflow states, labels, issues (priorities, estimates, due dates,
  sub-issues, relations, comments, activity history, archive, batch update, filtered search), projects with
  milestones and progress, cycles with rollover, and webhooks with EventBridge-shaped events, HMAC
  signatures, retries and SSRF protection. Storage on the shared kv store (memory, SQLite, Badger, Postgres).
  Linear-style web UI (list and board views with drag and drop, issue page, projects, cycles, settings).
  Helm chart `deploy/helm/tickets`, added to the umbrella chart and to the local compose stack
  (see [docs/tickets](docs/tickets/README.md)). It registers with the openaws console, which proxies its UI.

- **flags** (OpenFlags): new feature flag service compatible with AWS AppConfig and AppConfigData
  (`aws appconfig`, `aws appconfigdata` and the AWS SDKs work unchanged), with GrowthBook-style
  targeting rules, percentage rollouts and A/B experiments stored in the AppConfig flag document.
  Includes gradual deployments with stop/rollback/revert, a server-side evaluation API, SDK keys with a
  GrowthBook-compatible payload endpoint, a Go SDK with local evaluation (`pkgs/v1/flags/client`), version
  diffs, an audit log, startup seeding, and a web UI with one-click per-environment toggles, a rule
  editor and a test-evaluation panel (see [docs/flags](docs/flags/README.md)).
- `pkgs/v1/server/middleware`: `AuthOptions.EscapedPathSigning` verifies SigV4 signatures of restJson1
  requests whose paths contain encoded reserved characters (such as ARNs).
- `tools/scaffold`: new-service generator (`bazel run //tools/scaffold -- new <name> --title ... --aws ...`)
  that creates a complete, convention-conforming service skeleton (server with AWS JSON 1.1 dispatch, SigV4 auth,
  health, metrics and UI servers; `pkgs/v1/<name>` domain stub; Helm thin chart; docs; examples) and registers the
  service in `services.yaml`, the root `BUILD.bazel`, the openaws umbrella chart, `deploy/helm/test.sh` and the
  README services table. Includes unit tests and `tools/scaffold/e2e.sh` (see
  [docs/adding-a-service.md](docs/adding-a-service.md)).
- cloudwatch, flags: `requestLogging` and `rateLimit` config sections (and Helm values), like the other
  services; the scaffold now generates them too.
- cloudwatch, tickets, flags Helm charts: post-install `NOTES.txt` (endpoint, CLI usage, UI, metrics), like ssm
  and sqs; the scaffold now generates it too.
- `examples/tickets/kubernetes` raw manifests; OpenTickets added to `examples/openaws/docker-compose.yml`.

### Fixed
- console: cookies set by proxied service UIs are now kept, scoped to `/services/<name>/` and sent back to that
  service only (they were dropped, so per-user UI state such as the OpenTickets acting member was lost). The
  console session cookie is still never forwarded to services.

### Changed
- Imported [tguidoux/openssm](https://github.com/tguidoux/openssm) and [tguidoux/opensqs](https://github.com/tguidoux/opensqs)
  into the openaws monorepo. Go module is now `github.com/tguidoux/openaws`; images are published as
  `ghcr.io/tguidoux/openaws/<service>-server`.
- Shared storage and credential libraries moved to `pkgs/v1/common`: the transactional kv store
  (with memory/SQLite/Badger/Postgres backends) is now `pkgs/v1/common/kv`, and the SigV4 access-key
  store used by both servers is now `pkgs/v1/common/credentials` (memory/SQLite/Badger/Postgres).
  The previous `pkgs/v1/ssm/kv`, `pkgs/v1/ssm/credentials` and `pkgs/v1/sqs/queue/store/credentials`
  packages are removed; APIs are unchanged.

## ssm (history from tguidoux/openssm)

### [Unreleased]

### [0.1.1] - 2026-11-25

#### Fixed
- Server container image crashed on start because it looked for `/apps/go/server/config.yaml`; it now
  falls back to the config bundled next to the executable.

### [0.1.0] - 2026-11-25

#### Added
- **Parameter Store**: `PutParameter`, `GetParameter`, `GetParameters`, `GetParametersByPath`,
  `DescribeParameters`, `GetParameterHistory`, `DeleteParameter`, `DeleteParameters`,
  `LabelParameterVersion`, `UnlabelParameterVersion`; `String`/`StringList`/`SecureString`, hierarchies,
  versions, labels, tiers (incl. Intelligent-Tiering), `AllowedPattern`, data types, policies, tags.
- **Local KMS** for SecureString values (AES-256-GCM envelope encryption, `alias/aws/ssm`, customer keys).
- **Documents**: `CreateDocument`, `UpdateDocument`, `GetDocument`, `DescribeDocument`, `ListDocuments`,
  `ListDocumentVersions`, `UpdateDocumentDefaultVersion`, `DeleteDocument`; built-in `AWS-*` documents.
- **Managed instances**: hybrid activations, `DescribeInstanceInformation`, `DeregisterManagedInstance`.
- **Run Command**: `SendCommand` (instance IDs or tags), `ListCommands`, `ListCommandInvocations`,
  `GetCommandInvocation`, `CancelCommand`, delivery/execution timeouts.
- **Session Manager**: `StartSession`, `ResumeSession`, `TerminateSession`, `DescribeSessions`, compatible with
  the official `session-manager-plugin`.
- **openssm-agent**: registration, heartbeats, shell/PowerShell commands, PTY sessions.
- Tags for `Parameter`, `Document` and `ManagedInstance`.
- Memory, SQLite and BadgerDB storage behind a shared transactional kv layer.
- SigV4 authentication (`ssm` service), per-action or global rate limiting, Prometheus metrics, Web UI.
- `SECTION__KEY` environment overrides in the config loader.
- Helm chart with optional agent DaemonSet; Docker, Compose and Kubernetes examples.

[Unreleased]: https://github.com/tguidoux/openssm/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/tguidoux/openssm/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/tguidoux/openssm/releases/tag/v0.1.0

## sqs (history from tguidoux/opensqs)

### [Unreleased]

#### Added
- Open-source repository preparation: LICENSE, CONTRIBUTING, CODE_OF_CONDUCT, SECURITY policy
- GitHub Issue templates (bug report, feature request)
- GitHub Pull Request template
- Dependabot configuration for dependency updates
- CODEOWNERS file for automated review requests
- `.editorconfig` for consistent editor formatting
- `.golangci.yml` for Go linting configuration
- Release workflow with tag-triggered builds and container image publishing

### [v0.0.7] - 2025-01-15

#### Added
- Helm chart for Kubernetes deployment (v0.0.7)
- Multi-arch container images (arm64/amd64) with distroless base
- Health check server on port 8001 for non-local environments
- Graceful shutdown with in-flight message handling
- Prometheus metrics endpoint
- Web UI for queue management (local environment)

#### Changed
- Improved request handler pipeline with middleware support
- Enhanced configuration validation

### [v0.0.6] - 2024-12-01

#### Added
- FIFO queue support with message group deduplication
- Dead-letter queue (DLQ) support
- Content-based deduplication
- Visibility timeout management

#### Changed
- Refactored queue store interface for pluggable backends
- Improved HMAC receipt handle signing

### [v0.0.5] - 2024-11-01

#### Added
- JSON Protocol 1.0 support alongside Query Protocol
- Queue attribute management (get/set attributes)
- Message purge operation
- Rate limiting with `golang.org/x/time`

#### Changed
- Migrated to custom `opensqs_go_*` Bazel rules
- Enhanced structured logging throughout

### [v0.0.4] - 2024-10-01

#### Added
- SQS-compatible API with Query Protocol (XML, form-urlencoded)
- In-memory message store with HMAC-signed receipt handles
- Queue manager with lifecycle management (create, delete, list)
- Standard queue operations: send, receive, delete, change visibility
- Configurable message size, queue depth, and rate limits
- Configuration loading from YAML with schema validation
- Environment enum (LOCAL, STAGING, PROD)
- Structured logging package

### [v0.0.1] - 2024-09-01

#### Added
- Initial project structure with Bazel build system
- RFC-001: OpenSQS Server design specification
- Core shared packages: config, environment, logger
