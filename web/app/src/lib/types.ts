// Shapes the API returns: the contract between the UI and the control plane.

export type Role = "owner" | "editor" | "viewer";
export type SessionState = "starting" | "running" | "paused" | "stopped" | "failed";

export interface User {
  id: number;
  username: string;
}

export interface Me {
  user: User;
  model: string;
  toft_url: string;
  admin?: boolean;
  /** Garth's release, 0.0.N. */
  version?: string;
  /** The display zone's two layers; lib/time.ts resolves them. */
  time_zone?: { user: string; install: string };
}

export interface Project {
  id: string;
  name: string;
  owner: string;
  owner_id: number;
  upstream_url?: string;
  default_branch: string;
  role: Role;
  shared: boolean;
  created_at?: string;
  /** Why the caller can see it. */
  via?: ProjectVia;
  /** When the caller last opened it. */
  last_opened?: string;
  /** Starred by the caller. */
  favorite?: boolean;
  /** Put away: readable, no new sessions, out of the list. */
  archived_at?: string;
}

export interface ProjectVia {
  kind: "own" | "group" | "direct";
  group?: string;
  group_id?: string;
  shared_by?: string;
  /** A temporary share ends at this time. */
  expires_at?: string;
}

export interface Member {
  username: string;
  role: Exclude<Role, "owner">;
  /** A temporary share ends at this time. */
  expires_at?: string;
}

export interface Session {
  id: string;
  /** The org policy it runs under, fixed when it was made; absent when there was none. */
  policy_project?: string;
  policy_commit?: string;
  project_id: string;
  user_id: number;
  username: string;
  branch: string;
  claim: string;
  state: SessionState;
  error?: string;
  created_at: string;
  /** When it stopped or failed; absent while it is going. */
  ended_at?: string;
  /** The branch it was cut from, when not the project's default. */
  base?: string;
  /** The Toft failure it was opened to fix (Fix with Garth), by id. */
  fix?: SessionFix;
}

/** A failure on a Toft app, and where Ship takes its fix. */
export interface SessionFix {
  kind: "deploy" | "run" | "event";
  id: string;
  install_id: string;
  install_name?: string;
  app: string;
  app_id: string;
  branch: string;
}

export interface Commit {
  hash: string;
  subject: string;
  author: string;
  when: string;
}

export interface ProjectDetail {
  project: Project;
  members: Member[];
  sessions: Session[];
  log: Commit[] | null;
}

export interface SessionDetail {
  session: Session;
  project: Project;
  mine: boolean;
}

export type MergeStatus = "up_to_date" | "fast_forward" | "merged" | "conflict" | "no_branch";
export interface MergeResult {
  status: MergeStatus;
  commit?: string;
  conflicts?: string[];
}

// ---- planned ----

export interface FileEntry {
  name: string;
  path: string;
  type: "file" | "dir";
  size?: number;
  modified?: string;
  /** Session workspace only: git's view of the file. */
  change?: "modified" | "added" | "untracked" | "deleted";
}

export interface FileContent {
  path: string;
  size: number;
  binary: boolean;
  text?: string;
  truncated?: boolean;
}

export interface UsagePoint {
  day: string; // YYYY-MM-DD
  cost: number;
}

export interface UsageBreakdown {
  key: string;
  label: string;
  cost: number;
  input_tokens: number;
  output_tokens: number;
  requests: number;
}

export interface Usage {
  currency: "USD";
  today: number;
  month: number;
  budget?: number; // monthly, USD
  daily_budget?: number;
  live_sessions: number;
  rate_per_hour: number; // spend over the last hour
  daily: UsagePoint[];
  by_project: UsageBreakdown[];
  by_model: UsageBreakdown[];
  recent: UsageSessionRow[];
}

export interface UsageSessionRow {
  session_id: string;
  project: string;
  project_id: string;
  username?: string;
  branch: string;
  model: string;
  started: string;
  /** When it stopped or failed; absent while it is going. */
  ended?: string;
  error?: string;
  state: SessionState;
  cost: number;
  input_tokens: number;
  output_tokens: number;
}

export interface Profile {
  username: string;
  display_name: string;
  email: string;
  git_name: string;
  git_email: string;
  default_model: string;
  toft_url: string;
  created_at: string;
  last_seen: string;
  admin: boolean;
  notify_budget: boolean;
  personal_instructions: string;
  /** "" follows the install, "browser" this browser, else a zone name. */
  time_zone: string;
}

