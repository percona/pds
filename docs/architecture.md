# Architecture

How Percona Database Service (PDS) is put together: the processes, who calls
whom with which credential, where state lives, and why a hub with connected
environments is the shape. The [README](../README.md) has the summary and the ways
to run it; [deployment](deployment.md) has the install procedures.

## Components

| Component                 | Runs                                                  | Does                                                                                                                                                                                                    |
| ------------------------- | ----------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| UI (`apps/ui`)            | nginx serving a static React bundle                   | Every product call is `/api` on the same origin. It never calls OpenEverest, Kubernetes, GitHub, PMM or ServiceNow itself.                                                                              |
| Adapter (`adapter`)       | One Go binary, two roles                              | The only backend. Validates, maps profiles to OpenEverest specs, holds login and hub state.                                                                                                             |
| Adapter database          | PostgreSQL, in cluster or external                    | Organizations, password hashes, sessions, environment inventory, join tokens, sealed connection secrets, database history, saved chats.                                                                 |
| OpenEverest and providers | `everest-system` on every cluster that runs databases | Reconciles `Instance` objects into Percona Operator for MySQL (PXC) and PostgreSQL clusters in namespace `pds`. Pinned at 2.0.0-dev.4 with the rest of the platform in `charts/pds/compatibility.yaml`. |
| PMM                       | Connected environment, optional                       | Metrics (VictoriaMetrics behind PMM). A pmm-client sidecar on each database does the scraping. The agent reads PMM. The hub charts the readings the agent posts and does not call PMM itself.           |
| Flux                      | Connected environments only                           | Applies the Instance manifests the hub commits to Git.                                                                                                                                                  |
| GitHub                    | Hub only                                              | One private repository per connected environment holds its desired state.                                                                                                                               |
| AWS                       | Customer accounts, optional                           | A cloud connection lets the hub assume a role in a customer's account and build a managed environment there. See [Cloud connections](#cloud-connections).                                              |
| ServiceNow                | Percona SaaS, optional                                | Support cases through the Percona Connector API.                                                                                                                                                        |
| AI providers              | External, optional                                    | Chat, with a key the customer pastes in the UI.                                                                                                                                                         |
| Sixta Connect             | Sixta (hosted), optional technical preview            | Reads a PostgreSQL or MySQL database from the inputs the control plane sends and answers with findings. Nothing of Sixta runs in an environment. See [Sixta](#sixta).                                  |

### Adapter roles

`ADAPTER_ROLE` picks the process at start. HTTP and agent are the only roles.
An unknown value stops the process. Do not set the variable through
`extraEnv`: the chart already sets it per Deployment.

| Role         | Serves                                 | Calls                                                                             | Database                                                                            |
| ------------ | -------------------------------------- | --------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| HTTP (empty) | The `/api` surface and `/api/internal` | Git, ServiceNow, AI providers, AWS and the Kubernetes API of a managed environment                                                     | Required. Login lives there, so the process refuses to start without `DATABASE_URL` |
| `agent`      | `/healthz`, `/readyz`                  | The hub heartbeat, and the local OpenEverest and PMM for the work the hub returns | None                                                                                |

## Topologies

Three shapes. One chart, `charts/pds`, installed as a hub or a connected
cluster, plus a hub that is not Kubernetes at all. The chart defaults are
the hub. `scripts/up.sh` with no cluster flags runs a hub and one connected
cluster as two kind clusters.

A hub and a connected environment cannot share a Kubernetes cluster. Both
releases use namespace `everest-system`, and the hub's PostgreSQL operator
and the connected environment's database platform install the same cluster-wide
CRDs. A hub has no OpenEverest. A connected environment has no UI.

| Shape                 | Installed by                             | Runs                                                  | Does not run                  |
| --------------------- | ---------------------------------------- | ----------------------------------------------------- | ----------------------------- |
| Hub                   | Chart defaults                           | UI, adapter, adapter database                         | OpenEverest, PMM, MinIO, Flux |
| Connected environment | The Connect command, or a managed environment's create run, with `values-spoke.yaml` | OpenEverest, providers, PMM, adapter as `agent`, Flux | UI, adapter database          |
| Hub on one host       | `deploy/compose`                         | UI and adapter in Docker Compose, PostgreSQL outside  | Kubernetes access, except to the managed environments it builds |

Namespaces do not follow the shape:

| Namespace        | Holds                                                                                                                                                                     |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `everest-system` | The Helm release. OpenEverest refuses any other release namespace.                                                                                                        |
| `pds`            | Database Instances, and the only namespace the adapter creates in. Helm must not own it: a Helm-owned namespace is labelled `managed-by=Helm` and OpenEverest ignores it. |
| `flux-system`    | Flux, on connected environments only.                                                                                                                                     |

```text
Hub and connected environments

  Browser ── /api ──▶ hub UI ──▶ hub adapter ──┬── adapter database
                                               ├── Git (repo or directory)       ◀── clone ──┐
                                               ├── ServiceNow, AI provider                   │
                                               ▲                                             │
                                               └── heartbeat every 15s ──── agent       Flux ┘
                                                                              │           │
                                                       connected environment:     ▼           ▼
                                                                         OpenEverest ◀── Instances in pds
                                                                         PMM
```

## Browser to adapter

The UI is a static bundle mounted at `/app/`; the root of the host belongs to
the landing page when it is on and redirects to `/app/` everywhere else.
In a cluster, the UI's nginx proxies `/api` to the
adapter Service with 180 second timeouts, because chat waits on a model for
up to 165. It sends `/oauth/`, `/mcp`, `/.well-known/oauth-authorization-server` and `/.well-known/oauth-protected-resource`
to the adapter as well, and so does the chart's ingress. Locally, Vite proxies `/api` to `ADAPTER_URL` and does not proxy the OAuth paths, default
`http://localhost:8080`. The adapter has no CORS handling on `/api` and the session
cookie is host only, so the UI and `/api` must share one origin.

`adapter/internal/api/server.go` is the route table. The groups, by what a
request has to carry:

| Credential                             | Routes                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| None                                   | `/healthz`, `/readyz`, the `/api/auth` routes (login, logout, session, invite, and the identity provider), the Connect script `/api/internal/connect/bootstrap.sh` and `pds.tgz`, the cloud connection template and script `/api/internal/cloud-connection/template.yaml` and `connect.sh`, and the authorization server for agents: `/.well-known/oauth-authorization-server`, `/oauth/token`, `/oauth/register` and `/oauth/revoke`. `GET /oauth/authorize` needs a session cookie and sends a person without one to sign in |
| Join token                             | `GET /api/internal/connect/enrollment`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| Connect token                          | `POST /api/internal/cloud-connection/enroll`, `/events` and `/verify`                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| Join or agent token                    | `POST /api/internal/environments/{name}/join`, `POST /api/internal/environments/{name}/heartbeat`                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Session cookie, or the operator bearer | Everything else under `/api`: features, environments and Connect, alerts, connections, assistant, chat, activity, support, and databases with their credential, scale, backups, schedule, restore, metrics, history, usage and alerts                                                                                                                                                                                                                                                                                          |

`Authorization: Bearer $HUB_OPERATOR_TOKEN` stands in for a session wherever
that token is set, which is always on a hub: it is minted at start when none is
given. It opens every route a session does, database credentials included, so
it is an administrator password. On a hub, the writes (create, scale, backup,
schedule, restore and delete a database, change a connection, mint a join
token, disconnect an environment) need a signed-in login or that token.

A session carries a scope: the User, the Organization, the Team and the role
(`user` or `admin`). Membership is read on every request, so a login that was
removed is signed out on its next one. A User acts in their own Team with every
capability they had before Organizations. Changing a connection is the one write
only an admin may make, and a User on it gets 403 `ErrForbidden`. The operator
token is an admin of the sole Organization when the deployment serves one, and
gets 401 on every route when it serves many, because it has no Organization.

An admin manages the Organization they act in through `PATCH /api/organization`,
`GET`/`POST /api/teams`,
`PATCH`/`DELETE /api/teams/{name}`, `GET /api/users` and
`PATCH`/`DELETE /api/users/{id}`; a User gets 403 on all of them. A Team is
deleted only when it has no Users and no environments. `PATCH /api/users/{id}`
takes `team` and `role`, and either may be left out. The last admin cannot be
demoted or removed. Removing a User deletes their membership, so their session
reads as signed out on its next request. Another Organization's User or Team is 404. `PATCH /api/organization` renames the Organization with the same rules as
creation and records `organization.rename` in Activity under the acting User.

An Organization sets the most agents and the Chat may do, and two switches for
local agents, through `GET`/`PUT /api/organization/ai`. Every member reads it
and only an admin writes it; a User gets 403 on the `PUT`. The body is
`{"access":"read"|"change"|"change_delete","passwords":bool,"sqlWrites":bool}`
and an unknown or missing tier is 400. They are columns on
`hub_organizations`: new and existing Organizations start at `read` with both
switches off, and there is no off tier, because the deployment flags stay the
operator's switch. A change is recorded as `organization.ai` under the acting
User. The Chat serves its tools at `service.CallerAccess`: the lowest of that
limit and what the person's role allows, read again on every turn, so a lowered
limit applies to the next question. A limit that cannot be read leaves the Chat
at read. `passwords` and `sqlWrites` are stored for the agent server that reads
them; the Chat does not consult them.

The body also carries `"slackConversations":"off"|"read"|"change"`, how far
conversations in Slack go. A request that leaves it out keeps the stored value,
and new and existing Organizations start at `read`. It applies on top of the
limit: a Slack turn serves its tools at the lowest of the link's grant, the
limit and the role, and is read again on every message, so a lowered setting,
a lowered limit, a removed User or a revoked link applies to the next one. `off`
answers a fixed sentence and keeps links, sessions and alert notifications.
`read` refuses every change the model asks for with a fixed sentence, which is
also said in the thread. Each linked Slack user may send 20 messages in 10
minutes and a workspace 200 in an hour, counted in memory per process; a message
over either gets a fixed sentence and no model call.

An admin invites through `GET`/`POST /api/invitations`,
`POST /api/invitations/{id}/resend` and `DELETE /api/invitations/{id}`. An
invitation carries an email, a Team and a role. The token is single use and
only its hash is stored, so the link (`<public URL>/claim?token=...`) is
returned once, by the create and by a resend, and is emailed when
`SES_REGION` and `INVITATION_FROM` are both set (Amazon SES, with the AWS default credential chain) (`emailed` says whether it
went). An Organization has one pending invitation per email, and a resend
revokes the old row and mints a new link. It lives `INVITATION_TTL` (7 days). An
`anyEmail` invitation has no address, only the User role and a 48 hour life.
Following a link starts the sign in with `/api/auth/oidc/start?invite=<token>`,
and the claim is made at the callback with the verified email, which must equal
the invited one (trimmed, lower case). A mismatch, an unverified address and a
missing one are refused, leave the invitation unspent, and redirect to
`/app/login?error=invite_email_mismatch` or `invite_email_unverified` with the invited
address masked in `invited`. A link that is gone, spent or expired redirects with
`invite_invalid`, `invite_spent` or `invite_expired`, and a person already in the
Organization with `invite_already_member`. A first sign in with no link claims
the oldest invitation waiting for its verified email before it would create an
Organization. `GET /api/auth/invite?token=` previews a link without spending it
and shows the masked address. With no issuer configured, on a deployment that
serves every organization, `POST /api/auth/invite` takes `login` and `password` and
creates that password login in the Organization; with an issuer it answers 409,
because a password cannot verify the address. Activity records
`invitation.create`, `.resend`, `.revoke`, `.claim` and `.refuse`.

Any signed in member sends questions and feedback to the PDS team with
`POST /api/feedback` (`message`, up to 5000 characters, and the console `page`
it was written on). The control plane emails it through Amazon SES when
`SES_REGION` is set, from `FEEDBACK_FROM` (`noreply@percona.com`) to
`FEEDBACK_TO` (`pds@percona.com`), with the person's account email as
Reply-To when there is one. The sender comes from the session, never the body,
credentials in the message are redacted, and one person sends at most five an
hour. `GET /api/feedback` answers `available` and `address`, so a console on a
control plane without SES offers the address instead of the form.

`team` names the Team a request acts in. It defaults to the caller's own. A
User naming another Team gets 404, as does anyone naming a Team of another
Organization. An admin may name any Team of theirs, may ask `team=all` of
`GET /api/environments`, `GET /api/databases` and `GET /api/activity` (each row
then carries its `team`), and acts in the Team an environment belongs to when the route names
one and no `team` is given. A create names its Team with `team` as well.

The console shows the Team in the sidebar: a label for a User, a list of every
Team for an admin. The admin's choice is kept in the browser for each
Organization, and the console sends it as `team` on every route that acts in a
Team, but not on `/api/auth`, `/api/features` or the Organization routes
(`/api/teams`, `/api/users`, `/api/invitations`, `/api/organization`). A
remembered Team that no longer exists is dropped for the admin's own.

The admin's list also offers All teams. It is sent as `team=all` on the three
lists above and nowhere else, because any other route refuses it; a write or an
object route then stays in the admin's own Team, or in the Team of the object.
The rows that come back show their Team. Connect asks for a Team while All
teams is chosen, and sends it as `team` on the write. Create
database goes to the Team of the environment it is for and does not ask, because
any other Team would not find the environment; Connect starts from the admin's
own.

Every activity entry the control plane can attribute to a program carries
`client` and `agent` beside `actor`. `client` is `mcp` for an agent that signed
in through OAuth, and `chat` for the console Chat. `agent` is a short name (up to
64 letters, digits, inner spaces, `.`, `_`, `+` and `-`) for the program behind
the client: the OAuth client's name for an external agent, such as `Cursor` or
`Claude Code`, and the provider for the Chat, such as `Anthropic`. The agent is
what the caller declares, and nothing verifies it, so it labels an entry and
proves nothing about who made it. Only the process itself sets `chat`, and the
router refuses a caller whose agent name does not validate. A sign in with a
password or an identity provider declares nothing, and a person's change in the
console has neither field, so the list and detail responses omit them then. An
MCP session acts as the User who authorized it. The session route returns
`controlPlaneVersion`, the control plane release stamped into the image from the
release tag (`dev` for any other build); `/healthz` does not. A request
authenticated by the operator token declares none.

An access token an identity provider issued opens nothing: no route reads one as
a bearer, and there is no route that trades one for a session. The identity
provider is used only at the console's authorization code sign in.

### The authorization server for agents

Remote MCP clients (Claude, Cursor, VS Code, Claude Code) sign in over OAuth. The control plane is its
own authorization server on every deployment, whatever its sign in method, on the same host as
`/api`. The code is `internal/oauth` (the pure rules), `internal/client/clientmeta` (the metadata
document fetch), `internal/service/oauth.go` (the flow), `internal/store/oauth.go` (the rows) and
`internal/api/oauth.go` (the HTTP). The issuer is `HUB_OAUTH_ISSUER`, or `HUB_PUBLIC_URL` when that is not set, and must be an origin; the request's Host is
never used. Everything the flow builds from the issuer (both metadata documents, the `WWW-Authenticate` pointer, the `/mcp` Origin check) reads the one value. Without a usable issuer, or with the `mcp` flag off, the endpoints answer 404.

| Endpoint                                      | What it does                                                                                                                                                                                                                   |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `GET /.well-known/oauth-authorization-server` | The RFC 8414 metadata: S256 only, public clients (`none`), `client_id_metadata_document_supported`, `authorization_response_iss_parameter_supported`, and the scopes                                                           |
| `POST /oauth/register`                        | Dynamic Client Registration for public clients: 1 to 10 redirect URIs, https or http on a loopback address. 10 an hour per address and 300 an hour in all. A registration that never produced a session is dropped after a day |
| `GET /oauth/authorize`                        | Checks the request and parks it for consent                                                                                                                                                                                    |
| `GET /oauth/chat-link`                        | Opens the link a Slack account was offered: sends a person without a session to sign in, then to the consent page. It answers 404 unless agents or Slack are on. The Slack account's email, when Slack gives one, must match the signed-in User's email when the User has one. A User with no email, as every password login is, is not refused on it: the person who opened the link is the signed-in User who consents, and that is the only tie between the two accounts then                                                                  |
| `POST /oauth/token`                           | `authorization_code` and `refresh_token`, form encoded, 60 a minute per address with the revocation endpoint                                                                                                                   |
| `POST /oauth/revoke`                          | RFC 7009: any token of a session ends the whole session. An unknown token is a 200                                                                                                                                             |

Authorize without a console session answers 302 to `/app/login?next=<this request>`, after
checking only the shape of the parameters, and fetches nothing. With a session it identifies the
client, checks the redirect URI, parks the request, and answers 302 to
`/app/authorize-agent?request=<token>`. The token is random, stored as its SHA-256, bound to the
User who signed in and valid for 10 minutes. The consent screen is a console page that reads the request through
`OAuth.ConsentScreen` (which wraps `OAuth.Pending`) and ends it through `OAuth.Approve` or `OAuth.Deny`, which return
the address to send the browser to.

The page calls three routes, mounted under `/api` outside the session guard and answering 404 while the `mcp` flag is off:

| Route                             | What it does                                                                                                                                                                                                                                                                   |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `POST /api/agent-consent/lookup`  | Describes the parked request: the client's name, host, kind and redirect host, whether the redirect is a loopback address, and for each Organization the person belongs to its Teams (a User's own, or all for an admin), the highest tier offered and which boxes are offered. For a Slack link it also names the Slack workspace and the Slack user, offers only the Organization the workspace is connected to, and never offers delete, passwords or SQL writes |
| `POST /api/agent-consent/approve` | Takes `request`, `organizationId`, `teamId`, `access`, `passwords` and `sqlWrites`, checks them and answers `{redirectUrl}` with the code                                                                                                                                      |
| `POST /api/agent-consent/deny`    | Answers `{redirectUrl}` with `error=access_denied`, `state` and `iss`                                                                                                                                                                                                          |