export interface AdminUser {
  username: string;
  display_name: string;
  admin: boolean;
  status: "active" | "suspended" | "invited";
  projects: number;
  live_sessions: number;
  month_cost: number;
  today_cost: number;
  rate_per_hour: number;
  budget?: number;
  daily_budget?: number;
  last_seen?: string;
}

export interface AdminLiveSession {
  session_id: string;
  username: string;
  project: string;
  project_id: string;
  model: string;
  started: string;
  state: SessionState;
  pod: string;
  node: string;
  cpu_m: number;
  mem_mi: number;
  cost: number;
  rate_per_hour: number;
  last_activity: string;
}

export interface AdminOverview {
  today: number;
  month: number;
  rate_per_hour: number;
  live_sessions: number;
  warm_pods: number;
  users_active_today: number;
  org_budget?: number;
  org_daily_budget?: number;
  per_minute: { t: string; cost: number }[]; // last 60 minutes
  top_users: { username: string; today: number; rate_per_hour: number }[];
  daily: UsagePoint[];
}

export interface ModelPolicy {
  id: string;
  label: string;
  provider: string;
  enabled: boolean;
  is_default: boolean;
  input_per_mtok: number;
  output_per_mtok: number;
  cache_read_per_mtok: number;
  cache_write_per_mtok: number;
  /** Group ids it is limited to; empty is everyone. */
  groups: string[];
  month_cost: number;
}

/** A model as a person sees it: available false is limited to groups they're not in. */
export type ModelChoice = Omit<ModelPolicy, "month_cost"> & { available: boolean };

/** A model OpenRouter lists, priced per million tokens. */
export interface OpenRouterModel {
  id: string;
  name: string;
  context: number;
  input_per_mtok: number;
  output_per_mtok: number;
  cache_read_per_mtok: number;
  cache_write_per_mtok: number;
  /** Costs nothing; OpenRouter rate-limits it, and its providers may keep prompts. */
  free: boolean;
  /** Takes tool calls, which the agent needs. */
  tools: boolean;
  added: boolean;
}

/** OpenRouter's key: never the key itself, only where it comes from and, when saved here, its last four characters. */
export interface OpenRouterKey {
  source: "" | "settings";
  key?: { last4: string; set_by: string; set_at: string };
}

export interface OpenRouterCatalog {
  /** There is a key, saved on Admin → Models. */
  configured: boolean;
  models: OpenRouterModel[];
  error?: string;
}

export interface Policies {
  /** Times are shown in this zone for whoever hasn't chosen one; "" is each browser's. */
  display_time_zone: string;
  install_name: string;
  /** Idle sandboxes the warm pool keeps; absent leaves the pool as deployed. */
  warm_sandboxes?: number;
  default_user_budget?: number;
  default_user_daily_budget?: number;
  org_budget?: number;
  org_daily_budget?: number;
  on_budget_exceeded: "warn" | "block";
  session_idle_minutes: number;
  session_max_hours: number;
  max_sessions_per_user: number;
  allow_private_projects: boolean;
  allow_imports: boolean;
  /** Where project dependencies may come from: none, your mirrors, or public registries. */
  package_installs: "off" | "mirrors" | "public";
  mirrors: { kind: string; url: string }[];
  /** A shell in the session sandbox beside the agent. */
  allow_terminal: boolean;
  group_creation: "everyone" | "admins";
  sign_in: "dev" | "oidc";
}

export interface SandboxInfo {
  image: string;
  pi_version: string;
  toft_version: string;
  warm_pool: number;
  warm_ready: number;
  cpu_limit: string;
  mem_limit: string;
  disk: string;
  runtime_class: string;
  egress: string[];
  blocked: string[];
}

export interface AuditEvent {
  id: number;
  at: string;
  actor: string;
  action: string;
  target: string;
  detail?: string;
  /** The request behind it; absent for what Garth did on its own. */
  ip?: string;
  user_agent?: string;
  /** user_agent as a person would name it. */
  client?: string;
}

// ---- spending alerts ----

/** Whose spending a rule watches. `each_user` checks every person separately. */
export type AlertScope = "org" | "each_user" | "user" | "project" | "self";
/** What is measured: this month, today, the last hour's rate, or one session. */
export type AlertMetric = "month" | "day" | "rate" | "session";
export type AlertChannel = "in_app" | "email" | "slack";
export type AlertAudience = "admins" | "person" | "both";

export interface AlertRule {
  id: string;
  scope: AlertScope;
  /** The username or project id, for `user` and `project`. */
  subject?: string;
  subject_label?: string;
  metric: AlertMetric;
  /** Dollars, or a percentage of the budget when `unit` is "budget_pct". */
  threshold: number;
  unit: "usd" | "budget_pct";
  channels: AlertChannel[];
  audience: AlertAudience;
  slack_channel?: string;
  enabled: boolean;
  created_by: string;
  /** Present while the watched figure is over the line. */
  firing: boolean;
  /** The watched figure now, in dollars — for `each_user`, the highest person. */
  current: number;
  /** The line in dollars, resolved from a percentage where needed. */
  limit_usd: number;
  last_fired?: string;
}

export interface AlertEvent {
  id: string;
  at: string;
  rule_id: string;
  scope: AlertScope;
  subject: string;
  metric: AlertMetric;
  value: number;
  limit_usd: number;
  read: boolean;
  /** A notice (an access request, a model request): its sentence and where it leads. */
  text?: string;
  link?: string;
}

// ---- models catalog, trusted sources, sandbox egress ----

export interface CatalogModel {
  id: string;
  label: string;
  provider: string;
  /** Has AWS granted this account the model? Granting happens in the Bedrock console. */
  access: "granted" | "not_requested" | "pending";
  context: string;
  input_per_mtok: number;
  output_per_mtok: number;
  cache_read_per_mtok: number;
  cache_write_per_mtok: number;
  added: boolean;
}

export interface SourcePolicy {
  mode: "any" | "listed" | "off";
  patterns: string[];
}

export interface EgressPolicy {
  mode: "internet" | "listed";
  destinations: { host: string; why: string }[];
  /** Hosts project secrets are bound to that sandboxes can't reach: the secrets wait until one is listed. */
  waiting?: { host: string; projects: string[] }[];
}

// ---- groups, ownership, admin stats, sign-in, templates ----

export interface GroupMember { username: string; display_name: string; role: "manager" | "member" }
export interface GroupProject { id: string; name: string; access: "owner" | "editor" | "viewer" }
export interface Group {
  id: string;
  name: string;
  description: string;
  /** "oidc" groups come from the identity provider's groups claim and are managed there. */
  source: "local" | "oidc";
  members: GroupMember[];
  projects: GroupProject[];
  created_by: string;
  created_at: string;
  /** The caller's place in it. Every administrator is a manager of an org-wide group. */
  my_role?: "manager" | "member";
  /** Every administrator manages it and owns the projects it owns. Only administrators set it. */
  org_wide: boolean;
  /** Tags an administrator attached, key to value. */
  tags: Record<string, string>;
  /** Set by an administrator: what members get where they have none of their own. */
  default_model?: string;
  member_budget?: number;
  member_daily_budget?: number;
}

export interface ProjectExtras {
  /** Set when a group owns the project; its managers act as owners (and every administrator, if it is org-wide). */
  owner_group?: { id: string; name: string };
  group_grants: { group_id: string; name: string; role: "editor" | "viewer"; members: number; expires_at?: string }[];
  template_id: string;
}

export interface AdminProject {
  id: string;
  name: string;
  owner: string;
  owner_kind: "user" | "group";
  people: number;
  groups: number;
  sessions_30d: number;
  live: number;
  month_cost: number;
  /** Absent: no session ever. */
  last_activity?: string;
  template: string;
  source: string;
  shared: boolean;
  archived_at?: string;
  /** No session for 90 days. */
  idle: boolean;
}

export interface AdminUserDetail {
  username: string;
  /** Tags an administrator attached, key to value. */
  tags: Record<string, string>;
  display_name: string;
  email: string;
  /** Garth vouches for it to Toft: the identity provider verified it, or an administrator set it. */
  email_verified: boolean;
  admin: boolean;
  status: AdminUser["status"];
  joined: string;
  last_seen?: string;
  budget?: number;
  daily_budget?: number;
  month_cost: number;
  today_cost: number;
  sessions_30d: number;
  tokens_30d: number;
  daily: UsagePoint[];
  by_model: UsageBreakdown[];
  projects: { id: string; name: string; role: Role | "group"; via?: string; month_cost: number }[];
  groups: { id: string; name: string; role: "manager" | "member" }[];
  recent: UsageSessionRow[];
}

export interface OidcConfig {
  enabled: boolean;
  display_name: string;
  issuer: string;
  client_id: string;
  secret_set: boolean;
  scopes: string;
  username_claim: string;
  groups_claim: string;
  admin_group: string;
  sync_groups: boolean;
  redirect_uri: string;
  last_test?: { ok: boolean; at: string; message: string };
}