They read the console session cookie only: the operator token and in process callers are not a person at a browser, so they get 401.
Each is a POST with a JSON body, refused when the browser marks it as coming from another site (`Sec-Fetch-Site` other than
`same-origin`), and the session cookie is `SameSite=Lax`. The request token is in the body, never in a URL that is logged. The
address in the answer is built from the client's redirect address that was checked when the request was parked, never from the
body. A request that is not the person's, is expired or was answered reads as 404; a Team or Organization the person cannot use is 404;
grants above the limit, the request or the client are 400, and a refused choice leaves the request waiting.

The AI agents page lists and revokes the agents signed in, through two more console routes, mounted
beside the consent calls, answering 404 while the `mcp` flag is off, and reading the console session
cookie only (the operator token, an agent's own token and in process callers get 401):

| Route                             | What it does                                                                                                                                                                                                                                                                                                              |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /api/agent-sessions`         | `{sessions}`: the live agent sessions of the caller, or of every member of their Organization for an admin. Each has `id`, `name`, `host`, `kind`, `member`, `mine`, `team`, `access`, `passwords`, `sqlWrites`, `createdAt`, `lastUsedAt` and `expiresAt`. It never carries a token, a hash, a client id or the resource |
| `DELETE /api/agent-sessions/{id}` | Ends the session and all its tokens (`DeleteAgentSession`), so the agent's next `/mcp` call is 401, and records `agent.revoke` in Activity for the caller. Answers 204. A session of another member, of another Organization, one already revoked and an id that never existed all answer 404                             |

The DELETE is refused when the browser marks it as coming from another site (`Sec-Fetch-Site` other than
`same-origin`). A session that is expired or idle past `SESSION_IDLE_TIMEOUT` is not listed. `POST /oauth/revoke` is the
client's own route and is separate: it takes a token, not a console session.

- **The PDS local client.** The client id `pds-mcp` is built in: nothing is fetched for it, its only
  redirect addresses are `http://127.0.0.1/callback` and `http://[::1]/callback` on any port, and its kind is `local`. It is the only
  client that may be granted `pds:credentials` (database passwords into the computer's keychain) or `pds:sql_write`; for any
  other client those grants are refused at approval, and the consent page does not offer the boxes.

- **Clients.** A client id that is an `https://` URL is a Client ID Metadata Document, fetched once the person has signed in. The fetch
  refuses a name unless every address it resolves to is globally routable (private, loopback,
  link local, CGNAT and the other special use ranges, and addresses that embed one), connects to
  the address it checked and never looks the name up again, follows no redirect, reads at most 5 KiB,
  gives up after 5 seconds, accepts only port 443 and an ASCII host, and caches the valid document for 1 to 60 minutes. A document with a secret,
  a shared secret authentication method, a redirect URI that is not https or loopback, or a `client_id` that is not its own address is refused.
  An id that starts with `dcr_` is a registered client. Any other id is refused.
- **Redirect URIs.** The match is the exact string. A loopback address (`localhost`, `127.0.0.1`, `[::1]`) may use any port, and still
  needs the same scheme, host, path and query. A request whose client or redirect URI does not check out is answered with an error
  page and never a redirect. Once the redirect URI is proven, other problems go to it as `error`, `state` and `iss`.
- **PKCE.** `code_challenge` with `S256` is required. The code is spent before the verifier is checked, so a stolen code cannot be tried against many verifiers. Reusing a code ends the session it made.
- **Resource.** `resource` may be absent, or any spelling of `<origin>/mcp`. Anything else is `invalid_target`.
- **Scopes.** `pds:read`, `pds:change`, `pds:delete`, `pds:credentials` and `pds:sql_write`, each tier including those below it, plus `offline_access`, which is accepted and means nothing because every grant gets a refresh token. What the request asks for bounds what the person may grant; the Organization's AI setting and the person's role bound it again. A token response carries the session's grants as `scope`.
- **Sessions and tokens.** Consent ends in a code (60 seconds). Exchanging it creates an agent session (`agent_sessions`) holding the User, Organization, Team, tier, the two permissions, the client's id, name and host, and its last use, and two opaque 256 bit tokens, stored as SHA-256 in `oauth_tokens`. The session lasts `SESSION_LIFETIME` (30 days) and `SESSION_IDLE_TIMEOUT` (7 days) like a console session. An access token lasts one hour and never outlives its session. A refresh token is used once: presenting a retired one ends the whole session. Deleting a session ends every token at once.
- **What a token is.** `OAuth.Authenticate(token, path)` returns an `AgentCaller`: the `auth.Caller` the registry and the API act for, with the Team the person chose, the tier now allowed, and the scopes now held. The membership, the Team and the Organization's limit are read on every use, so removing a person, moving them to another Team or lowering the limit takes effect on the next call. A token is refused on every path but `/mcp` and `/api/databases/{id}/{hubID}/credential`, which also needs the `pds:credentials` grant, and it is no session for the rest of `/api`. Two agents are told apart in the activity log by the client's name, cleaned to the characters an agent name allows.

An activity row stores the id of the User who acted and of the Team it belongs
to, never a name or an email. `actor` is read from the User when the row is
listed, so a rename shows on old rows and a removed User shows as "Removed
user". A fixed actor such as system has no User row and keeps its label. Rows
written before this are not backfilled and keep the `actor` they were stored
with. A User lists their own Team's activity, and an admin lists every Team's.

Each surface sits behind a feature flag from `adapter.features`. A surface that
is off answers 501, and `GET /api/features` tells the UI which ones to hide.

### `/mcp`: the registry served to signed in agents

`internal/api/mcp.go` serves the registry over streamable HTTP with the Go MCP SDK, on the same
host as `/api`. The handler is stateless: no MCP session outlives a request, so every call is judged
by its own token and a revoked token stops working on the next call. Each request builds the caller
from its access token with `OAuth.Authenticate(token, "/mcp")` and serves `Registry.Server(caller)`,
so `tools/list` holds only the tools the caller's tier allows, and a direct call to a tool above it is
refused as `not_allowed`. The Chat uses the same registry in process.

- **Order.** With the `mcp` flag off, no registry or no authorization server: 404 for `/mcp` and the
  metadata, whatever the method. Then the `Origin` header: a request that carries one must carry the issuer's own origin, or it is 403 before its token is
  looked at, so a web page cannot use an agent's token or probe for one. Agents that are not
  browsers send none. Then the token.
- **Token.** Only `Authorization: Bearer` is read. A cookie, a query parameter and the operator
  token are ignored. A missing token is 401 with `WWW-Authenticate: Bearer resource_metadata="<issuer>/.well-known/oauth-protected-resource/mcp", scope="pds:read"`;
  an unknown, expired, revoked or refresh token adds `error="invalid_token"`. The body is the
  API's JSON error. A token is accepted on `/mcp` and the credential route only, and only an
  access token: the audience is the one resource the server issues tokens for, `<issuer>/mcp`.
- **Scopes.** Every token holds `pds:read`, so the 401 challenge names it and there is no
  `insufficient_scope` 403: what a token may do is the tier it holds, which the tool list shows.
- **Metadata.** `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/mcp`
  answer RFC 9728 with `resource` `<issuer>/mcp`, the issuer as the one authorization server, the
  resource scopes, and header bearer only.
- The credential route is not an MCP tool. It is reached by a person's own client, over the API,
  and only with a token that holds the passwords grant.
  - It answers a token on `Authorization: Bearer` the way it answers a session, with the same
    rules: the Team, the role, `Cache-Control: no-store`, and a body no log or Activity row carries.
    Every call re-reads the session, the person's membership and the Organization's switch, so a
    revoked session is 401 at once and a switch turned off, or a token that never held the grant,
    is 403 with a sentence that says what to do.
  - A token is pinned to the Team it was approved for. An Organization admin behind it still
    cannot name another Team with `?team=`, and a database of another Team is 404.
  - A request this process built for itself, a tool call or the Chat, is refused on this route,
    so adding a tool cannot reach it by accident.
  - A refused attempt is not a read and leaves no row: the person behind a refused token is not
    known until the token is accepted.
  - Each read is recorded in Activity as `database.credential-read`, with the agent's name and
    client `mcp` when an agent made it, and with the outcome and never the connection string.

`mcp` is the exception: it hides the AI agents page (`/agents`) and its sidebar entry,
and with it off every OAuth endpoint answers 404, so a deployment that does not serve agents
shows nothing to find.
A name that is not a surface stops the adapter starting, so a typo cannot leave
a surface on. A flag whose surface has been deleted is the exception, for one
release: startup logs one warning that names the variable and says it is
ignored, the value is not applied, and the name is absent from
`GET /api/features` and from the UI flag list. The following release drops the
name, and the variable is refused like any other unknown name. Those names are
the retired list in `adapter/internal/features`.

Database ids always carry the environment (`<environment>/<namespace>.<name>`). A
one-segment id is not a route. Every per-database route is mounted with that
extra path segment. Nothing on
this surface creates a password login: `adapter organization create <id>` does, and prints
the invite link the customer sets a password through.

`GET /api/databases/:id/credential` is the only route that returns a password, to a session or to an agent token that holds the passwords grant.
The UI masks connection strings and copies the real one to the clipboard only.

### The `pds` plugin

`plugins/pds` carries the registry to Claude Code and Cursor from one directory: a manifest for each
client, a remote entry for `/mcp`, a local entry that runs `@gas-lab/pds-mcp data` at an exact
version, one skill and the Cursor rule. The skill and the rule are generated from
`adapter/internal/mcp/guidance` by `adapter/cmd/plugin-guidance`, so the words an agent reads from
the plugin are the registry's own, at its widest tier, and a test in the adapter's CI fails when they differ.
Claude Code reads `PDS_URL` with `https://pds.percona.com` as the default. Cursor has no default
form, so its remote entry is that fixed address and a self-hosted control plane is added by hand.
Rules for the directory are in [plugins/AGENTS.md](../plugins/AGENTS.md).

### The MCP tool registry

`adapter/internal/mcp` is the one registry of tools AI agents use: the Chat
calls it in process, and the `/mcp` endpoint will serve it to MCP clients. It is
not served over HTTP yet. The tools are the ones in
[mcp-server-tool-catalog.md](mcp-server-tool-catalog.md), with the same names,
inputs, results and descriptions. The read tools are `list_environments`,
`list_databases`, `get_database`, `list_backups`, `get_metrics`,
`list_activity`, `list_support_tickets` and `get_support_ticket`, and the wait
tools are `wait_for_database`, `wait_for_backup` and `wait_for_environment`. A
wait polls the same routes every five seconds, for 30 seconds unless the caller
asks for up to 45. Each poll is cut off at that deadline through the request's
context, so a slow poll cannot hold the wait open.

The registry also has six read tools the TypeScript server does not:
`get_database_history`, `get_database_usage`, `get_environment_history`,
`list_alerts`, `get_database_alerts` and `get_activity`.

The change tools are `create_database`, `scale_database`, `backup_database`,
`set_backup_schedule`, `restore_database`, `create_support_ticket`,
`reply_to_support_ticket` and `create_environment`, and `delete_database`
needs a higher tier still. The caller's access (`read`, `change` or
`change_delete`) decides which tools a server lists and runs: a call above the
tier is answered `not_allowed` before any request is built. A caller whose
client kind is not `chat` or `mcp` is served the read tier, so no change is made
without a client to record it under. A change is sent once. If its answer does
not arrive or cannot be read, the result says the outcome is unknown and names
the call that finds out. `create_environment` reads only the expiry from the
join answer, so the token and the command never reach a result or a log.
`WithConsoleURL` gives it the console address to hand to the user.

The registry also sends the server instructions and four prompts, embedded as
text files from `adapter/internal/mcp/guidance`: `connect_app`,
`investigate_database`, `new_database` and `set_up_backups`. Both follow the
caller's tier like the tools do, so neither names a tool the caller cannot use,
and a prompt above the tier is not listed. The design is in
[mcp-server-design.md](mcp-server-design.md), section 7.1, and the prompts are
in the catalog.

A tool builds the request a client of the public API would send and serves it
through the adapter's own router, in the same process, as its caller. Team
scope, feature flags, role guards and error copy are therefore the API's, and a
tool reads no store or service itself. The caller (`auth.Caller`: the signed in
person, their Organization, Team and role, the access tier, the client kind and
the agent's name, which activity entries record as `agent`) rides the request's
context. The router accepts it in place of a session for a request built in this process, and refuses one with no
Organization. A context value cannot arrive in an HTTP request, so a header,
cookie or query parameter naming a caller is only data to the session check. The
credential route has no tool.

A server is built for one caller (`Registry.Server`), and `Registry.Connect`
gives the Chat an MCP client joined to it over an in-memory pipe.

### The Chat's tools

The Chat defines no tools of its own. Each turn `internal/service/chat_tools.go`
connects to the registry as the signed in person, with client kind `chat` and
the provider as the agent (`Anthropic` or `Cursor`). The tier is
`Chat.access`, the lowest of the Organization's limit and the person's role,
read again each turn, so the model is offered exactly the tools `/mcp` lists for
that caller. The turn lists the tools once and calls each one through the
session, a few at a time, in the order the model asked.

- **System prompt.** The Chat's role and how a button works, then the registry's
  server instructions for the tier, then how the provider writes its answer.
  None of it depends on the question, the person or the round, so Anthropic
  reads it from the cache.
- **Anthropic** gets the tools as native tool definitions, with the registry's
  descriptions and input schemas.
- **Cursor** keeps the emulated protocol: the same tool list is rendered into the
  prompt of the agent when it is created, and each `tool_calls` entry the agent
  replies with is dispatched to the registry.
- **Results.** The result's text is what the model reads, after the same
  credential redaction as the rest of the Chat's text. A result with `isError`
  reaches the model as a tool error, never as a failed turn, and so does a call
  to a tool the tier does not list. A tool's panic is recovered by the registry
  into the same kind of result.
- **Progress.** The step labels the person sees while a turn runs follow the
  tool's name, such as `Reading metrics`. Calls are not shown in the reply.
- **Prompts.** The Chat reads the registry's instructions and does not use its
  prompts, which are for a person to start from a client.

The Chat still reads the database list itself, to give Cursor ahead of a
question and to check the database a button names. A button only opens
something: the database, its metrics or a support ticket. A scale, backup or
schedule button an older reply saved is not shown.

### Approvals for the Chat's changes

`chatTools.call` is the one place a registry call is made, and the one place a
change is held. A tool that is not marked read only in the registry's
annotations, and that the tier offers, is put to the person before it runs. A
call to a tool above the tier is not put to anyone: the registry refuses it as
`not_allowed`, as it does for any caller, and that check still runs after an
approval.

- **The card.** The `approval` event carries an id, the tool's title, the
  database's name and each argument in words (`approvalLines`, with credentials
  redacted like the rest of the Chat's text). Reads run without asking and are
  not shown.
- **The answer.** `POST /api/chat/approvals/{id}` takes `{decision, name}`,
  where `decision` is `approve` or `reject`, and answers 204. `Chat.Decide`
  reaches only the person the model was asking: another person, an id that is
  not open, one already answered or expired, and a stream that has closed are all 404. What runs is the arguments the call was made with and the card showed,
  never anything from the answer. A delete is approved only with the database's
  name typed exactly, a wrong name is a 400 and leaves the approval open, and
  the typed name is what the call sends as `confirm`, so the model's own
  `confirm` counts for nothing. The registry then compares it with the stored
  name.
- **Where it lives.** A pending approval is in the memory of the adapter process
  that holds the stream. Closing the stream, reloading or leaving cancels it and
  nothing changes. It waits at most 15 minutes and then expires. A request that
  is not a stream cannot show a card, so its changes are refused. The hub runs
  one replica, so the answer reaches the process that is waiting.
- **One at a time.** Changes asked for in one round are put to the person one
  after the other, in the order asked.
- **When it ends.** A rejected call goes back to the model as a refusal, so it
  says so. An expired or cancelled one ends the turn with a fixed sentence saying
  nothing changed, without asking the model again. `approval_end` carries
  `approved`, `rejected`, `expired` or `cancelled`.
- **The budget.** The turn's 165 second budget stands still while an approval
  waits, so the wait costs the model nothing, and runs again once it is answered.
  The heartbeat comment keeps the stream open for the wait.
- **Cursor.** Its `tool_calls` become the same tool calls, so they take the same
  approvals, and Activity shows the change with client `chat` and agent `Cursor`.

## Agent to OpenEverest

The hub does not call OpenEverest. Create, scale, delete, and restore into a
new database are commits. Backup runs on the connected environment through the
heartbeat. A PostgreSQL restore is a commit like a MySQL one: the new Instance
carries a `dataSource` naming the source's backup, and the provider bootstraps
the new cluster from that backup's repository.

A MongoDB database is one replica set whose Instance carries the engine
component, and a monitoring component on an environment that has a
monitoring config, as the other engines do: no proxy. Each member pod, named
`<database>-rs0-<n>`, then carries a pmm-client sidecar. The metrics service
charts a MongoDB database from `mongodb_exporter`: `sum(mongodb_connections)`
in state `current` for connections, the largest
`mongodb_mongod_replset_member_replication_lag` for replication lag (a replica
set of one member has no such series, and its chart is empty rather than
failing), `mongodb_up` or node_exporter for the probe, and the volume at
`/data/db` for disk. The series and label names are one table in
`adapter/internal/hub/mongodb_metrics.go`. An engine the metrics service has
no queries for charts CPU and memory only. The alert rules read the same table: a
MongoDB database has service down (`mongodb_up`), data volume, replication lag
and connections, with the ids, severities and hold times of the other engines,
and the shared node down rule covers its member pods. A replica set of one
member has no lag series, so replication behind reads no data there and stays
quiet. Every member's exporter reports the lag of every secondary, so the rule
reads only the series a member reports about itself (`self="1"`) and names
the member that is behind. The heartbeat names the engines the agent serves (`engines`), and the hub refuses a
MongoDB create on an environment whose last beat does not name it, because that
environment needs an update to get the provider. MySQL and PostgreSQL need no
such mark. The hub also refuses, before it writes anything, a MongoDB name over
22 characters, which the provider would only refuse later with a Failed phase
and no message. A MongoDB create that names no access gets no load balancer, so
it is reachable only inside the Kubernetes cluster (the `MemberLoadBalancers`
field of the flavor). Private or public access writes the load balancer Service
on the engine component, which the provider gives to every member, so each
member gets its own load balancer with the same scheme and allowed addresses.
The operator then publishes the load balancer addresses in the connection
Secret, but the members keep advertising their in-cluster names, because the
provider cannot set the operator's external DNS mode. A driver that looks for
the replica set from outside is sent to names it cannot resolve, so when the
published members are outside addresses the plugin builds a string with
`directConnection=true` to the first one: reads work on any member, writes only
on the primary, and a failover is not followed. A restored copy still gets no
load balancer. The engine
picker and the MCP engine list offer it. The console's picker reads `enabled`
in `apps/ui/src/features/databases/engines.ts` and the MCP registry reads
`MongoDBEnabled` in `adapter/internal/mcp/engines.go`: both are on, and one list
in the registry feeds the create tool's engine enum, its name limits, the prompt
argument check, the Chat's role prompt and the guidance about MongoDB, which
the `pds` plugin's skill is generated from. The tools that work on a database
that exists answer for a MongoDB one whatever the switch says. A support ticket names the engine as support reads it, so one about
a MongoDB database says MongoDB and is filed under that technology.

Scale takes the same member counts (1, 3 or 5), bounds and busy rule as the
other engines, and writes no proxy component for MongoDB. The provider reports
Provisioning, with a message that says the database is being created, for every
change it makes, so the plugin reads the phase against what it has seen: a
database it has listed as Ready reads Updating while the provider says
Provisioning, and one that was never Ready keeps Provisioning. The memory is
per process, so a database already changing when the agent starts reads
Provisioning until it is Ready once. The rule is the `ProvisioningIsUpdating`
field of the MongoDB flavor and goes when the provider reports the state
itself.

A storage class that refuses to expand a volume does not stop the provider from
accepting the new size on the Instance and staying Ready, and nothing on the
Instance says otherwise. The operator puts its own `PerconaServerMongoDB` back
to the size the volumes have, so each beat the agent reads that object by name
(`mongodb.ReportVolumeSizes`) and reports its size in place of the Instance's.
Its Role in the database namespace grants `get` on `perconaservermongodbs` and
nothing else. Scaling down leaves the volumes of the removed members until the
database is deleted, and scaling up again reuses them, which the scale dialog
says.

Scaling a MongoDB database down can leave it Updating for good. Each member's
backup agent keeps a status in `admin.pbmAgents`, and the agent of a removed
member is stopped before it deletes its status. That status was written after
the member left the replica set, so it carries an error. The operator keeps the
database initializing while any status carries an error, stale or not, and
starts no backup until it is ready, while the backup tool deletes stale statuses
only when a backup runs. So each beat the agent looks at the MongoDB databases
that read Updating or Provisioning and reads their `PerconaServerMongoDB`.
`mongodb.BackupAgentSweeper` acts only on one the operator holds initializing
while its replica set is the size asked for and every member is ready. For that
database it signs in to the replica set as the database administrator, with
the login the agent already reads from OpenEverest for the connection panel, so
the agent gains no Kubernetes grant. It then deletes the statuses whose
heartbeat is more than 35 seconds behind the replica set's cluster time. That
is the backup tool's own garbage collection rule, and every running agent
rewrites its status every five seconds, so a live agent's status is never
deleted. Nothing else in the database is read or written. A database it tried
waits a minute before the next try, doubling to fifteen minutes while it stays
stuck. The agent logs how many statuses it deleted for each database.

A MongoDB backup is logical only, and it is deleted with the database: deleting
the database deletes its backups from the backup storage. The engine version is
the provider's default, and the console shows what the provider reports. Each
member with backup on reserves an extra 300m CPU and 1G of memory for the
backup agent, so a Dev member needs about 1.3 CPU and 2Gi, and a 3 member set
needs 3 schedulable nodes.

A MongoDB Instance is created with backups on and a storage, because turning
them on in a running database restarts every member. Staging and Prod carry the
daily schedule, and a Dev database keeps the storage with no schedule for
on-demand backups. The schedule is written without the provider's `retention`:
the provider's retention deletes a backup together with its data and then
recreates it from the object that still owns it, so nothing is pruned and every
slot runs twice. The count a schedule keeps lives on the Instance as the
annotation `pds.percona.com/backup-copies`, and each beat the agent deletes the
OpenEverest Backup objects of that schedule beyond the count, oldest finished
first, counting only succeeded scheduled backups. Turning the schedule off
stops the pruning and keeps every backup. The agent lists backups through the
OpenEverest API, and its only grant on the objects is `delete` on `backups`
in the database namespace. A MongoDB backup reports when it finished and
nothing reliable about when it started, so the console shows the finish time
alone and no duration is worked out. Deleting the database deletes its backups
and the data they wrote to the backup storage.

A MongoDB backup restores into a new database through the Instance, as a MySQL
one does: the copy's Instance carries `spec.dataSource` naming the backup, no
agent seeding is involved, and the copy keeps the source's profile and gets no
load balancer. The API refuses an Instance with a data source unless backups
are on with a storage, so the copy takes the environment's backup storage like
any MongoDB database. The copy's name is held to the same 22 characters as any
MongoDB name, and only a succeeded backup is accepted. The copy inherits the
source's users Secret, and so its passwords, so the hub also owes a `rotate`
item. The agent leaves it unreported until the Instance is Ready and its
`DataSourceReady` condition is true, then patches fresh alphanumeric passwords
into the `MONGODB_*_PASSWORD` keys of `everest-secrets-<copy>`, and the
operator updates the users and the connection Secret within seconds. Until the
item is acknowledged the hub shows a Ready copy as Restoring, an error from the
agent leaves the item owed rather than dropping it, and deleting the copy
cancels it. The connection Secret follows the rewrite by up to about twenty
seconds, so a connection read in that window can still hold the source's
password. A copy whose restore failed shows the provider's reason, or the
fallback sentence when it gives none, and is deleted like any database. A
restore whose source has lost its users Secret is not refused up front: the
agent never reads Secrets in the database namespace, and nothing else it can
read reports that Secret, so the provider's failure shows on the copy.

A MongoDB connection is built by PDS and never taken from the provider's `uri`,
which names no replica set and leaves the password unescaped. The provider's
Secret holds `host`, a comma separated list of every member with its port, and
a constant `port`, with `databaseAdmin` as the username. The adapter builds
`mongodb://<user>:<password>@<member>,<member>/admin?replicaSet=rs0&ssl=false`
from them, percent-escaping the user and the password. The connection carries
the member list (`members` in the database payload), `host` and `port` are the
first member, and `serviceName` is that member's Service, which is what a
port-forward targets. The string is plain: the members refuse a TLS connection
that presents no client certificate, so the console says the connection inside
the Kubernetes cluster is not encrypted. The port-forward command's `mongosh`
adds `directConnection=true`, because the members advertise names a laptop
cannot resolve. `databaseAdmin` reads and writes every database and can manage
users, and the console says so beside the string.

The agent calls OpenEverest with the hand written client in
`adapter/internal/client/everest`. It scopes calls to cluster `main`
(`EVEREST_CLUSTER`) and namespace `pds` (`EVEREST_NAMESPACE`):

```text
GET             /v1/clusters/main/namespaces/{ns}/instances
GET/PUT/DELETE  /v1/clusters/main/namespaces/{ns}/instances/{name}
GET             /v1/clusters/main/namespaces/{ns}/instances/{name}/connection
GET             /v1/clusters/main/namespaces/{ns}/instances/{name}/backups
POST            /v1/clusters/main/namespaces/{ns}/backups
```

- The agent mints its own bearer token through `POST /v1/auth/token`, from the
  credentials in the `everest-accounts` Secret, and mints a new one when it
  expires. With no Kubernetes access it keeps `EVEREST_TOKEN` and does not
  renew it.
- The hub writes Instance manifests from the preset catalog. The agent does
  not copy a live preset.
- A PostgreSQL database is created with `pg_stat_statements` in
  `shared_preload_libraries`, through the engine component's
  `parameters.configuration`. Only a create or a restore into a new database
  writes it. A scale or schedule change rewrites the manifest the database
  already has, so an existing database keeps its settings and is not
  restarted. The provider has no switch that creates the extension itself. The
  [Sixta](#sixta) daily digest reads its statistics.
- The agent only touches Instances in its namespace that carry its
  `app.kubernetes.io/managed-by` label. Anything else in the cluster is not
  PDS's to change.
- An update is a read, a change and a `PUT` of the whole object. Fields the
  adapter does not model survive the round trip.
- Every database gets a `LoadBalancer` Service: internal with private
  address ranges by default, internet facing with an allow list when the
  customer makes it public. On a cloud that is a billed load balancer. On a
  local Kubernetes cluster something has to give it an address, or the database
  never reaches ready, so a `--local` join checks for that first.
- An environment that joined with `--local` says so on every heartbeat
  (`local`), from `adapter.hub.local` on its release, and the environments API
  answers it. The console uses it to leave out everything that is about AWS. It
  backs up to the chart's MinIO, and the backup storage each environment reports
  goes into its own manifests, so it can sit beside environments that use S3.
- The agent never calls namespace or operator APIs, `kubectl exec`, or the
  database port. Namespaces, StorageClasses and BackupStorage come from the
  chart's install Jobs.

## Hub and connected environments

A connected environment dials the hub. The hub never dials it, so an environment behind
NAT or a firewall joins with outbound HTTPS only. A managed environment is the one
exception: the control plane reaches its Kubernetes API while it creates or deletes
it (see [Managed environments](#managed-environments)), and it then runs this same loop.

1. **Join.** The hub mints a single use join token and prints a command. The
   command downloads `bootstrap.sh` from the hub, which enrolls with the token
   and receives the environment name, an agent token and a read-only deploy key. It
   never receives the GitHub org token.
   Any User mints the token for their own Team, and an Organization admin for any
   Team. The agent token belongs to the environment and its Team, not to the User
   who minted it, so removing that User leaves the environment connected. Names are
   unique per Team, and minting again for a name the Team has reissues it.
2. **Install.** It creates or reuses an EKS cluster (none with `--local`, which
   first checks for a default StorageClass and a load balancer), installs the chart with `adapter.role=agent` and no UI, then Flux.
3. **Heartbeat.** Every 15 seconds the agent posts the Instances and backups it
   reads locally, credentials stripped, with metric readings from its PMM and
   the alerts that PMM's Grafana Alertmanager has firing (see
   Alerts on the heartbeat, below). The
   response is the work queue: backup, scale, delete, credentials, rotate, and while
   [Sixta](#sixta) is on, the collection of a database's inputs. The
   agent runs them against the local OpenEverest and reports on a later beat.
   Credentials is how a new MySQL database starts: the hub writes its Instance
   to Git but leaves it out of the environment's `kustomization.yaml`, and the
   agent creates the users Secret `everest-secrets-<name>` with an alphanumeric
   password for every system user. Only when the agent answers does the hub
   list the Instance, so the Secret exists before the PXC operator would
   generate one with symbols, and a `#`, `;` or `$` in the monitor password
   would cut the login the monitoring exporter reads from its unquoted
   `my.cnf`. An answer with an error, from an agent that cannot write Secrets
   or does not know the kind, releases the Instance too and the operator
   generates the passwords. A Secret that already exists is kept, and the
   agent answers with an error when one of its passwords holds a character
   the exporter cuts, so the hub logs it. Once the index lists a database it
   stays listed even if its credentials item is still owed. A
   restore is never held, because the provider copies the source's users
   Secret for it. A MongoDB restore is rotated afterwards instead, as above. A PostgreSQL database is never held either: nothing reads
   that Secret for it, so the hub lists it at once. The agent also
   watches the list itself: when a PostgreSQL or MongoDB database it had seen
   is gone, it deletes the Secrets the operator or provider left behind on the
   following beats until a pass finds none. It deletes them by name
   (`postgresql.LeftoverSecrets` and `mongodb.LeftoverSecrets`), never lists or
   reads Secrets, and its Role in the database namespace grants only `delete`,
   `create` and `patch`. The patch is the MongoDB restore's password rotation:
   it names the keys it sets and reads nothing, and since delete and create
   already let the agent replace any Secret there, it adds no reach. The
   per-member PostgreSQL certificate Secrets have a random suffix and are left.
   A database whose name is listed again under any engine is never swept, so a
   recreated database's Secrets are never touched. The memory is per process,
   so a cleanup owed across an agent restart is not run.
4. **Staleness.** An environment with no beat inside `adapter.hub.heartbeatStale`
   (90 seconds) reads as unreachable. Create, scale, schedule and delete are
   commits, so they are accepted while it is away and Flux applies them when it
   is back. Backup rides the heartbeat, so it needs it connected.
   An environment that has never sent a beat accepts nothing.

`/readyz` on an agent fails until the first successful beat and again after
consecutive failures. Upgrade the hub before its agents: an agent older than
the hub may not report what the hub expects.

#### Alerts on the heartbeat

Every beat carries an `alerts` object read from the environment's own PMM, with
the agent's `PMM_TOKEN`, at `/graph/api/alertmanager/grafana/api/v2/alerts`
with `active=true&silenced=false&inhibited=false`. The control plane never
calls PMM. The read runs beside the metric readings inside the same monitoring
budget, and a failed read never fails the beat.

| Field            | Meaning                                                                                                                                                                  |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `alerts` absent  | The agent predates the field. No reading, not "no alerts"                                                                                                                |
| `alerts.at`      | When the agent read PMM                                                                                                                                                  |
| `alerts.pending` | Why PMM could not be read: `not-configured` (no PMM), `unreachable`, `unavailable`. `items` is then empty and `total` is 0                                               |
| `alerts.total`   | Every firing alert PMM held, before the cap                                                                                                                              |
| `alerts.items`   | At most 200 and at most 400 KiB encoded, critical first, then warning, then info, each longest firing first. A `total` above the number of items means the rest were cut |

Each item has `fingerprint`, `rule` (`pds_rule`, else `alertname`), `severity`
(`critical` or `error` map to `critical`, `info` or `notice` to `info`, anything
else or none to `warning`), `summary` (the `summary` annotation, else the alert
name), `startsAt`, and `labels` limited to `alertname`, `pds_rule`, `severity`,
`cluster`, `namespace`, `node_name`, `service_name` and `instance`. Label values
are cut at 200 bytes and the summary at 300. Items are added until the next one
would take the encoded list past 400 KiB, where `&`, `<` and `>` count as six
bytes, so the `alerts` object stays well inside the heartbeat's 1 MiB body
limit. The agent reads the PMM list as a stream and holds the 2000 best ranked
alerts, critical first, while it counts every other one, so a critical late in a
long list is kept and `total` stays whole however many alerts fire. A null
element is skipped and not counted, a body that ends early is read as an
unreachable PMM, and bytes after the closing bracket are ignored.

#### Node capacity on the heartbeat

An agent with Kubernetes access lists its environment's nodes and every
scheduled pod that has not finished, and reports one entry per node, ordered by
node name. The control plane keeps the newest report with the heartbeat and
returns it as `capacity` on `GET /api/environments` and
`GET /api/environments/{name}`.

| Field                                        | Meaning                                                                                                                       |
| -------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `capacity` absent                            | The agent does not report capacity, or its nodes cannot be read. Unknown, not "no nodes"                                      |
| `capacity.at`                                | When the agent read the nodes. A failed read keeps sending the last good report with its old time                             |
| `capacity.nodes`                             | One entry per node. An environment with no nodes has an empty list                                                            |
| `instanceType`, `region`                     | The `node.kubernetes.io/instance-type` and `topology.kubernetes.io/region` labels, absent on a node without them              |
| `allocatableCpuMillis`                       | CPU pods may use on the node, in millicores                                                                                   |
| `allocatableMemoryBytes`                     | Memory pods may use on the node, in bytes                                                                                     |
| `requestedCpuMillis`, `requestedMemoryBytes` | What the pods scheduled on the node request: the larger of a pod's containers and its biggest init container, plus overhead   |

The agent reads at most once a minute and repeats the report between reads,
because the read lists every pod in the cluster. More than 250 nodes report
none, so a heartbeat stays inside its 1 MiB limit. The control plane drops a
label value Kubernetes would refuse and turns a negative figure into zero. The
chart's `<release>-capacity` ClusterRole gives the agent `get` and `list` on
`nodes` and `pods`, and nothing else. An environment gets that ClusterRole with
its next chart upgrade, and until then its agent logs one warning and reports no
capacity.

The console reads `capacity` in two places, both on the database create form
(see [Sizes, estimates and the price file](#sizes-estimates-and-the-price-file)):
the fit warning, and the AWS region of an environment that has no `region` of its
own, taken from the first node that reports one. An environment with no capacity
is not checked, and its estimate says it does not know the region. The Create
environment page does not read it: its counters are planning only.

#### Serving alerts

The hub keeps the newest heartbeat per environment, `alerts` included, and
stores nothing else: no table and no history. Two routes read it, both organization
scoped like every hub route:

| Route                                                        | Answers                                                                                                                                        |
| ------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /api/alerts`                                            | `environments`, `alerts` and `criticals` for every environment. The page and the sidebar count read this one response                          |
| `GET /api/databases/{environment}/{namespace}.{name}/alerts` | `databaseId`, that database's `environment` entry and its `alerts`. An unknown database is 404, including an id whose namespace does not match |

Each `environments` entry has `name`, `state`, `readAt`, `total`, `shown`, and
for a state that is not `live` a `reason` and one `action`. `state` is `live`
(PMM was read on the newest beat), `off` (`pending` says why: `not-configured`,
`unreachable`, `unavailable`, or `outdated` for an agent that sent no `alerts`)
or `stale` (the heartbeat is older than `HUB_HEARTBEAT_STALE`, or there never
was one). An environment that is not `live` has no PMM alerts, so an empty list
there is unknown, never healthy. A stale one has no alerts at all. When `total`
is above `shown`, `note` says how many were cut.

Each `alerts` entry has `id`, `environment`, `databaseId` (absent when the alert
maps to no database), `rule`, `severity`, `summary`, `startsAt`, `labels` and an
`action` of `kind` and `label`. An alert maps to a database when its `cluster`
label is a database name in that environment and its `namespace` label matches,
or is absent and only one database has that name. The list is ordered by
severity, then longest firing. Rules and their action kinds: `service_down`
`open_database`, `node_down` `view_environment`, `disk_used` `scale_storage`,
`replication_lag` `view_metrics`, `connections_used` `scale_resources`,
`backup_failed` `retry_backup`, any other rule `open_database`. An alert that
maps to no database offers `view_environment` instead. An unavailable
environment's action is `view_environment`, `set_up_monitoring`,
`open_monitoring` or `update_connection`.

`backup_failed` is the one alert the control plane computes: a Warning for each
database whose newest finished backup in the heartbeat failed. It is present
whenever the heartbeat is current, whatever state PMM is in. A backup names its
database but not its namespace, so when databases in one environment share a
name, any failed finished backup of that name raises the alert on each of them.
`criticals` counts
the Critical alerts in the list.

#### The Alerts page

The console's Alerts page (`/alerts`) and the sidebar count read `GET /api/alerts`
through one query, every 30 seconds. The sidebar shows the number of Critical
alerts as an icon plus the number, and nothing while the read is pending or has
failed. Rows keep the order the control plane sends. The severity and
environment filters live in the URL (`?severity=` and `?environment=`). Each
environment that is not `live` gets one banner line with its `reason` and its
one `action`, and an environment's `note` is shown when alerts were cut. Each
row's action opens the database page on the control that does the work (scale
dialog, replication lag chart, or the Backups tab), the same way a chat action
does, and falls back to the environment page when an alert names no database.
An environment's own action opens that environment's page. Following a link
never writes: a failed backup lands on the Backups tab and the customer presses
Back up now. Relative times ("Firing since", "Last read") move every 30 seconds
between reads. Filtering to an environment with no current reading says so
rather than reporting no match, and a `?environment=` naming an environment the
report does not hold is ignored. The page is read only: it has no silence or
acknowledge control.

### Cloud connections

A cloud connection is a Team's standing permission to act in one AWS account.
The customer grants it once with `connect.sh`, and the control plane then
assumes a role there for each step. It keeps no credential: no key, token or
kubeconfig is stored, only what makes the next assume possible.

- **Template.** `internal/api/cloud_connection_template.yaml` is embedded and
  served as is, the same text to everybody, and `cfn-lint` checks it in CI. Under
  the path `/pds/<connection id>/` it creates the role the control plane assumes,
  the CloudFormation service role, the EKS cluster role, the node role, the
  EBS CSI Pod Identity role and the agent's Pod Identity role (with the
  permissions boundary of the backup user it makes), with ARNs that follow from the connection id. The
  stack reports `TemplateVersion`, and the control plane requires at least
  `service.CloudTemplateVersion`: a lower one is Out of date. This version is the
  bootstrap template's own, apart from the revision in
  [compatibility.md](compatibility.md).
- **Trust.** The role trusts the role or user in `HUB_CLOUD_PRINCIPAL_ARN`, never
  an account root, and only with the connection's `sts:ExternalId` and an
  `sts:SourceIdentity` that matches `pds-user-*` or `pds-job-*`, so the customer's
  CloudTrail says whether a person or a job acted. `sts:SetSourceIdentity` is
  granted in a statement of its own, without the external ID: AWS evaluates it
  apart from `sts:AssumeRole`, and the external ID is not in its context, so a
  shared statement denies every assume. AWS wants six literal
  characters before a wildcard and no colon in the value, hence the form. Without
  that setting enroll, events and verify answer 501.
- **Permissions.** The control plane role passes the service role to
  CloudFormation, drives `pds-*` stacks only through it and never changes its own
  stack, and reads. `DeleteStack`, `ExecuteChangeSet` and `DeleteChangeSet` carry
  no role, so only the calls that start a stack require the service role by name.
  The writes that build an environment live on the service role, split over three
  managed policies to stay under the 6144 character limit of one: tag-scoped on
  `percona.com/pds`, tagging allowed only at creation (`ec2:CreateTags` with
  `ec2:CreateAction`; no untagging), service-linked roles named by
  `iam:AWSServiceName`, and
  every regional write limited to the connection's regions. EKS tagging and
  deletes are the exception to the tag scope: CloudFormation checks that it may
  tag a resource before creating it, and deletes resources a failed create never
  made, and neither has the tag then. They are scoped by name instead, a cluster
  `pds-` plus the 12 character environment ID and what sits under it, and a tag
  request must carry `percona.com/pds`. A customer's own cluster with a name of
  that exact form is the one thing this lets the role touch. A fourth managed
  policy sits on the control plane role, because the sweep and the backup bucket
  are the control plane's own calls: it deletes volumes, snapshots, network
  interfaces, security groups, load balancers and target groups only when they
  carry `percona.com/pds`, or the `elbv2.k8s.aws/cluster` or `aws:eks:cluster-name`
  tag of a `pds-*` cluster, and manages S3 by a `pds-*` bucket name and
  `s3:ResourceAccount`, objects and versions included. The tag
  `kubernetes.io/cluster/<name>` names its cluster in the key, which an IAM
  condition cannot match, so a resource that carries only that tag is reported
  as blocking the delete and left. Access entries are named by their `pds-*`
  cluster, since they are made without tags. A test lists every AWS call the
  `internal/client/aws` package declares and fails when the control plane role
  is not granted its action. Rerunning the connect command updates the stack, which
  is how a connection reaches a newer template version: one below
  `service.CloudTemplateVersion` stays Out of date until the command is rerun.
- **Connect script.** It reads the account and enrolls with a connect token,
  creates or updates the stack with `aws cloudformation deploy`, turns on
  termination protection, and asks the control plane to check. A step is reported
  when it starts and ends, and a running step sends a heartbeat every 30 seconds
  that only moves the connection's last signal. What the script reports is a hint:
  only the control plane's check makes a connection Ready.
- **Token.** `ccn_` and a random value, stored as its SHA-256, valid one hour and
  reusable until it expires or its connection first reaches Ready. It serves one
  Team and, once it has enrolled an account, that connection only. The regions are
  chosen when it is made, and `--regions` may only narrow them.
- **Same account, same connection.** Enrollment matches on (Team, account id), so
  a rerun gets the same connection id, secret and stack name, and another Team
  with the same account gets its own connection.
- **Check.** It assumes the role, confirms the account with `GetCallerIdentity`,
  needs `DescribeStacks` to say `CREATE_COMPLETE`, `UPDATE_COMPLETE` or
  `UPDATE_ROLLBACK_COMPLETE` with a template version at or above the minimum, and
  `iam:GetRole` on the four other roles. It never simulates policies, since
  simulation misses service control policies. A connection that has never been
  Ready stays Pending while it fails the check, and one that was Ready becomes
  Unreachable. It runs from the script, on Verify and every hour.

### Managed environments

A managed environment is an environment the control plane builds in a customer's
AWS account through a cloud connection, and then runs the same agent as a
connected one. `internal/managed` holds the create run, and
`internal/client/aws` the calls it makes, each through a role assumed afresh.

- **Request.** `managed.Creator` refuses before anything exists in AWS: no
  declared outgoing addresses (`HUB_MANAGED_OUTGOING_CIDRS`), no published chart
  or agent image, a name that is not an environment name, a region the
  connection does not allow, a node type that is not on the curated list
  (`managed.NodeTypes`), a node count outside 3 to 12, a node type the region
  does not offer, or a connection whose check fails. Then it records
  the environment (`hub_managed_environments`: its id, connection, region and
  size, see Size below) and queues the create run. The id
  is the value of the `percona.com/pds` tag on everything the environment owns, and part of its stack name
  `pds-env-<id>` and its Kubernetes cluster name `pds-<id>`.
- **Size.** The node group's size is two columns of `hub_managed_environments`,
  `node_type` and `node_count`, and both answers of an environment carry them as
  `nodeType` and `nodeCount`. A connected environment has neither. A request may
  name either, and a field it leaves out takes its own default alone,
  `store.DefaultNodeType` (m6i.xlarge) and `store.DefaultNodeCount` (3), so a
  create that names no size builds 3 x m6i.xlarge. The MCP tools send no size and
  so always build that. The same defaults are the column defaults, which is why
  an environment recorded before sizes existed reads as 3 x m6i.xlarge, what its
  stack was created with. `managed.sizeOf` checks the shape first: the type has
  to be on `managed.NodeTypes` and the count from `MinNodeCount` to
  `MaxNodeCount` (3 to 12, because the template keeps a database's members on
  different nodes and refuses fewer than three). When the request names a type
  the Creator then asks AWS whether the region offers it, as the connection's
  role with `ec2:DescribeInstanceTypeOfferings`, which the connection's
  `ec2:Describe*` already grants, so no connection needs a new template. A
  refusal, and an AWS answer that cannot be had (a 502), come before the record
  and the run. The check is per region, not per Availability Zone, so a type
  missing in one zone can still fail in the stack. The stack is built from the
  stored size, as `NodeInstanceType` and `NodeCount`, by a create and by a
  rebuild alike. No route changes the size of an existing environment. The curated list is written in
  `managed.NodeTypes` and, for the price file, in `scripts/aws-prices.sh`, and
  nothing compares them: change both together. `managed.VCPUsPerNode` holds
  each type's vCPUs for the preflight and a test requires one for every listed
  type.
  Capacity type is the third stored field, `capacity_type` (answered as
  `capacityType`, `ON_DEMAND` or `SPOT`, EKS's own names). A request may name it,
  a create that does not builds on-demand nodes, the column default makes every
  earlier environment on-demand, and any other value is refused with a 400. It
  reaches the stack as `NodeCapacityType`, and the template sets `CapacityType` on
  the node group only for Spot (`Fn::If` with `AWS::NoValue`), because EKS
  replaces a node group whose capacity type changes and an on-demand stack must
  render exactly as it did before. A Kubernetes upgrade never names the
  parameter, so the stack keeps it. The node group keeps the one chosen instance
  type, so a Spot group has no second type to fall back on when AWS reclaims
  capacity. The offering check does not know about capacity type, so a type that
  is offered On-Demand but never as Spot in a region fails in the stack.
- **Stack.** `internal/managed/templates/network_cluster.yaml` is embedded and
  run only through the connection's service role: a dedicated VPC, an EKS
  cluster with `authenticationMode` API, no creator admin rights and a private
  endpoint, a node group, and the Pod Identity agent, CoreDNS and EBS CSI
  add-ons, and a Pod Identity association that gives the release's agent its role.
  Every resource carries `percona.com/pds`, and the EBS CSI driver tags
  its volumes. The stack records `managed.TemplateRevision` as a tag and an
  output, and a test holds it equal to `managedTemplate.revision` in
  `charts/pds/compatibility.yaml`.
- **Steps.** `assume-role`, `create-stack`, `wait-stack`, `create-bucket`,
  `open-access`, `install-flux`, `write-release`, `join`, `close-access` and
  `wait-heartbeat`, shown under four phases: Creating network and Kubernetes cluster, Connecting
  to the environment, Installing PDS, and Finishing. A failed stack is reported
  once and left in place. The next attempt deletes it and makes it again,
  because CloudFormation cannot resume a failed create. An environment that
  never reports fails in Finishing, and Retry only waits again. `assume-role`
  also runs a best-effort preflight: a Region the account has not enabled, or a
  Service Quotas limit below what one environment takes (the VPC, internet
  gateway, NAT gateway and Elastic IP quotas, and the stored node count times the
  node type's vCPUs for the On-Demand Standard vCPU quota, or the Spot quota
  `L-34B43A08`, "All Standard (A, C, D, H, I, M, R, T, Z) Spot Instance Requests",
  for a Spot environment), fails the step before anything exists. A read that fails, or a role that cannot be assumed, never blocks the run, and a limit is compared with what
  one environment needs and not with what the account already uses.
- **Worker.** Every replica claims create runs under a lease and sweeps once a
  minute: it closes the Access window of a run that is no longer live, resumes
  runs paused on a connection that works again, and prunes old runs.
  `HUB_PROVISION_LEASE_TTL`, `HUB_PROVISION_MAX_ATTEMPTS` and
  `HUB_PROVISION_WINDOW_MAX_AGE` tune them. A request that arrives before the
  database has connected is refused as not connected.
- **Access window.** The public endpoint is open only to the declared outgoing
  addresses, with the control plane's access entry, while a step needs the
  Kubernetes API. A step that needs it opens the window again, since a run that
  waited for a lease holds none. The window is recorded before it opens, so the
  sweeper closes it when the worker dies, and `close-access` closes it after
  reading the real endpoint. Without declared addresses a create is refused.
- **Release.** The agent runs as one `pds` HelmRelease committed under
  `clusters/<environment>/platform/pds`, from the published chart, applied by a
  ServiceAccount made when Flux is installed. `managed.RenderRelease` builds it
  from `charts/pds/values-spoke.yaml` (`internal/managed/values-spoke.yaml` is a
  copy a test keeps equal) plus the hub address, the environment name, the agent
  image and the name of the Secret that holds the agent's token, which never
  reaches Git. `go test ./internal/managed -run Release -update` rewrites the
  golden after an intended change. The hub's Git write credentials act as
  cluster-admin on every managed environment it serves. The join script refuses
  an environment whose `pds` release a HelmRelease owns.
- **Flux and the join.** `install-flux` applies the Flux manifest of
  `managed.FluxVersion` only when its SHA-256 matches `managed.PinnedFluxDigests`
  (the digest the join script pins too, held equal by a test), waits for the
  source, kustomize and Helm controllers, and creates the accounts that apply
  what Git holds: `pds-helm` with cluster-admin for the release, and narrower
  ones for each Kustomization. `join` drops every credential an earlier attempt
  minted and mints one agent credential, so a rerun leaves one live token, then
  writes it into the Secret the release names, writes the read-only clone key,
  and points Flux at the environment's repository with three Kustomizations:
  `instances` (`clusters/<environment>/instances`, into the databases'
  namespace), `platform` (monitoring, from `platform/pmm`) and `pds` (the
  release, from `platform/pds`). The control plane reaches the Kubernetes API
  with a one-minute EKS token over the Access window and keeps no kubeconfig.
  A rerun of `join` after the agent is running changes the token in the Secret,
  which a running agent reads only when its Pod restarts.
- **Upgrades, drift and loss.** `managed.Lifecycle` looks after an environment
  once it has reported. Each environment has a weekly maintenance window of two
  hours (default Sunday 02:00 UTC, set with a day, an hour and a time zone). In
  it the control plane starts an `upgrade_pds` run for the newest version
  `support.managedUpgrade.from` lists for the version the environment runs
  (`internal/managed/compatibility.yaml` is a copy of the pin a test keeps
  equal). The run commits the version to Git and waits for the agent's heartbeat
  to report the release (`Heartbeat.Release`); no AWS role is involved. The agent
  reads the HelmRelease named by `AGENT_RELEASE_REF` (the rendered release sets
  `flux-system/pds`, and the chart grants `get` on that one name) and reports the
  newest Helm revision marked deployed, the version the last upgrade tried, and
  ready, upgrading or rolled back. A read that fails sends nothing. The
  release rolls back after one attempt, the run fails with "Upgrade failed,
  rolled back to <version>", Git is put back, and the version is skipped until a
  User upgrades early or a newer version is listed. A User may defer a version
  once, for 1 to 30 days. `upgrade_kubernetes` updates the stack through a change
  set to the template this release embeds, moving the cluster and its node group
  one minor version when asked; it names no node parameter, so the stack keeps the
  node group it was built with. Starting it reads the change set first and
  refuses one that would replace the VPC or the EKS cluster, or the node group
  without a confirm; the run checks again before executing. The hourly check
  runs CloudFormation drift detection and reads the cluster and node groups
  with the SDK, since drift detection skips them, and records what changed
  outside PDS without changing it. The node group's count and instance type
  are compared with the size stored on the environment's record, so a node group
  resized in AWS shows as drift against the size it was created with, and the
  Kubernetes version with the stack's parameter. A stale heartbeat plus a cluster EKS reports
  missing marks the environment Lost; only a User's `rebuild` run builds it
  again, from the stacks and at the chart version it ran.
- **Backups.** `create-bucket` makes `pds-<account>-<environment id>` in the
  environment's Region, blocks public access and tags it with
  `percona.com/pds`. It is outside the stack because a stack cannot delete a
  bucket that holds objects. The release registers the bucket as the BackupStorage
  `s3`, reading its access key from the Secret `pds-s3`. The agent makes that
  key, in the environment: it runs as the connection's agent role (EKS Pod
  Identity, through the stack's `AgentPodIdentity` for the release's
  ServiceAccount) and creates the IAM user `pds-<environment id>-backup` under
  `/pds/<connection id>/`, with the connection's `backup-boundary` as its
  permissions boundary, an inline policy for its own bucket and the ownership
  tag, then an access key, and writes the key straight to `pds-s3` (the
  chart's `adapter.backupKey`, read as `AGENT_BACKUP_*`; `agent.BackupKey`
  reconciles it on every beat). The key never reaches the control plane, Git, a
  stack output or a log, and the role the control plane assumes has no IAM user
  permissions. The agent role may only touch the user named after the cluster its
  session is tagged with, and the boundary caps the user at buckets named
  `pds-<account>-*`. A key that is in the Secret is left alone, because IAM
  cannot show a secret again; one lost to a failed write is made again. The
  S3 BackupStorage job retries until the Secret exists.
- **Refusals.** AWS errors become a step that fails with a typed reason (quota,
  permission, region not enabled) and one sentence that names the AWS account
  and the Kubernetes cluster and shows no raw AWS text. Throttling and role
  propagation retry by themselves, a failed `AssumeRole` pauses the run, and
  anything else gets a generic sentence that points to Percona support.
- **Delete.** `managed.DeleteKind` is a provisioning run allowed from any state,
  including a failed create; it preempts a run in progress. Steps run inside-out:
  `remove-databases` suspends the three Kustomizations, deletes every Instance
  and waits; `remove-services` deletes LoadBalancer Services and volume claims
  and waits for the load balancers only, because a claim a running pod still
  mounts, such as monitoring's, stays until the nodes go and `sweep` deletes its
  volume by tag;
  `remove-backup-user` creates the ConfigMap `pds-backup-user` in the release's
  namespace, which makes the agent delete the IAM user, its keys and policy and
  answer on the same object (the control plane's role cannot, and the user lives
  in the customer's account). It waits `Settings.BackupUserWait` (5 minutes),
  and an agent that never answers does not hold the delete: the step records
  which user stays in the account. `close-access`; `delete-stack`; `sweep`; `delete-bucket`; `forget`. If the
  Kubernetes API stays silent for `Settings.APIWait` the step records that in
  its note and the delete goes on to the cluster, so it never continues
  silently. Nothing is stored about what exists: every attempt calls
  `aws.Infra.Owned`, which searches the Resource Groups Tagging API for the
  `percona.com/pds` tag and for the tags a cluster's controllers leave
  (`kubernetes.io/cluster/<name>`, `elbv2.k8s.aws/cluster`,
  `aws:eks:cluster-name`). `Release` deletes load balancers, target groups,
  network interfaces, volumes, snapshots and security groups, and never any other
  kind. A terminated EC2 instance and a deleted NAT gateway count as gone: the
  stack removed them, and the tag search lists them for up to an hour after. A
  stack that ends `DELETE_FAILED` sweeps and is deleted again. After
  `Settings.DeleteWait` (30 minutes) a step fails with a sentence that starts
  `Delete blocked.` and names the resources; Retry re-runs only that step. There
  is no force delete. `delete-bucket` empties every version and deletes the
  bucket only when it carries the environment's tag. The role the customer owns is
  left, and so is the backup IAM user when the agent could not remove it, which a
  Delete from PDS only or an unreachable cluster also leaves.
  `managed.Remover.RemoveFromPDS` is the one thing a person can do while the
  connection is Unreachable or the environment is Lost: it cancels the environment's runs, records a delete run
  as succeeded with a message that says AWS was not touched, removes the
  environment from its Team's hub and forgets its record. `Remains` names what stays.
  Volumes are tagged by the EBS CSI addon (`extraVolumeTags` in the stack) and by
  the `taggedStorageClass` the rendered release turns on. Load balancers are tagged
  by the `service.beta.kubernetes.io/aws-load-balancer-additional-resource-tags`
  annotation (`percona.com/pds=<environment id>`) that the hub writes on the
  Service of every database it exposes and on monitoring's, reading the id from
  the environment's record (`hub.Options.OwnershipID`). A create that cannot read
  it is refused rather than written untagged. Connected environments carry none.
- **Limits.** These are not built:
  - Support access. The roles a window binds are installed by the join script,
    which a managed environment does not run, so a window on a managed
    environment gives an engineer nothing defined.
  - Git credentials per environment. One set of write credentials serves every
    environment, and because the release applies as cluster-admin they act as
    cluster-admin on every managed environment the control plane serves.
  - Mirrors and air-gapped control planes. A managed environment pulls the chart
    from `oci://ghcr.io/percona/charts`, the agent image from `HUB_AGENT_IMAGE` and the Flux
    manifest from GitHub, so a control plane that cannot reach them cannot create one.

### Sizes, estimates and the price file

The size of a managed environment is chosen on the Create environment page and
stored with the environment (see Size under Managed environments). Everything
below runs in the browser, from code in `apps/ui/src` and one generated file. The
control plane prices nothing, and it never sees the counters.

**Choose size.** Step 4 of the page, after the account and the region. Nothing is
selected when the page opens and Create stays off until a size is picked. Small,
Medium and Large are 3 x m6i.large, 3 x m6i.xlarge and 3 x m6i.2xlarge
(`sizing/environment-size.ts`). Custom starts from the size in hand, or from
3 x m6i.xlarge when none is picked. Advanced offers a node size from the curated
list (`sizing/node-specs.ts`) and a node count from 3 to 12, and any edit there
makes the size Custom, even one that lands on Small, Medium or Large. Create sends
`nodeType` and `nodeCount`, and the control plane checks both again. The vCPUs of
the size are what the page says the account's On-Demand Standard vCPU quota has to
allow, or its Spot Standard vCPU quota when Spot is chosen, the same number the
preflight compares. A "Use Spot instances" checkbox under Advanced chooses the
capacity type. It is off by default, available for every size, and does not make
the size Custom. The estimate stays at on-demand rates and says so: AWS publishes
no Spot price list the price file could be generated from, so the total is a
ceiling and the page never shows a Spot price or a discount.

**Counters and fit.** Under the size, a grid of counters (Dev, Staging and Prod
for each engine the console offers) shows what the size holds. It is planning
only: nothing about it is saved, sent or enforced, and it lives in component
state. A counter's plus turns off when one more database would not fit, and
picking a smaller size removes databases, the one that needs most first, and says
what it removed. `sizing/fit.ts` holds the math and its tests state what each size
holds: Small holds Dev databases only (three MySQL, fewer PostgreSQL), Medium one
Staging, Large one Prod and one Staging. Its rules:

- A database's pods come from the console's profiles (`@/features/profiles`).
  A database's members go on different nodes, one per node. A PostgreSQL database
  also reserves a proxy replica for each member, and a MySQL database's proxy and
  sidecars reserve nothing.
- A node's room is what it can schedule, less the platform's share, less 10% kept
  spare for uneven placement. The platform's total is split evenly across the
  nodes. It is the top of the range measured on environments built by the join
  script, and is written in `fit.ts`.
- What a node can schedule comes from `nodeAllocatable`, a formula for EKS's CPU
  hold-back and its memory reservation. Only a t3.2xlarge was read from a real
  node; every other type, including the m6i family, is the formula's figure.
- Prod is not measured: the math uses its profile.
- Pods are packed biggest first, each on the node with the most CPU left. It is an
  estimate, and the scheduler may place pods differently.

**Monthly estimate on Create environment.** `sizing/environment-cost.ts` adds up
the EKS control plane, the nodes, 20 GB of gp3 for each node's disk (the
template sets no disk size, so this is EKS's default and was not read from a built
node group), the NAT gateway with its public IPv4 address, and the gp3 disks of
the databases in the counters. It leaves out backups, data transfer and load
balancers, which depend on use, and says so under the total. A month is 730 hours.
The estimate follows every edit of the size, the region and the counters. A region
the price file does not list, or a node type missing from a listed region, keeps
the rows with their quantities and drops the prices and the total, with one
sentence saying prices are not available. Such a region still builds.

**Database create.** `features/databases/cost.ts` prices what a new database adds
each month: a gp3 disk for every member, one load balancer, and two public IPv4
addresses when access is public (one for each of two zones). Backups are named
with their price per GB and stay out of the total because they grow with the data.
Nodes are not there, because the environment already pays for them. The region is
the environment's own `region`, or else the first one its nodes report in
`capacity` (`environmentRegion`). With no region, or one the file does not list,
every row loses its price together, since every rate depends on the region.

The same form warns, and does not refuse, when the new database will not fit
(`features/databases/fit-warning.ts`). It builds one room per node in `capacity`,
which is allocatable less requested less the 10% spare, and runs the same packing
on the new database's pods. The chosen profile counts, and so do valid CPU and
memory overrides, which apply to members and not to a proxy. A database that does
not fit stays pending until nodes are added. An environment that reports no
capacity is not checked, and one that reports no nodes does not fit anything.

**The price file.** `apps/ui/src/lib/aws-prices.ts` is generated by
`scripts/aws-prices.sh` from the AWS Pricing API, and committed. For eight regions
(`us-east-1`, `us-east-2`, `us-west-1`, `us-west-2`, `sa-east-1`, `eu-west-1`,
`eu-central-1`, `ap-southeast-1`) it holds the on-demand hour of each node type
on the curated list, the EKS control plane hour, the NAT gateway hour, the gp3
GB-month, the public IPv4 hour, the load balancer hour and the S3 standard
GB-month, with the day it was generated. A node type AWS does not sell in a region
is left out of it. The console reads it for both estimates, and so does the
landing page's Cost on AWS page, which prices the join script's environment in
us-east-1, so the two cannot disagree. `apps/ui/src/lib/aws-prices.test.ts` fails
once the file is more than 180 days old, so the `ui` check goes red until the
script is rerun. `scripts/aws-prices_test.sh` runs the script against a fake `aws`. The
file is regenerated, never edited: see `apps/ui/AGENTS.md`.

### Cloud connection and managed environment routes

All of them are in the session group above and sit behind the `clusters` surface. A write needs a
signed-in member (any User of the Team, or an Organization admin acting in a Team), the same right
as minting a join token. Another Team's id answers 404.

| Route                                                                                     | What it does                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| ----------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /api/cloud-connections`, `GET /api/cloud-connections/{id}`                           | The Team's AWS accounts: state (`pending`, `ready`, `unreachable`, `out_of_date`), allowed regions, the managed environments that run through each and, on one account, the steps the connect command reported. Never the ExternalId or a role                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `POST /api/cloud-connection-tokens {allowedRegions}`                                     | Mints a one hour connect token and answers once with its public id, expiry and the connect command. Nothing reads the command back. `allowedRegions` is required: a list of region names, or `["*"]` alone for all regions. An empty list is refused, and the regions scope the IAM conditions in the stack, so the control plane never picks one for the person                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `GET /api/cloud-connection-tokens/{id}`                                                   | Where one of the Team's connect commands stands: `state` `waiting` (nobody ran it), `connecting` (it named its account, and `connectionId` appears), `ended` (cancelled or its connection is Ready) or `expired`, with the expiry and the allowed regions. The console polls it by the id the mint answered with, then reads the connection. It never returns the token or the command, and another Team's id answers 404                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `DELETE /api/cloud-connection-tokens/{id}`                                                | Cancels the command, and drops the connection it started if that was never Ready                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `POST /api/cloud-connections {accountId, region?, allowedRegions}`                                | The path with no script: a Pending connection for a typed account, answering the ExternalId and stack name once. `region` is where the stack is created: it defaults to the first allowed region and is required when `allowedRegions` is `["*"]`. Console only                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `DELETE /api/cloud-connections/{id} {confirm}`                                            | Forgets an AWS account in PDS after its typed name (the alias, or the account number). Refused while managed environments run through it. Nothing is deleted in the account                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `POST /api/cloud-connections/{id}/environments {name, region, nodeType, nodeCount}`       | `managed.Creator.Create`. Answers 202 with the environment already `creating`, carrying `nodeType` and `nodeCount`, and its run. Both are optional: left out, each is the template default (m6i.xlarge, 3). A `nodeType` off the curated list, a `nodeCount` outside 3 to 12 and a type the region does not offer are refused with 400                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `GET /api/slack/connection`                                                               | Whether Slack can be connected, why not (`not_configured` or `off`), and the connected workspace's name, who installed it and when. Never a token                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `POST /api/slack/install`                                                                 | Admin only, behind the `slack` surface. Stores a ten minute, single use state bound to the session, User and Organization, and answers the Slack authorize address                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `GET /api/slack/oauth/callback`                                                           | Slack returns the admin here. Saves the sealed connection and the workspace lookup, or saves nothing, then redirects to `/app/connectors?tab=slack&slack=connected`, `not_saved` or `taken`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `DELETE /api/slack/connection`                                                            | Admin only. Revokes the token with Slack, then deletes the connection, its lookup entry and its channel mappings                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `GET /api/slack/channels`                                                                 | Admin only. The public and private channels the app was invited to; the app never joins one itself, so this is every channel a Team can be mapped to                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `GET /api/slack/mappings`                                                                 | Admin only. Every Team with its channel and events, the events a mapping can carry and the ones a new mapping starts with (everything but warnings). Failed restores are in neither: no environment reports a failed restore yet, so the notifier has no source for it, and a mapping that names it answers 400                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `PUT /api/slack/mappings/{team}`                                                          | Admin only. Maps the Team to a channel the app is in, with its events. A channel another Team uses answers 409 until the body carries `confirmShared`. Records `slack.channel_map`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `DELETE /api/slack/mappings/{team}`                                                       | Admin only. Removes the Team's mapping and records `slack.channel_unmap`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `POST /api/slack/events`, `POST /api/slack/interactions`                                  | No session: Slack signs each request. A bad v0 signature (checked in constant time on the raw body), a timestamp more than five minutes off, a body over 1 MiB, a workspace nobody connected or an app id other than the installed one is a bare 401 and one log line with a reason and nothing from the request. A repeated event id within an hour is acknowledged and dropped. The answer comes within Slack's three seconds, and `app_uninstalled` or `tokens_revoked` then runs the console disconnect's cleanup under the System actor; the second of the two does nothing. A refresh Slack refuses marks the connection broken, with one Activity entry, until an admin reconnects the same workspace. A direct message from a linked person runs one Assistant turn, the console Chat's own, on a transcript sealed per Team in `chat_transcripts` (keyed by Organization, platform and conversation, kept 24 hours after the last message, and deleted when the link ends, the workspace disconnects or is uninstalled, or Slack deletes the account) instead of a saved conversation. A thread is one conversation and a new top-level message starts another. The answer streams into one message in the thread under a status line and continues in a second message past 12,000 characters. One turn runs per conversation at a time. Every message leaves through `ChatOutbound`, which removes credentials and makes links other than the control plane's own plain text. Message text is never logged. A change the Assistant asks for is put to the person on an approval card under the answer, with Approve and Reject buttons, and nothing changes until the person who asked presses Approve: another person's press is turned away and the card stays open for the requester. The card expires after 15 minutes. At press the control plane checks the person's link, Team, access and the `slackConversations` setting again, so a link that ended, a Team that changed, an access that dropped to read or a setting lowered to Read since the card was posted ends the approval with the reason and changes nothing. `slackConversations` is Off (no conversation is answered), Read (questions only; a change is refused with a fixed sentence) or Change (cards are offered). A delete is never offered in Slack: the person is told so with a fixed sentence and pointed to the console. Stop while a card is waiting ends it as cancelled, "Cancelled. Nothing changed.", and the card says so in place. The Slack flag is read on every request: with it off, signed requests are refused like an unknown workspace and the notifier posts nothing, with no restart. Work started by events is capped at 64 running tasks; past that a request answers 503 before its event id is remembered, so Slack's retry is processed. Stream recovery after a restart closes only the replies an earlier process left open: each open reply records the process that opened it and when, and recovery skips this process's own, ones opened after it started, and ones written to within a turn's time limit.  |
| `GET /api/environments`, `GET /api/environments/{name}`                                   | An ordinary environment, with `origin` (`connected` or `managed`), `state` (`creating`, `ready`, `degraded`, `failed`, `deleting`, `lost`) and, for a managed one, `provisioning`: the latest run, its four phases, and for a failed run `failure` with the safe sentence, one action and the typed refusal, and `lifecycle`: `chartVersion`, `pendingChartVersion`, `skippedChartVersion`, `deferred` and `deferredUntil`, `maintenanceWindow` (`day` 0 for Sunday, `hour`, `timeZone`, `nextStart`, `nextEnd`), `templateRevision`, `latestTemplateRevision`, `templateOutOfDate` and `templateSummary`, `kubernetesVersion` and `kubernetesUpgradeAvailable` (older than the version a new environment starts on), `drift` (resource and detail), and `lost` with `lostReason` "Infrastructure missing". It reads no AWS: the hourly check wrote the revision, the version, the drift and the loss |
| `POST /api/environments/{name}/runs {kind, kubernetesVersion?, confirmNodeGroupReplace?}` | `upgrade_pds`, `upgrade_kubernetes` or `rebuild`, started through `managed.Lifecycle`. Without `kubernetesVersion`, `upgrade_kubernetes` updates only the stack's template. A run already unfinished, nothing newer, a lost or unready environment, an update that would replace the network or the Kubernetes cluster, and a node group replacement without the confirm each answer 409 with one sentence. Run, retry, delete and the routes below that change an environment leave an activity entry                                                                                                                                                                                                                                                                                                                                                                                                |
| `POST /api/environments/{name}/upgrades/defer {days}`                                     | Puts the pending chart version off for 1 to 30 days, once per version. Answers the `lifecycle` object                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `PUT /api/environments/{name}/maintenance-window {day, hour, timeZone}`                   | Sets the weekly window (two hours) the control plane commits a chart upgrade in. Answers the `lifecycle` object                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `POST /api/environments/{name}/updates/preview {kubernetesVersion?}`                      | Makes the change set an update would run and removes it: `replacesNetwork`, `replacesNodeGroup` and the `changes`. It changes nothing in the account                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `GET /api/environments/{name}/remains`                                                    | What Remove from PDS only leaves in AWS: `accountId`, `region`, `stackName`, `eksName`, `bucket`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `POST /api/environments/{name}/runs/{runId}/retry`                                        | Re-runs the failed step of the latest run. An older run id is 404                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `DELETE /api/environments/{name} {confirm, scope?}`                                       | On a managed environment: the typed name starts a delete run (202). `scope: "pds_only"` forgets it in PDS only, refused unless the AWS account is Unreachable or the environment is Lost. An environment the user connected still disconnects with no body                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |

A run's failure is one object on every surface. When AWS refused a step it carries `refusal`
(`reason` of `quota`, `permission` or `region_not_enabled`, the service, the quota or action, and the
region); `provision.StepError` holds it, the step record keeps it, and the sentence names the AWS
account and the Kubernetes cluster and never AWS's own text. A kind the control plane has no steps for
answers 501.

### Support access windows

An environment has one support access record, kept per Team in
`hub_support_access`: the current window (its id, level, expiry, case reference
and key id) and the support address, which is created once and kept for the
environment's life. A new window replaces the last, so history is the activity
log, never this row.

`GET`, `POST`, `PATCH` and `DELETE /api/environments/{name}/support-access` read,
open, extend and end the window. Reading is open to any member of the
environment's Team. Opening, extending and ending go through `requireSupportAccessWriter`, the one place that decides
who may write, which today is the gate monitoring settings use. An environment of
another Team answers 404.

- Open takes `level` (`readOnly` or `admin`), `hours` (1, 4, 24 or 72) and an
  optional `caseReference`, trimmed and at most 64 characters. A value outside
  those answers 422. An environment that is not connected, or one with a window
  already opening or open, answers 409. The window starts `opening`.
- A read answers `{"window": null}` or the window with `state` (`opening`, `open`
  or `closed`), `level`, `expiresAt`, `caseReference` and, when closed,
  `closedReason` (`ended`, `expired` or `failed`). The state is computed from `expiresAt` on
  every read, so a window past its expiry reads closed whether or not anything
  has swept it.
- Extend takes `hours` and nothing else, and means "until N hours from now". It
  answers 200 with the window. Hours outside 1 to 72, or an end no later than
  the window's current one, answer 422. A window that is not open, still opening
  included, or none at all, answers 409. Level and case reference never change:
  a body that names either is refused with 400.
- The window carries `extendingTo` from an extend until the agent confirms it.
  `expiresAt` stays what the environment holds until then, so the countdown never
  promises time the environment lacks. Asking again before the confirmation
  replaces the pending `extendingTo`.
- End answers 204. Ending a window that is already closed, or was never opened,
  succeeds and writes no entry.
- Each row of `GET /api/environments` carries `supportAccess` (`state`, `level`,
  `expiresAt`) while a window is opening or open, and nothing otherwise.
- Opening writes `support_access.open`, extending `support_access.extend` and
  ending `support_access.end` to the activity log, with the environment on the entry. The agent's
  confirmations write `support_access.install` and `support_access.uninstall`,
  a window that never started writes `support_access.fail`, and one that ran
  out writes `support_access.expire`. Removing the environment writes
  `support_access.remove`. They appear in
  `GET /api/activity` and in the `entries` of
  `GET /api/environments/{name}/history`, beside the join `runs`.
- When a window has a case reference, the control plane posts a comment to that
  ServiceNow case when the agent confirms the install and when access ends
  (by an admin, or by expiry). The open note says the environment, level, expiry,
  the address's DNS name and where the engineer's steps are. Neither note carries a key, a key
  id or a connection string, and both end with the ServiceNow marker. A window
  with no case reference posts nothing, and a failed post is logged and never
  holds up opening or ending (`service.Support.NoteAccessOpened`,
  `NoteAccessEndedByAdmin` and `NoteAccessExpired`).
- No response carries the key id. The open window's response carries the same
  text as the open note, in `shareNote`, with the address's DNS name in it, so
  a member can send it to an engineer when there is no case or the post failed.
  It is set only on an open window and only for a caller who may change support
  access (the same check as opening and ending it), and no other response to a customer carries the address.

Removing an environment (`DELETE /api/environments/{name}`) takes its support
access with it: an active window's devices are deleted and its key revoked, the
support address is deleted, and the record is dropped, so the address is never
reused for another environment. `support_access.remove` is written when the
environment held a record. A network that refuses does not stop the removal: the
record is dropped and the stray sweep below deletes what is left. An agent that
still reports the window as held is told to remove its workload, as for any
window the hub does not know.

Access ends on its own. Each Team's hub service sweeps its windows at boot and
every minute: a window past its expiry has its devices deleted and its key
revoked, and only then is it stored as closed and `support_access.expire`
written, so a network that refuses is retried and the entry is written once. A
Team's service is built on its first request, so a Team with no traffic since a
restart is swept from then. The agent reports the windows it holds on every beat
and is told to close any the hub holds as closed or does not know, and it removes
a workload past its expiry by itself when it cannot reach the hub.

One more sweeper runs per process, on a hub with a database and the network
credentials. The network is shared by every Team, so it reads the records of all
Teams (`Store.AllSupportAccess`) and deletes a device carrying the environment
tag whose hostname is not an active window's id, and an address named `svc:pds-`
that no record holds. A census it cannot read deletes nothing. Address creation
and this sweep share one lock, so an address is never swept before its record is
saved.

The hub reaches the private network through `internal/client/tailnet` with two
OAuth clients, loaded from Secrets into memory and never stored. The key client
mints single-use, ephemeral keys for one shared environment tag, and lists and
deletes devices. The service client creates the private addresses, each with one
service tag and the one port `tcp:443`. Neither reaches the policy, which is
edited by hand. `SUPPORT_TAILNET_DOMAIN` is the network's MagicDNS domain, which
the hub puts after an address's name to get the DNS name the proxy keeps its
certificate under. Without it, `SUPPORT_TAILNET` and the four client settings
(`SUPPORT_TAILNET_KEY_CLIENT_ID`, `_KEY_CLIENT_SECRET`, `_SERVICE_CLIENT_ID`,
`_SERVICE_CLIENT_SECRET`) the hub makes no network call and an environment
uses a key made by hand. With some of the six and not all, the hub still
starts, logs one warning naming the missing settings, and leaves support access
off as if none were set. Off means the `support-access` surface flag is off
whatever the operator set, so `/api/features` publishes it off, the console
hides it and its routes answer 501. The tags default to `tag:pds-environment` and
`tag:pds-support`, and `SUPPORT_TAILNET_URL` points the client at a fake.

- The first open on an environment creates its address, named from a random id
  and not from the environment, and keeps it. Every open then checks the
  address's tags and ports, and a mismatch refuses the open with 502 and
  "Contact Percona support." The cause is in the hub's error log with the request
  id, which is the alert. Responses never name the network vendor.
- `MintSupportKey` makes a window's key with a 5 minute life and stores only its
  id. Asking again revokes the previous id first.
- Ending a window deletes the devices named with the window id, then revokes the
  key by id, before the window reads closed. If the network is unreachable the
  end answers 502 and the window stays as it was.

How a window starts and stops. The hub never dials the environment, so both
ride the heartbeat work queue as `support_open`, `support_extend` and `support_close` items that
carry the window id, level, expiry and the environment's address.

- The hub mints the single-use key when it hands a `support_open` to the agent.
  The key is on that reply only: the queued item and the window row never hold
  it, and an item handed out again gets a fresh key and revokes the last one.
- An agent that runs support access sends `support` on every beat: the window
  ids whose workload it holds, the ones among them whose proxy can serve
  (`serving`: the Secret named for the address's DNS name, which the
  Deployment's `pds.percona.com/support-host` annotation names, holds a key and
  a certificate that has not expired), and its confirmations since the last
  beat (`installed`, `removed`, `failed`). A beat without `support` is an agent
  that predates it, and the hub leaves its windows alone.
- Confirmations count once per window and event, so a beat sent again writes no
  second entry. A `failed` goes to the hub's log with the agent's reason and
  nothing else.
- A window reads `open` only once the agent lists it as `serving` and the
  private network approves its device to host the environment's address. Until
  the proxy holds its certificate every TLS handshake to the address times out,
  and issuing it can fail, so approval alone does not open a window. On each
  beat the hub finds the device named for the window id and asks the network
  whether the policy, or a person, has approved it for the address
  (`GET .../vip-services/{name}/device/{id}/approved` answers `approved` and
  `autoApproved`), and a serving window opens when either is true. That is
  permission, not proof: the network does not say whether the device
  advertises the address, so `open` means the workload is installed, holds its
  certificate and is allowed to serve, not that a connection was made. An open
  window is not asked about again. A network that cannot answer moves nothing.
  A hub with no private network has no address and no certificate, and opens
  on the agent's `installed`.
- While a window is opening and no install is confirmed, each beat mints a new
  key (revoking the old) until 5 minutes after the open. A window that is
  installed but not serving or not approved is not handed the open again, so
  its proxy keeps trying for the certificate. A window still in `opening` after
  5 minutes has its devices and key taken away and closes as `failed`. The customer sees one sentence in the activity log.
- An extension rides as a `support_extend` item with the window id and the new
  expiry, queued on each beat while `extendingTo` is set and no item is owed. The
  agent moves the expiry on the workload's Deployment and leaves the proxy
  running, then confirms `extended` with that expiry. The hub applies a
  confirmation only when its expiry is the pending `extendingTo`, so a repeated or
  stale one changes nothing and writes no entry. An extension that fails is
  retried on the next beat until the window expires. Ending a window drops an
  extension the agent has not run.
- A workload the agent holds for a window that is closed or unknown to the hub
  gets a `support_close`. Ending a window also drops an open the agent has not
  run. The agent also removes a workload past its expiry on its own, without the
  hub.

Per window the agent creates, in `pds-support`, the ServiceAccount
`pds-support-proxy`, the config and state Secrets, an empty Secret named for the
address's DNS name (the proxy may update it but not create it, so it holds its
certificate there), the Deployment `pds-support-proxy` and a ClusterRoleBinding named for the window that
binds `pds-support-read` or `pds-support-admin` to the group
`pds.percona.com:support`, the identity the proxy impersonates engineers into. The key and the address are in the
config Secret only. Flux does not manage any of it, and removal deletes only
objects labeled with that window's id.

The certificate Secret is the exception: it belongs to the address, carries no
window label, and outlives the window. Let's Encrypt issues one name at most 5
certificates a week, and each issuance is a DNS race that can fail, so the next
window's proxy finds the certificate and asks for none, and renews it itself
near expiry. Its private key stays in `pds-support` between windows. Removing
the environment deletes the address but not that Secret; a new address has a
new name, so it is never reused, and it goes with the namespace.

What the environment holds is installed once by the join script, on a join and
with `--update` (`install_support_access` in `connect_bootstrap.sh`), so opening
a window needs no customer step:

- The `pds-support` namespace, where the access workload runs.
- `pds-support-read` and `pds-support-admin`, the two access levels as
  ClusterRoles. Read only looks at the environment. Admin adds create, update
  and patch on `instances` and `backups`, writes on `restores` and a pod
  delete, but no delete of a database or a backup. Neither reads Secrets
  or has exec, port-forward, token minting or RBAC writes, and admin writes no
  Deployment, ServiceAccount or ConfigMap, so a window cannot change the access
  workload, its binding or the agent. RBAC cannot narrow a Secret read to the
  ones labeled for support, so no level reads them.
- `pds-support-secrets`, a Role in `pds-support` bound to the ServiceAccount
  `pds-support-proxy`, which keeps the workload's state and certificate Secrets.
  It has no `create`, so the agent makes the certificate Secret empty first.
- `pds-support-proxy`, a ClusterRole bound by a standing ClusterRoleBinding to
  the same ServiceAccount: `impersonate` on users and on the one group
  `pds.percona.com:support`. The proxy sets the engineer's login as the
  impersonated user, so users cannot be limited by name, but a group can. The
  agent does not hold it.
- `pds-support-agent`, the agent's grant: manage ServiceAccounts, ConfigMaps,
  Secrets and Deployments in `pds-support`, get, list, create and delete
  ClusterRoleBindings, and `bind` on `pds-support-read` and `pds-support-admin`
  only. Kubernetes refuses any binding to another role.

Limits to know. The proxy can impersonate any user, so a compromised proxy can
act as any user that holds permissions, such as a cluster administrator's
login. Kubernetes checks service accounts as their own resource, so those are
out of reach, and so is any group but the support one, `system:masters`
included. The binding is standing and the agent may create a ServiceAccount and
a Deployment in `pds-support`, so the agent can run a pod as the proxy's account
and reach the same impersonation: it is trusted at that level, though it holds
no `impersonate` itself. The namespace enforces the `baseline` pod security level, so the
agent cannot start a privileged pod there. The agent may bind the two roles to
any subject, itself included, and its ClusterRoleBinding delete is not limited
by name because binding names are per window. Admin's pod delete is cluster
wide, so a window can restart the agent or workload pod but not change them.
Reading database credential Secrets "selected by label", which the spec asks
of admin, is not built: it needs a mechanism other than RBAC.

### What Git holds

On join the hub writes `clusters/<environment>/cluster.yaml` and
`clusters/<environment>/instances/kustomization.yaml`. The directory keeps the name
`clusters/` because Flux on each connected environment reads that path. Create adds an Instance file
and lists it in the index, scale edits it, delete removes it. A restore into a
new database is also a new file.

The hub writes desired state to one of two places, never both:

| Hub setting                                                                               | Where it writes                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `adapter.hub.github.org` with `HUB_GITHUB_TOKEN`, or with the `HUB_GITHUB_APP_*` settings | One private repository per environment. Connect creates it and stores its name on the environment's record, so a later rename of the Organization or Team never moves it. A new environment is named `<organization>-<team>-<environment>`, each of the first two as a lower case slug of at most 16 characters. Every new name is claimed in `hub_repo_claims`, one owner per name across all organizations, and a name already claimed or already a repository on GitHub gets `-2`, `-3` and so on up to `-99`, so two environments never share a repository. An environment that joined before records carried a name keeps the one it used: its own name for a release that serves one Organization, and `<organization>-<environment>` for one that serves every Organization. The upgrade writes that name onto the record. |
| `adapter.hub.gitDir`                                                                      | A local directory. Environments clone `adapter.hub.gitURL`, and getting the directory onto that remote is outside the adapter: the lab runs a commit and push loop to Gitea.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |

On the connected environment, Flux runs a `GitRepository` named `hub` and a
`Kustomization` named `instances` with `prune: true`, applying as the
ServiceAccount `hub-instances`, which may touch `instances.core.openeverest.io`
in `pds` and nothing else. The Flux install manifest is pinned by SHA-256 in
the bootstrap script, because a release asset can be replaced and the script
applies it with cluster-admin. GitHub's host key is pinned in `known_hosts`.

The monitoring definition sits beside it in `clusters/<environment>/platform/pmm`:
the PMM HelmRelease, its HelmRepository, and a ConfigMap, `pds-alert-rules`,
that holds the curated alert rules, for MySQL, PostgreSQL and MongoDB, as a Grafana alerting provisioning
file. Each engine has service down, data volume over 85%, replication lag
over 30 seconds and connections over 90% of `max_connections`, and one node
down rule covers every engine. Each is labelled
with `pds_rule` and `severity` and keeping the `cluster` and `namespace`
labels so an alert maps to a database. PMM loads them at start into a
read-only folder named PDS. The HelmRelease mounts the ConfigMap at Grafana's
alerting provisioning directory through `extraVolumes` and `extraVolumeMounts`,
and writes the chart's own `pmm-config` volume back because setting
`extraVolumes` replaces the chart's list. A digest of the rules sits on the pod
as an annotation, so a changed rule rolls PMM. The `hub-platform` Role on the
connected environment grants ConfigMaps for this. Only a join (the join script, or a managed environment's `join` step) can install
that Role: the hub holds no kubeconfig, and the platform Kustomization runs as
`hub-platform`, which cannot edit Roles. The agent tells the hub it ran a
join of this release with the `alertRules` mark on its heartbeat. The hub
rewrites the PMM tree of an environment that runs monitoring and carries the
mark, once at start and on the first beat of an environment that joined again
afterwards, keeping its settings and chart version and committing nothing when
the tree is already current. An environment without the mark is left alone,
because Flux would refuse the whole platform tree and PMM would mount a
ConfigMap that does not exist. A settings change reads the mark under the
environment's lock, and a settings change rendered without the rules, or a beat
without the mark, makes the next beat with the mark reconcile again. The
background run ends with the process.

Never in Git: Backup and Restore objects, connection strings, passwords, the
org token, join and agent tokens.

Disconnect revokes the environment's tokens and deploy key and leaves its databases
running. Its Instance files stay in Git on purpose: with `prune: true`, an
emptied index followed by a later join of the same name would delete every
database that Kustomization owned.

### Sixta

Sixta reads a PostgreSQL or MySQL database and says what it noticed: settings
that do not fit the database's size, indexes that are missing or unused, a
N+1 query patterns, what an alert is about. It is a technical
preview. The surface flag `sixta` is off by default, because turning it on
sends a customer's database metadata to Sixta as a processor. A MongoDB database
is never read.

#### Shape

- **The control plane calls Sixta Connect.** Connect is Sixta's hosted service,
  at `https://connect.sixta.ai` (`SIXTA_CONNECT_URL` points the client at
  another host). The control plane sends one JSON-RPC `tools/call` to `/mcp`
  with an Organization token as the bearer. Nothing else of MCP is used: no
  `initialize`, no session, no stream. Redirects are not followed, and the base
  URL has to be https unless it is a loopback address.
- **Nothing of Sixta runs in an environment.** An environment needs no new
  egress. The agent collects fixed read-only inputs from the database and
  returns them as the result of a `sixta_collect` work item on the heartbeat.
  The hub sends them to Connect and keeps only what Sixta answers.
- **The token never leaves the control plane.** It is sealed in the adapter
  database under `STATE_ENCRYPTION_KEY`, read in one place,
  `service.Sixta.CallTool`, and never appears in a response, a log line, an
  error or an Activity row. The agent and the browser never hold it.
- **Sixta runs its own model.** PDS stores, sends and configures no model key
  or endpoint for it.
- **Percona provisions, or an admin pastes.** The Percona-hosted control plane
  holds one partner credential (`SIXTA_PARTNER_CREDENTIAL`, from a Secret) and
  creates a Sixta organization for each PDS Organization through Sixta's partner
  API. A self-hosted control plane has no partner credential: an admin pastes a
  token from Sixta. Whether the credential is set decides the mode the
  Connections card shows, `partner` or `paste`.

Where the code is:

| Part | Path |
|------|------|
| Connect and partner API client, and the fake Connect tests use | `adapter/internal/client/sixta`, `adapter/internal/client/sixta/sixtatest` |
| The fixed queries and their output envelope | `adapter/internal/sixtainputs` |
| Collection on the agent, and fitting results into a beat | `adapter/internal/agent/sixta.go` |
| The queue item, collections and the alert symptom | `adapter/internal/hub/sixta.go`, `adapter/internal/hub/sixta_symptom.go` |
| The connection, the read pipeline, the three events and the digest schedule | `adapter/internal/service/sixta*.go` |
| Tables | `adapter/internal/store/sixta.go`, `sixta_reads.go`, `sixta_digest.go` |
| Routes and the heartbeat hooks | `adapter/internal/api/sixta.go`, `sixta_health.go`, and the calls in `connect.go` and `databases.go` |
| The card and the database page | `apps/ui/src/features/connections/components/sixta-card.tsx`, `apps/ui/src/features/sixta` |

#### The connection

An Organization's connection is one `hub_sixta_connections` row: its state, where
the token came from (`partner` or `pasted`), the Sixta organization id when the
control plane made it, the sealed token, who enabled it and when, and the latest
allowance Sixta reported. No row is `not_connected`. Only an admin changes it,
the Organization comes from the session, and each change leaves an Activity row
(`sixta.enable`, `sixta.pause`, `sixta.resume`, `sixta.disable`, `sixta.paste`,
`sixta.disconnect`). A change that worked has a fixed sentence, and one that
failed records the error, which never holds a token.

| Control | Mode | What it does |
|---------|------|--------------|
| Enable | partner | Creates a Sixta organization named after the PDS Organization, with the install and the Organization's id as the external id (the host of `HUB_PUBLIC_URL` and the id, such as `pds.example.com/7`, so two installs on one partner credential never share one), and stores the token it returns sealed. Refused while the connection is enabled or paused. A Sixta organization whose token could not be stored is revoked again |
| Pause | partner | Tells Sixta, then moves the state to `paused`. No event queues a read while paused, and what was found stays. Sixta answers a paused organization's calls with a conflict |
| Resume | partner | Tells Sixta, then moves the state back to `enabled` |
| Disable | partner | Revokes the Sixta organization, which deletes what Sixta holds, then deletes the reads PDS stored, then moves the state to `disabled` and drops the sealed token. History lines stay. A Sixta that no longer knows the organization counts as revoked. Enable starts it again |
| Paste | paste | Stores the pasted token sealed, as `enabled`, over any earlier connection. Nothing is sent to Sixta: a token Sixta refuses is found on the first read |
| Disconnect | paste | Deletes the reads PDS stored and forgets the token. The token stays valid at Sixta until the customer revokes it there |

Pause, Resume and Disable tell Sixta first and change the state only when Sixta
answered, so a Sixta that is away leaves both as they were. A control the mode
does not have answers 409. Deleting a PDS Organization runs the same teardown
(`service.Sixta.RemoveOrganization`): a Sixta organization the control plane
made is revoked first, and the row stays if that fails, so the token is not
forgotten while it still works. That path runs whether or not the flag is on.

#### The events

A read starts when one of three things happens. `service.SixtaReads.QueueCollect`
queues the collection only while the flag is on, the Organization's connection
is `enabled` and the database is PostgreSQL or MySQL. The work queue holds one
outstanding item for a database and read.

| Event | Starts when | Agent collects | Connect calls |
|-------|-------------|----------------|---------------|
| Health check | A database that PDS created, scaled or restored becomes Ready | Settings, and on PostgreSQL the transaction ID age; on MySQL the InnoDB status sections | `sixta_health_check` |
| Daily digest | 09:00 in the environment's time zone, for each busy database | Settings, table statistics, statement statistics and catalog definitions | `sixta_health_check`, `sixta_analyze_workload`, `sixta_review_indexes`, `sixta_detect_n_plus_one` |
| Alert diagnosis | An alert on the database starts firing, and once more if it is still firing an hour later | Nothing from the database. The agent reads the last hour of the database's monitoring series, and the call names the engine, which Sixta requires | `sixta_diagnose` |

**Health check.** The API handlers that create, scale and restore a database
tell `service.SixtaHealth` that PDS changed it, whoever asked: the console, the
Chat or an agent. The next heartbeat that shows the database going Ready queues
the read. A change is waited on for 12 hours after a create or a restore and 2
hours after a scale, then forgotten, so a database that turns Ready on its own,
after a member restarted or the operator reconciled it, is not read. The call
names the engine, the major and minor version, the CPU cores and memory of each
member when the last heartbeat knew them, the settings, and on PostgreSQL the
transaction ID age. PDS records no workload for a database, so it says `mixed`.
Without settings there is nothing to check and no call is made.

**Daily digest.** `service.SixtaDigests` sweeps every minute. For each Ready
PostgreSQL and MySQL database of a connected environment, in a Team whose
Organization has Sixta enabled, it queues the digest once the day's 09:00 has
passed. The zone is the one of the city of the AWS region of an environment PDS
created (`service/sixta_digest_zones.go`), and UTC for any other environment and
for a region the table does not know. Databases are queued one every two
seconds. A digest that was missed, because the control plane was down or the
database was not Ready, is still queued up to six hours after 09:00, and one
that first shows later waits for the next day. The latest stored digest says the
day's was made, so a restart does not repeat it.

A quiet database is skipped without a trace: when the statement statistics were
not collected, or all their `calls` add up to fewer than 300, no call is made
and nothing is stored or logged. Statistics cut to fit the caps count as busy.
A skipped quiet database has no stored digest, so a restart can ask for it
again inside the same six hours. The four calls become one read: the findings
are merged and the reports joined.

A PostgreSQL digest needs statement statistics, which need two things the
collector only checks and never creates. `pg_stat_statements` has to be in
`shared_preload_libraries`, and the extension has to exist in the database
(`pg_extension`). PDS writes the library into the settings of a PostgreSQL
database it creates, or restores into a new one, and into no other: a database
that exists keeps the settings it has. PDS does not run `CREATE EXTENSION`,
because the provider has no switch for it. Without either, the statement
statistics output is `unavailable` and the digest is skipped, while the health
check still runs. A MySQL database needs `performance_schema` on and its
`statements_digest` consumer enabled, which MySQL 8 does by default.

**Alert diagnosis.** `service.SixtaAlerts` watches the alerts every agent relays
on its heartbeat (see [Alerts on the heartbeat](#alerts-on-the-heartbeat)). It
keeps, for each Team and environment, which firings it has seen, by fingerprint
and start time. An alert it has not seen starts a read, and one still firing an
hour after it started gets one more. A repeat notification, a resolve and a beat
on which monitoring could not be read never start one. On the first reading
after a restart only an alert that started in the last ten minutes counts as
new. An alert is read for the database its labels name, and one that maps to no
database is not read. Alerts that fire together on one database share one read.

The list is the agent's word, so the watcher bounds what it keeps. While the
technical preview is off or the Organization's connection is not enabled it
remembers nothing. It keeps at most 1,000 firings for an environment, the newest,
and forgets any firing that is not in the latest list, whatever total the agent
claims. A database is read at most once every ten minutes because an alert
started, so an alert that flaps does not read each time. The one more read at an
hour is made once for each alert and is not held back by that wait.

The control plane writes the symptom: the alert lines, the backup schedule and
the last day's changes from History, at most 2,000 characters. It rides onto the
collection as a `symptom` output when the agent's result comes back, and any
output of that name an agent sends is dropped. The agent adds the series as a
`metric_series` output, one row a minute for CPU, memory, connections,
replication lag and storage, read from monitoring with no connection to the
database. A read with no series, because the environment has no monitoring,
sends the symptom alone. Without a symptom there is no call.

#### What leaves the environment

Named fields only, chosen by fixed queries. Each is an output of the envelope in
`adapter/internal/sixtainputs`, in tab separated text with a header row:

| Output | Built by | Holds | Cap |
|--------|----------|-------|-----|
| `settings` | Agent | The value of a fixed list of settings: 41 PostgreSQL ones from `pg_settings`, 32 MySQL ones from `SHOW GLOBAL VARIABLES`. A setting that can hold a credential is on neither list | The list |
| `transaction_id_age` | Agent, PostgreSQL | One number: the oldest `datfrozenxid` age | One row |
| `table_stats` | Agent | Schema and table names with counts and timestamps: live and dead rows, scans, inserts, updates, deletes and vacuum times on PostgreSQL; estimated rows, sizes and create and update times on MySQL. No row is read | 5,000 tables |
| `statement_stats` | Agent | Normalised statement shapes of the database's SELECT, INSERT, UPDATE, DELETE and WITH statements, and MERGE on PostgreSQL and REPLACE on MySQL, with calls, total and mean time and rows. PostgreSQL reads `pg_stat_statements.query` and MySQL `DIGEST_TEXT`, never `QUERY_SAMPLE_TEXT`. A statement that mentions a password is left out, and MySQL also leaves out `identified` and the server's own schema. PostgreSQL keeps comments in the statement text, so the agent takes block and line comments out, and drops a statement it cannot scan to its end | 200 by total time |
| `catalog_ddl` | Agent | `CREATE TABLE` statements built from the catalog (column names, types and NOT NULL, no defaults, generated or check expressions or comments) and index definitions. An `enum` or `set` column is its type name without its members. No routine, view or trigger. An index key part that is an expression is written as `(expression)` on both engines, and a PostgreSQL partial index ends in `WHERE (predicate)`, because either can hold a constant | 5,000 tables, 10,000 indexes |
| `innodb_status` | Agent, MySQL health check | From the buffer pool and memory, log and file I/O sections of `SHOW ENGINE INNODB STATUS`, the lines that are a counter, a size or a ratio the server prints, and the history list length. No transaction line. A section header that a query printed in the transactions section is not believed: the last header of a name counts, and a line of any other shape is dropped | None of its own |
| `metric_series` | Agent, alert read | The last hour of the database's monitoring series at one minute. Read from monitoring, not from the database | None of its own |
| `symptom` | Hub, alert read | What the alert read is about, described above | 2,000 characters |

No row value, no literal in a statement and no credential leaves. Names of
schemas, tables, columns and indexes do, because the findings are about them.
Every call also carries `_meta.pds` with the event, the environment and the
database id, and Enable sends the Organization's name, and the install and
Organization id as the external id, to Sixta's partner API.

Rules the collectors keep:

- Every statement is a constant. Nothing from the database, the work item or the
  network is put into one.
- A statement runs in a read-only transaction, in a session that is read-only by
  default, with a 10 second statement limit and a 2 second lock wait. The
  session's own parameters are set after the connection string is read, so a
  string cannot loosen them.
- The agent connects with the connection string it already lists for the
  database, which carries its admin credentials. There is no new database user,
  and the password never leaves the environment: the agent takes it and the
  whole string out of an error before it reports one.
- A query that fails, or a feature the database lacks, is an output status
  (`unavailable` or `error`) with a fixed sentence and an error code, never the
  database's own text. A session that cannot open or times out is an error on
  the work result and never fails the beat.

Size limits, so a read cannot swamp a beat:

- Each output is cut at a row boundary to 192 KiB, and all of them together to
  256 KiB, and a cut output is marked `truncated`.
- A beat carries a result with inputs only while its whole body stays under 960
  KiB, which is the hub's 1 MiB limit less a margin. A result that does not fit
  waits for the next beat. One that would not fit an empty beat is sent as an
  error without its inputs, which makes the hub stop handing the item out. The
  agent holds one result for each item, and the hub takes each item once for
  each beat.
- The agent spends at most 25 seconds on one collection and 30 seconds on a
  beat's collections. An item it did not reach stays in flight on the hub and is
  handed out again after two minutes.
- Sixta's own limits are checked before sending: 256 KiB for a body, 192 KiB for
  one argument and 2,000 characters for the symptom. A payload Sixta calls too
  large is tried once more with half of each output's rows.

The hub holds the inputs only for the length of the call. The snapshot it keeps
of each heartbeat has them removed, and the hub fills in the database's sizing
from its own last heartbeat, never from the wire.

#### What the hub keeps

`hub_sixta_reads` holds one row for each Team, database and kind (`health`,
`digest` or `alert`): Sixta's findings and report, the worst severity, the
finding count, when it was read and, for each finding id, when it was first
seen. It never holds the inputs. The next read of a kind replaces its row, and a
finding that is still there keeps its first-seen time. The row goes with the
database (the heartbeat that stops listing it), on Disable and on Disconnect,
when Sixta refuses the token, and when the Organization is deleted.

Each stored read also leaves one line in the database's History, of kind
`sixta`, such as "Sixta: daily read, 3 findings (warning)". It is not an
action, so Activity does not carry a line a day for every database. History
lines are not deleted with the reads.

What Sixta answers is cut before it is kept, because it is stored and shown to
customers. A finding keeps at most 200 characters of title, 4,000 of detail and
recommendation, 500 of object, and a report keeps 64 KiB. A finding's `sql` is
kept only when it is one `CREATE INDEX`, `CREATE UNIQUE INDEX` or `DROP INDEX`
statement of at most 2,000 characters on one line, with no backslash, comment,
second statement, or control, bidirectional or invisible character. Otherwise it
is stored empty and the finding stays. The link to Sixta for more reads is kept
only when it is an https address. Both are checked in the Connect client
(`adapter/internal/client/sixta/validate.go`), so nothing downstream sees an
unchecked value.

#### Errors and the allowance

`service.SixtaReads` makes each read in the background, so a heartbeat never
waits for Sixta: four reads at once, each bounded to five minutes and each call
to 60 seconds. At most 64 collections run or wait, and one that arrives past that
is dropped and logged. A read that cannot be made is skipped until the next event,
logged and never shown, and the last stored read stays.

| Connect answers | The control plane |
|-----------------|-------------------|
| 401 | Moves the connection to `disabled`, drops the token and deletes the stored reads. Activity records it with the system as the actor |
| 409 (paused) | Skips the read |
| 429 | Skips the read. Nothing retries on Sixta's `Retry-After` |
| 5xx, no answer, a timeout | Skips the read |
| Payload too large | Tries once with half the rows, then skips it |
| A tool error on one call of a read | Leaves that call out and keeps what the other calls answered. A read whose every call is refused is skipped |
| Rejected input, a body it cannot use | Skips the read |

A partner call that fails answers 502: one sentence for a Sixta that did not
answer and another for one that said no. What Sixta said goes to the log with
the request id and never to the customer.

Every result may carry the organization's allowance of full reads for the
month. The control plane keeps the latest on the connection, and the card shows
"Sixta reads: 12 of 30 this month". The connection status derives its
`synthesis` as `used < limit`, whether full reads remain. A stored read is marked without
synthesis only when the last allowance of its calls has Sixta's own
`synthesis` set to `exhausted`. The call that uses the last of the allowance is a full
read with `used` equal to `limit`, so the counts alone would mislabel it, and
`unavailable` (Sixta could not write one this time) is not a spent allowance.
That read then carries `resumesAt` and Sixta's own link
(`talkToSixtaUrl`), and the database page shows one line on an alert finding
saying when full reads resume. The link is followed only when it is https. PDS
never shows a price.

#### Routes

Handlers are in `adapter/internal/api/sixta.go`, and the types they answer with
in `service/sixta.go` (`SixtaStatus`) and `service/sixta_reads.go`
(`SixtaDatabaseReads`).

| Route | Who | Answers |
|-------|-----|---------|
| `GET /api/connections` | Any signed in login | The stored connections as before and, while the flag is on, `sixta`: `mode`, `state`, `source`, `enabledBy`, `enabledAt` and `allowance` (`used`, `limit`, `resetsAt`, `synthesis`, `talkToSixtaUrl`). The key is absent while the flag is off, and the token is never in it |
| `POST /api/connections/sixta/enable`, `pause`, `resume`, `disable` | Admin | The status after the change. Partner mode only |
| `PUT /api/connections/sixta/token {token}` | Admin | The status after the change. Paste mode only. A token with a space in it, or over 4,096 characters, is 400 |
| `DELETE /api/connections/sixta` | Admin | The status after the change. A pasted connection only |
| `GET /api/databases/{environment}/{namespace}.{name}/sixta` | Any signed in login | `findings`, the latest of every kind, worst first, each with `id`, `kind`, `title`, `severity`, `detail`, `recommendation`, `object`, `sql`, `firstSeen` and `readAt`; and `reads`, each kind's `report`, `findingCount`, `synthesis`, and `resumesAt` and `talkToSixtaUrl` once full reads ran out |

Every Sixta route answers 501 while the flag is off and 501 where the control
plane has no database. A database of another Team is 404. The write routes
answer 409 for a change the mode or the state does not allow, 403 for a login
that is not an admin, and 502 when the partner API does not answer. The
console shows the Sixta card on the Connections page and a "Sixta noticed"
block, with a full report panel, on the Overview of a PostgreSQL or MySQL
database. An index statement in a finding is shown to copy and never run, and a
setting finding shows the recommendation with no statement.

#### Known limits

- **The wire contract with Sixta is not confirmed.** The partner API routes, the
  tool names and arguments, the result fields, the error shapes (401, 409
  `org_paused`, 429) and the `allowance` field follow Sixta's final
  integration guide. They are exercised against the fake Connect in
  `client/sixta/sixtatest` and not yet against Sixta's sandbox. A difference on
  Sixta's side is a change in `adapter/internal/client/sixta` and in the plans
  in `service/sixta_health.go`, `sixta_digest_calls.go` and `sixta_diagnose.go`,
  where the tool and argument names live.
- **Detection state is in memory.** Which changes a health check waits on, which
  alerts the watcher has seen, which digests the schedule asked for and the alert
  symptoms last as long as the process, and a hub runs one replica. A restart
  forgets a health check that was waiting, re-reads the alerts by the
  ten minute rule above, and can ask for a quiet database's digest again inside
  the six hour window.
- **No chart value for the partner credential or the Connect URL.** An operator
  sets them through `adapter.extraEnv`; see
  [deployment](deployment.md#sixta). `adapter.features.sixta` is a value, but
  `values.yaml` does not list `sixta` among its surfaces.
- **Statement statistics on PostgreSQL need a database created with the library
  loaded** and the extension created in it. An older PostgreSQL database gets the
  health check and no digest.
- **Proactive only.** No on-demand read, no Chat or MCP tool, no pod logs and no
  support case attachment.

### Why it is built this way

- **Desired state lives in Git, actions do not.** Replaying a backup or a
  restore from Git would repeat it. Only what should converge is committed.
- **No standing inbound path into a customer cluster.** The hub holds no
  kubeconfig and no route to a customer network. A managed environment's
  Kubernetes API is open to the declared addresses only while a step needs it, and
  the control plane signs in with a one-minute token.
- **Plain Flux controllers.** Flux is Apache-2.0 like this repository. The
  Flux Operator is AGPL-3.0, so it is not shipped into customer clusters.
- **Sixta is hosted, and the control plane calls it.** The alternatives were a
  Sixta pod in every environment and a customer's own Sixta reaching into its
  monitoring. A pod per environment would put Sixta's chart, image and licence
  into every environment and its token next to the databases; a customer's own
  Sixta would need a route into PMM and a Sixta to run. With Connect hosted, the
  token stays on the control plane, an environment needs no new egress, the hub
  keeps findings and not inputs, and Sixta's own model means PDS holds no model
  key. The cost is that a customer's database metadata goes to a processor,
  which is why the surface is a flag that defaults off, the console shows what
  leaves before Enable, and Sixta is named wherever its findings appear.
- **Sixta reads on events, never on demand.** A read starts when PDS changes a
  database, once a day for a busy one, or when an alert starts firing. There is
  no Investigate button and no tool for the Chat or an agent. The hub keeps the
  latest read of each database and kind, and not a history of findings.
- **Fleet tools that were considered and rejected:**
  - Open Cluster Management: a second control plane reconciling the same
    clusters beside Flux.
  - Rancher Fleet: delivery only, with no read path and no way to send a
    backup or a restore.
  - The Argo CD agent: pre-1.0, and an Argo `Application` is heavier than a
    database needs.
  - Karmada: built for workload scheduling PDS does not need.
  - GitLab agentk and KAS: puts GitLab in the read path, and its chart grants
    cluster-admin.

## Adapter to the other services

| To           | Calls                                                                                                                                                   | Credential                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| PMM          | The agent calls `GET /prometheus/api/v1/query_range` and posts the newest reading on its heartbeat. The hub charts those samples and does not call PMM. | A Grafana service account token in Secret `<release>-pmm` on the connected environment, minted by the chart's hook. PMM 3 refuses anonymous queries. When `PMM_URL` is unset the agent logs that metrics will answer pending.                                                                                                                                                                                                                                                                                                                                                                                                 |
| ServiceNow   | `/api/pellc/percona_connector/*` and the attachment API, plus the Table API to list and reply to cases                                                  | `x-sn-apikey` header and a `client_token` body field. Without both, support answers 501 and the UI hides it.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| GitHub       | `api.github.com`: create a repository, commit through the Contents API, add a deploy key                                                                | Hub only. A GitHub App installation: the adapter signs a JWT with the App key (`HUB_GITHUB_APP_ID`, `HUB_GITHUB_APP_INSTALLATION_ID`, `HUB_GITHUB_APP_PRIVATE_KEY` or `HUB_GITHUB_APP_PRIVATE_KEY_FILE`), exchanges it for an installation token that lasts an hour, and renews it before it expires or after a 401. `HUB_GITHUB_TOKEN` is the fallback for the lab and local Compose, and setting both is a start error. Enrolled environments never receive either: their image pull Secret comes from `HUB_REGISTRY_TOKEN`, a separate credential, because an installation token would expire under a running environment. |
| AI providers | Anthropic and Cursor                                                                                                                                    | The key an Organization pastes in the chat panel, sealed in the adapter database. There is no operator key in the chart or the environment.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| Sixta Connect | Hub only: `POST /mcp` of `https://connect.sixta.ai` (`tools/call`), and Sixta's partner API at `/partner/v1/organizations` on the same host | An Organization token as the bearer for `/mcp`, sealed in the adapter database and read only by `service.Sixta.CallTool`. The partner API takes the partner credential, which only the Percona-hosted control plane has (`SIXTA_PARTNER_CREDENTIAL`). See [Sixta](#sixta). |

### Chat requests to Anthropic

`adapter/internal/client/claude` sends every Chat model call. A request that names no model runs on `claude-sonnet-5-5`
at effort `low`, the level Anthropic suggests for chat. The model list marks that model as the default, and a new chat
starts on it.

- **Cache.** The tool list (the registry's, for the Chat's tier) and the system prompt (the Chat's role, the registry's
  instructions and the answer format) are the stable prefix, ended by one `cache_control` breakpoint on the
  system block. Nothing that changes per request comes before it: the instruction to answer without tools, sent on the
  last round, goes after the tool results. From the second model call of a turn on, and on later turns within the
  cache's lifetime, the API reports the prefix under `cache_read_input_tokens`. The adapter logs each call's usage at
  debug level.
- **Valid for current models.** A request never ends on an assistant turn, forces a tool with `tool_choice`, or sets
  `temperature`, `top_p` or `top_k`. The final round's `tool_choice: none` stays. `max_tokens` leaves room for
  adaptive thinking.
- **Responses go back unchanged.** Within a turn, each response is sent back as the API returned it, thinking blocks
  and their signatures included. Earlier turns go back as the saved text.
- **Refusals.** Models with a server-side fallback send `fallbacks: "default"` with the beta
  `server-side-fallback-2026-07-01`. A turn that still ends in `stop_reason: refusal` answers with a fixed sentence
  instead of failing, and the partial output is dropped. Effort and fallback are sent only to models that accept them,
  so a model picked from the list that predates them still works.
- **Streaming.** A call that has a text listener sends `stream: true` and reads the server-sent events: `message_start`
  for the usage it opens with, a `content_block_start`, deltas and `content_block_stop` for each block, `message_delta`
  for the stop reason and the final token counts, and `error` for a failure after the stream opened. Each block is
  rebuilt from its deltas, a thinking block with its signature and a tool call with its parsed input, and goes back to
  the API as that raw JSON. When a fallback model takes over part way, the blocks written before the switch are kept only
  if they are text. The HTTP timeout still bounds the whole call. The adapter uses its own client rather than
  `github.com/anthropics/anthropic-sdk-go`: it already owns the raw block round trip and the beta fields, and the stream
  reader is one small file, so the SDK would add a dependency and its retry behavior for no gain.
- **Deprecated models.** A turn that names a model Anthropic has deprecated or retired runs on the default: a
  conversation saved on one continues on the default from its next turn, a new chat that picks one starts on the
  default, and the conversation list and thread report the default. The model list still shows what Anthropic lists.

### Chat requests to Cursor

A Cursor turn drives Cursor Cloud Agents with no repository attached. The agent cannot call a tool, so the answer keeps
its JSON form and the emulated tool protocol: the adapter reads each `tool_calls` reply, calls each tool through the
registry and sends the results back as the next run. The tool list in the agent's first prompt is the registry's.

- **One agent per conversation.** The first turn creates the agent, and the conversation keeps its id in
  `hub_chat_conversations.agent_id`. A later turn starts a run on that agent and sends only the new question, since the
  agent already holds the earlier turns. A question carries the current database list ahead of it, so the list is as new
  as the question and not as old as the agent. The system prompt stays the same on every round. The agent is given the
  system prompt, the tool list and the model once, when it is created, so a conversation keeps the ones its agent
  started with until a new agent takes over.
- **A new agent takes over** when the kept one refuses a run with a 4xx other than a refused key or a request limit: it
  is deleted, archived, or still running a turn that timed out. The new agent starts from the stored thread, the same
  way a conversation's first turn does, and the conversation keeps its id. The agent that refused is deleted. A 5xx, a
  request limit or a refused key leaves the agent as it is and fails the turn.
- **Deleting a conversation deletes its agent** at Cursor. It is best effort: the conversation is gone whether or not
  Cursor answers, and a failure is logged. A first turn that fails takes its conversation back and deletes the agent it
  started. A kept agent holds the conversation's history at Cursor until the conversation is deleted.
- **No faster endpoint.** The Cloud Agents API has no completion endpoint and no way to ask a model without an agent, so
  every answer is a run, polled every 500 ms until it finishes. Its run stream (`/v1/agents/{id}/runs/{runId}/stream`,
  server-sent events) is not used, which is why a Cursor answer arrives whole.

### The Chat's stream

`POST /api/chat` with `Accept: text/event-stream` answers a turn as events. A client that does not ask for a stream
gets the whole reply as one JSON object, whichever provider answers.

| Event          | Data                                                         | Meaning                                                                                        |
| -------------- | ------------------------------------------------------------ | ---------------------------------------------------------------------------------------------- |
| `conversation` | `{conversationId}`                                           | The message is saved and the conversation exists. Sent first.                                  |
| `progress`     | `{label}`                                                    | A step of the turn, such as `Thinking` or `Reading status`.                                    |
| `text`         | `{delta}`                                                    | The next piece of the answer's text. The pieces, in order, add up to the reply's text.         |
| `reply`        | `{conversationId, text, actions}`                            | The end of the turn: the whole saved text and the buttons. It replaces whatever `text` showed. |
| `error`        | `{code, message}`                                            | The turn failed after the stream opened. The pieces shown so far are not saved.                |
| `pending`      | `{}`                                                         | A retried first message that is still being answered: wait on its conversation.                |
| `approval`     | `{id, tool, title, database, destructive, lines, expiresAt}` | A change the model asked for. The turn waits until it is answered, rejected or expired.        |
| `approval_end` | `{id, outcome}`                                              | How an approval ended: `approved`, `rejected`, `expired` or `cancelled`.                       |

A comment line, `: ping`, keeps the connection alive while the model works or an approval waits.

With Anthropic, `text` events follow the model. The answer is plain text. Buttons that open something are a structured part at its end, one
line `<actions>[{"label":"View status","kind":"status","id":"environment/namespace.name"}]</actions>`, which the adapter cuts out of
the text as it arrives and reads once the call ends. A button of a kind the console does not know, or one that names a
database the caller cannot see, is dropped. A tool round writes text too: it is shown, a new paragraph starts when the
next round writes, and a structured part in a tool round is discarded. Text is released at word boundaries, and a line
that could carry a credential is held until it ends, so the redaction that saved replies get applies to what is
streamed. A private key that has begun is held until it ends, and one that never ends is dropped. An answer that stops
at the token limit ends with a sentence saying it was cut off, and its structured part is discarded. A turn whose model
refuses sends a `reply` with a fixed sentence, which replaces the text already shown.

Cursor does not stream. Its answer keeps the JSON form and the emulated tool protocol, and arrives as one `text` event
followed by the `reply`.

The saved message is the text the person saw, with its buttons. A dropped connection leaves the turn running, and the
reply is in the conversation when the person comes back.

## State

The HTTP adapter's PostgreSQL is not a customer database. It holds bcrypt
password hashes, sessions, organizations, environment inventory, join token hashes,
cloud connections with their connect token hashes and reported steps, deploy keys,
the work queue, support access windows, database history, usage
samples, saved chats and provisioning runs.
Connection secrets are sealed with AES-GCM under `STATE_ENCRYPTION_KEY`, 32
bytes kept in a Secret and never in the database. Losing that key makes every
sealed row unreadable. `STATE_ENCRYPTION_KEYS_RETIRED` lets a rotated key
still open old rows.

- The schema is GORM `AutoMigrate` on every start, under a PostgreSQL advisory
  lock. There is no down migration. The first start after the release before
  Organizations turns each owner it keyed rows by into an Organization with a
  default Team and an admin User that keeps its login, moves every row, signed
  in browser and unspent invite link under that Team and User, and drops the old
  columns and tables. It needs `STATE_ENCRYPTION_KEY` to re-seal values against
  their new owner, and the old release cannot run against the database afterwards.
- `/readyz` waits on this database and nothing else. An OpenEverest, PMM or
  ServiceNow outage keeps the UI up so it can explain the outage.
- A hub runs one replica: the work queue and the environment inventory cache are
  per process.
- A release serves one named Organization, or every Organization when
  `adapter.state.organization` is `*`. Each row is keyed by Team, and connections by Organization, and a request for
  another Organization's id answers 404.
- Sixta keeps two tables: `hub_sixta_connections`, one row per Organization
  with its token sealed like any connection secret, and `hub_sixta_reads`, the
  latest read of each database and kind for a Team. What each holds and when it
  goes is in [Sixta](#sixta).
- A provisioning run is the record of one create, upgrade, rebuild or delete of a
  managed environment: ordered steps with a status, an attempt count and a safe
  failure sentence, written before a step starts and after it ends. It never holds
  a credential, token, key or kubeconfig. `internal/provision` works them. Any
  replica claims a run with `FOR UPDATE SKIP LOCKED` and a renewable lease, and a
  restart is a lapsed lease. A partial unique index allows one unfinished run per
  environment, a failed one included. A failed `upgrade_pds` or `upgrade_kubernetes`
  run is the exception for any later run, which cancels it, so a rolled-back
  upgrade does not stop the next one or the hourly check. Delete is the other exception: it cancels an idle
  run and flags a running one, whose worker stops at the next lease renewal. A
  step is the unit of retry: transient errors back off (five attempts over about
  ten minutes by default), then the run is Failed and Retry re-runs from the
  failed step. A lost cloud connection pauses the run without spending an attempt.
  The sweeper closes any Access window whose run is finished, paused, failed,
  cancelled or without a live lease, or whose window is older than `HUB_PROVISION_WINDOW_MAX_AGE` (30 minutes by default),
  and drops the runs of an environment 90 days after its delete finished.