export interface SandboxTemplate {
  id: string;
  name: string;
  description: string;
  image: string;
  cpu: string;
  memory: string;
  disk: string;
  warm: number;
  warm_ready: number;
  tools: string[];
  is_default: boolean;
  status: "ready" | "pulling" | "failed";
  status_message?: string;
  who: "everyone" | "groups";
  groups: string[];
  projects: number;
  live: number;
}

/** Someone invited into a live session. */
export interface SessionGuest {
  username: string;
  display_name: string;
  access: "watch" | "drive";
  online: boolean;
}

// ---- git hosts ----

export type GitHostKind = "github" | "gitlab" | "bitbucket" | "azure";

/** A git host this install talks to, set up by an administrator. */
export interface GitHost {
  id: string;
  kind: GitHostKind;
  name: string;
  base_url: string;
  /** github_app: the organization installs Garth's app; oauth: each person authorizes. */
  auth: "github_app" | "oauth";
  app_name?: string;
  installations?: { org: string; repos: "all" | number }[];
  /** The OAuth (or GitHub App) client people connect through; its secret is write-only. */
  client_id?: string;
  secret_set: boolean;
  enabled: boolean;
  projects: number;
  people_connected: number;
}

/** One person's link to a git host: fetches and pushes are theirs. */
export interface GitConnection {
  host_id: string;
  account?: string;
  connected_at?: string;
}

export interface PullRequest {
  number: number;
  url: string;
  title: string;
  state: "open" | "draft" | "merged" | "closed";
  checks: "passing" | "failing" | "pending" | "none";
  review: "approved" | "changes_requested" | "waiting" | "none";
  base: string;
  head: string;
}

// ---- notifications, sign-up gate, messages, storage ----

export interface NotifySettings {
  email: {
    enabled: boolean;
    host: string;
    port: number;
    tls: "starttls" | "tls" | "none";
    username: string;
    password_set: boolean;
    from: string;
    admin_address: string;
    last_test?: { ok: boolean; at: string; message: string };
  };
  slack: {
    enabled: boolean;
    token_set: boolean;
    default_channel: string;
    workspace?: string;
    last_test?: { ok: boolean; at: string; message: string };
  };
}

export type JoinMode = "open" | "approval" | "invite";

export interface Messages {
  pending: string;
  refused: string;
  suspended: string;
  approved: string;
  announcement?: { text: string; tone: "info" | "attention" | "danger"; ends_at?: string; enabled: boolean };
}

export interface GitHubSignIn {
  enabled: boolean;
  client_id: string;
  secret_set: boolean;
  callback_url: string;
}

export type AnnouncementAudience = "all" | "admins";

export interface AnnouncementEmail {
  id: string;
  subject: string;
  body: string;
  link_url: string;
  link_text: string;
  audience: AnnouncementAudience;
  status: "draft" | "sending" | "sent";
  created_by: string;
  created_at: string;
  updated_at: string;
  resend_of?: string;
  sent_by?: string;
  sent_at?: string;
  completed_at?: string;
  resolved: number;
  delivered: number;
  failed: number;
  skipped: number;
  abandoned: number;
  pending: number;
}

export interface AnnouncementRecipient {
  id: number;
  username: string;
  email?: string;
  status: "pending" | "delivered" | "failed" | "skipped" | "abandoned";
  reason?: string;
  attempts: number;
  completed_at?: string;
}

export interface AnnouncementEstimate {
  audience: AnnouncementAudience;
  total: number;
  deliverable: number;
  skipped_suspended: number;
  skipped_no_address: number;
}

export interface Invite {
  email: string;
  invited_by: string;
  at: string;
  groups: string[];
}

export interface PendingUser {
  username: string;
  display_name: string;
  email: string;
  signed_in_at: string;
  via: string;
}

export interface StorageReport {
  disks: { mount: string; label: string; size_gb: number; used_gb: number; holds: string[] }[];
  /** Running sessions: their workspace on the node's own disk. */
  workspaces: { session_id: string; username: string; project: string; node: string; used_gb: number; last_saved: string; last_activity: string }[];
  /** Paused sessions: a snapshot in object storage, restored onto any warm pod. */
  snapshots: { session_id: string; username: string; project: string; size_gb: number; paused_at: string }[];
  snapshot_store: { bucket: string; total_gb: number; monthly_cost: number };
  repos: { project: string; project_id: string; size_mb: number; branches: number }[];
  images: { image: string; size_gb: number; templates: string[] }[];
  warn_at: number;
  danger_at: number;
}

// ---------- spend over time ----------

/** Whose spend: your own, one project's (everyone on it), or one person's (administrators). */
export type SpendScope = { kind: "me" } | { kind: "project"; id: string } | { kind: "user"; name: string } | { kind: "org" };
/** What the chart's stacks and the breakdown table are. */
/** group divides a person's spend equally between their groups; `tag:<key>` (the organization's only) between the values of a cost-allocation tag. */
export type SpendSplit = "project" | "model" | "person" | "group" | `tag:${string}`;

/** Admin → Settings, "Org policy": the project holding the baseline every session follows. */
export interface OrgPolicyState {
  project: { id: string; name: string } | null;
  /** The default-branch commit new sessions get now. */
  commit?: string;
  last_change?: { hash: string; author: string; when: string; subject: string };
  skills: string[];
  prompts: string[];
  /** The baseline has a SYSTEM.md. */
  system: boolean;
  bytes: number;
  /** Why the baseline can't be used; sessions don't start until it's fixed or cleared. */
  error?: string;
  /** Projects that can be picked: hosted in Garth, not archived. */
  candidates: { id: string; name: string }[];
}

/** A session's "Instructions in effect". */
export interface SessionInstructions {
  org: { project_id: string; project_name: string; commit: string; system: boolean; skills: string[]; prompts: string[]; shadowed: string[] } | null;
  personal: boolean;
}

/** A key administrators attach to people and groups, each with one value of its own. */
export interface Tag {
  key: string;
  description: string;
  /** Spend can be split by its values on Admin → Costs. */
  cost_allocation: boolean;
  created_by: string;
  created_at: string;
  /** How many people and groups carry it, and the values in use. */
  people: number;
  groups: number;
  values: string[];
}

export interface SpendQuery {
  from: string; // YYYY-MM-DD, inclusive, UTC
  to: string; // YYYY-MM-DD, inclusive, UTC
  split: SpendSplit;
  project?: string;
  model?: string;
}

export interface SpendSeries {
  key: string;
  label: string;
  cost: number;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  sessions: number;
  /** Last day with any spend, YYYY-MM-DD. */
  last_day?: string;
  /** For a project: whose it is (a person, or a group), and whether it was deleted. */
  owner?: string;
  owner_is_group?: boolean;
  deleted?: boolean;
}

export interface SpendReport {
  from: string;
  to: string;
  total: number;
  /** The same number of days immediately before `from`, with the same filters. */
  previous_total: number;
  series: SpendSeries[];
  daily: { day: string; cost: number; by: Record<string, number> }[];
  /** The last twelve calendar months, whatever the range, with the same filters; the last is this month so far. */
  monthly: { month: string; cost: number; requests: number; budget?: number }[];
  budget?: number;
  daily_budget?: number;
  /** What the filters can be set to in this scope. */
  options: { projects: { key: string; label: string }[]; models: { key: string; label: string }[] };
}

// ---------- project settings ----------

/** A variable every new session on the project gets in its environment. A secret's value is write-only. */
export interface ProjectVar {
  name: string;
  secret: boolean;
  /** Present for a plain variable; never for a secret. */
  value?: string;
  /** A secret's destinations: the pod listener adds it to requests to these hosts only. */
  hosts: string[];
  /** Bound hosts not under Admin → Sandbox: the secret is kept but goes nowhere until one is listed. */
  blocked?: string[];
  updated_at: string;
  updated_by: string;
}

export interface ProjectSettings {
  name: string;
  description: string;
  default_branch: string;
  /** Overrides each person's own default for sessions on this project. */
  default_model?: string;
  /** USD; sessions on the project stop (or warn, per Policies) past these. */
  monthly_budget?: number;
  daily_budget?: number;
  /** Other repositories a session may fetch as its person, beyond the trusted sources. */
  fetch_repos: string[];
  /** Only the owner merges a branch that changes AGENTS.md, memory/ or .pi/. */
  owner_merges_instructions: boolean;
  /** The Toft install sessions deploy to; empty for the default one. */
  toft_install?: string;
  vars: ProjectVar[];
}

// ---------- your sign-ins ----------

export interface SignInSession {
  id: string;
  /** "Chrome on macOS" */
  client: string;
  ip: string;
  location?: string;
  signed_in_at: string;
  last_active: string;
  method: "oidc" | "dev";
  current: boolean;
}

// ---------- system health ----------

export type CheckState = "ok" | "warn" | "fail";
export interface HealthCheck {
  id: string;
  group: "Control plane" | "Cluster" | "Model gateway" | "Storage" | "Integrations";
  name: string;
  state: CheckState;
  detail: string;
  /** How long the check took, ms. */
  took_ms: number;
}
export interface SystemInfo {
  version: string;
  commit: string;
  built_at: string;
  started_at: string;
  go: string;
  host: string;
  data_dir: string;
  /** What encrypts stored git host tokens. */
  credential_key: { kind: "local" | "kms"; id?: string };
  database: { path: string; size: number; users: number; projects: number; sessions: number };
  cluster: { name: string; version: string; nodes: number; agent_sandbox: string; runtime_classes: string[] };
  components: { name: string; version: string; note?: string }[];
  checked_at: string;
  checks: HealthCheck[];
}

// ---------- a past session ----------

export interface TranscriptEntry {
  at: string;
  role: "user" | "assistant" | "tool" | "system";
  /** Who typed it, for a session shared to drive. */
  author?: string;
  text: string;
  tool?: { name: string; summary: string; output?: string; error?: boolean };
}
export interface SessionTranscript {
  session_id: string;
  project_id: string;
  project: string;
  username: string;
  branch: string;
  model: string;
  state: SessionState;
  started: string;
  ended?: string;
  cost: number;
  input_tokens: number;
  output_tokens: number;
  /** What happened to the branch. */
  outcome: { kind: "merged" | "pull_request" | "pushed" | "nothing"; detail?: string; url?: string };
  entries: TranscriptEntry[];
}

/** A Toft install an administrator attached; sessions deploy to it by name. */
/** A linked app as the session sees it on Toft, read with the session's key. */
export interface SessionToftApp {
  app: string;
  install_id: string;
  install: string;
  /** False: not on Toft yet, or not visible to this person. */
  known: boolean;
  url?: string;
  status?: string;
  deploy?: { id: string; status: "pending" | "building" | "success" | "failed" | string; branch?: string; created_at: string };
  error?: string;
}

/** A Toft app a project deploys to, on one of the listed installs. */
export interface ToftAppLink {
  install_id: string;
  /** Empty once the install was removed from Admin → Toft installs. */
  install_name?: string;
  url?: string;
  app: string;
  added_at: string;
  added_by: string;
}

/** What /open/toft offers for a link from a Toft app's page. */
export interface OpenFromToft {
  install: { id: string; name: string; url: string };
  app: string;
  repo?: string;
  match: "linked" | "repo" | "none";
  project?: { id: string; name: string; role: string; can_manage: boolean };
  import: boolean;
  import_refusal?: string;
  /** Linked to a project the person can't open. */
  hidden?: boolean;
  /** The failure a Fix with Garth link names, by id, and the branch the app
   *  deploys from. */
  fix?: { kind: "deploy" | "run" | "event"; id: string; what: string };
  branch?: string;
  /** Why the project found can't take a fix (it follows no git host). */
  fix_refusal?: string;
}

/** Where a fix session's Ship has got to; state "" before the first. */
export interface ShipState {
  state: "" | "pushing" | "deploying" | "rerunning" | "shipped" | "failed" | "rolling_back" | "rolled_back";
  message?: string;
  commit: string;
  branch: string;
  app: string;
  /** The commit is on the host's branch, whatever followed. */
  pushed: boolean;
  deployment?: string;
  /** What was serving before; Roll back returns to it. */
  prior?: string;
  rerun?: string;
  rerun_status?: string;
  started_at?: string;
  finished_at?: string;
}

/** What the landing posts to start a session for a fix. */
export interface FixStart {
  fix: string;
  branch: string;
  install_id: string;
  app: string;
  app_id: string;
}

export interface ToftInstall {
  id: string;
  name: string;
  url: string;
  is_default: boolean;
  /** Projects that deploy there. */
  projects: number;
  added_at: string;
  added_by: string;
}

/** A file on a session branch that changes what every agent on the project follows. */
export interface InstructionChange {
  path: string;
  change: "added" | "modified" | "deleted";
  diff: string;
}

/** The warm pool on Admin → Sandbox: idle sandboxes, and which are on an old image. */
export interface WarmPool {
  size: number;
  ready: number;
  /** What Admin → Settings set; null when the pool is as deployed. */
  setting: number | null;
  /** The image the pool's template names now. */
  image: string;
  idle: { name: string; image: string; ready: boolean; stale: boolean }[];
  max: number;
}
