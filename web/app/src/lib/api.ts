// Every call the UI makes, in one place; the types in lib/types.ts are the
// contract with the control plane.

import type {
  FixStart, ShipState,
  GitHubSignIn, AnnouncementEmail, AnnouncementRecipient, AnnouncementEstimate, AnnouncementAudience,
  WarmPool,
  UsageSessionRow,
  NotifySettings, JoinMode, Messages, Invite, PendingUser, StorageReport, GitConnection, GitHost, SessionGuest, AdminProject, AdminUserDetail, Group, Tag, OrgPolicyState, SessionInstructions, OpenRouterCatalog, OpenRouterKey, OidcConfig, ProjectExtras, SandboxTemplate, CatalogModel, EgressPolicy, SourcePolicy, AlertEvent, AlertRule, AdminLiveSession, AdminOverview, AdminUser, AuditEvent, FileContent, FileEntry, Me, ToftInstall, ToftAppLink, OpenFromToft, ModelChoice, SessionToftApp, InstructionChange,
  Member, MergeResult, ModelPolicy, Policies, Profile, Project, ProjectDetail,
  SandboxInfo, Session, SessionDetail, Usage, SpendQuery, SpendReport, SpendScope, ProjectSettings, SignInSession, SystemInfo, SessionTranscript,
} from "@/lib/types";
import { noteFetchError, noteResponse } from "@/lib/connection";

export class ApiError extends Error {
  readonly status: number;
  readonly body: Record<string, unknown>;
  constructor(status: number, message: string, body: Record<string, unknown> = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.body = body;
  }
}

export function statusOf(error: unknown): number | undefined {
  return error instanceof ApiError ? error.status : undefined;
}

export function isRefusal(error: unknown): boolean {
  const s = statusOf(error);
  return s === 401 || s === 403 || s === 404;
}

/** Called on a 401 from anything but /api/me: the cookie expired mid-use. */
let onExpired: (() => void) | null = null;
export function setOnExpired(fn: () => void) {
  onExpired = fn;
}

export type AnnouncementDraft = Pick<AnnouncementEmail, "subject" | "body" | "link_url" | "link_text" | "audience">;

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let r: Response;
  try {
    r = await fetch(path, {
      method,
      headers: body !== undefined ? { "content-type": "application/json" } : {},
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  } catch (e) {
    noteFetchError(e);
    throw e;
  }
  noteResponse(r);
  if (r.status === 401 && path !== "/api/me") onExpired?.();
  if (r.status === 204) return undefined as T;
  const data = (await r.json().catch(() => ({}))) as Record<string, unknown>;
  if (!r.ok) throw new ApiError(r.status, (data.error as string) || r.statusText, data);
  return data as T;
}

/** A multipart POST: the fields as JSON in "project", a file beside them. */
async function requestForm<T>(path: string, fields: unknown, fileField: string, file: File): Promise<T> {
  const form = new FormData();
  form.append("project", JSON.stringify(fields));
  form.append(fileField, file);
  let r: Response;
  try {
    r = await fetch(path, { method: "POST", body: form });
  } catch (e) {
    noteFetchError(e);
    throw e;
  }
  noteResponse(r);
  if (r.status === 401) onExpired?.();
  const data = (await r.json().catch(() => ({}))) as Record<string, unknown>;
  if (!r.ok) throw new ApiError(r.status, (data.error as string) || r.statusText, data);
  return data as T;
}

/** `{k: undefined}` would vanish in JSON; send null, which the server reads as "clear it". */
function withNulls<T extends object>(p: T, keys: string[]): T {
  const out = { ...p } as Record<string, unknown>;
  for (const k of keys) if (k in p && (p as Record<string, unknown>)[k] === undefined) out[k] = null;
  return out as T;
}

/** GET …/spend; the server also answers ?format=csv. */
function spendURL(scope: SpendScope, q: SpendQuery, csv = false): string {
  const base = scope.kind === "me" ? "/api/me/spend" : scope.kind === "org" ? "/api/admin/spend" : scope.kind === "project" ? `/api/projects/${scope.id}/spend` : `/api/admin/users/${encodeURIComponent(scope.name)}/spend`;
  const p = new URLSearchParams({ from: q.from, to: q.to, split: q.split });
  if (q.project) p.set("project", q.project);
  if (q.model) p.set("model", q.model);
  if (csv) p.set("format", "csv");
  return `${base}?${p}`;
}

export const api = {
  // ---- live ----
  me: () => request<Me>("GET", "/api/me"),
  /** A refusal carries `denied` (pending, refused, suspended): the sign-in page shows the administrator's message for it. */
  login: (username: string) => request<unknown>("POST", "/api/login", { username }),
  logout: () => request<void>("POST", "/api/logout"),
  /** Public: the ways in — the development sign-in, single sign-on. */
  localLogin: (username: string, password: string) => request<unknown>("POST", "/api/auth/local/login", { username, password }),
  signInMethods: () => request<{ dev: boolean; local?: boolean; github?: boolean; oidc?: { display_name: string } }>("GET", "/api/auth/methods"),

  listProjects: () => request<Project[]>("GET", "/api/projects"),
  starters: () => request<{ id: string; label: string; about: string }[]>("GET", "/api/starters"),
  createProject: (in_: { name: string; upstream_url?: string; starter?: string; members?: Member[] }) =>
    request<Project>("POST", "/api/projects", in_),
  /** The first commit is the archive's files (at most 256 MB). */
  createProjectFromZip: (in_: { name: string; members?: Member[] }, zip: File) =>
    requestForm<Project>("/api/projects", in_, "zip", zip),
  getProject: (id: string) => request<ProjectDetail>("GET", `/api/projects/${id}`),
  deleteProject: (id: string) => request<void>("DELETE", `/api/projects/${id}`),
  archiveProject: (id: string, on: boolean) => request<Project>(on ? "POST" : "DELETE", `/api/projects/${id}/archive`),
  /** A share with `expires_at` ends then. */
  putMembers: (id: string, members: Member[]) =>
    request<Member[]>("PUT", `/api/projects/${id}/members`, members.map(({ username, role, expires_at }) => ({ username, role, expires_at }))),
  setFavorite: (id: string, on: boolean) => request<{ favorite: boolean }>(on ? "PUT" : "DELETE", `/api/me/favorites/${id}`),
  /** With a fix (Fix with Garth), the session starts from the branch the app
   *  deploys from and the agent is told the failure; a live one is told it. */
  startSession: (projectId: string, fix?: FixStart) => request<Session>("POST", `/api/projects/${projectId}/sessions`, fix),

  getSession: (id: string) => request<SessionDetail>("GET", `/api/sessions/${id}`),
  notify: () => request<NotifySettings>("GET", "/api/admin/notifications"),
  /** Passwords and tokens are write-only: send one to replace it, leave it out to keep it. */
  saveNotify: (p: { email?: Partial<NotifySettings["email"]> & { password?: string }; slack?: Partial<NotifySettings["slack"]> & { token?: string } }) => request<NotifySettings>("PUT", "/api/admin/notifications", p),
  testNotify: (which: "email" | "slack", to: string) => request<NotifySettings>("POST", "/api/admin/notifications/test", { which, to }),
  joinMode: () => request<JoinMode>("GET", "/api/admin/sign-in/join"),
  setJoinMode: (m: JoinMode) => request<JoinMode>("PUT", "/api/admin/sign-in/join", m),
  invites: () => request<Invite[]>("GET", "/api/admin/invites"),
  invite: (emails: string[], groups: string[]) => request<Invite[]>("POST", "/api/admin/invites", { emails, groups }),
  revokeInvite: (email: string) => request<Invite[]>("DELETE", `/api/admin/invites/${encodeURIComponent(email)}`),
  pendingUsers: () => request<PendingUser[]>("GET", "/api/admin/approvals"),
  decide: (name: string, approve: boolean) => request<PendingUser[]>("POST", `/api/admin/approvals/${encodeURIComponent(name)}`, { approve }),
  /** Public: the sign-in page reads them. */
  messages: () => request<Messages>("GET", "/api/messages"),
  saveMessages: (p: Partial<Messages>) => request<Messages>("PUT", "/api/admin/messages", p),
  storage: () => request<StorageReport>("GET", "/api/admin/storage"),
  gitHosts: () => request<GitHost[]>("GET", "/api/git-hosts"),
  patchGitHost: (id: string, p: Partial<GitHost> & { client_secret?: string }) => request<GitHost[]>("PATCH", `/api/admin/git-hosts/${id}`, p),
  /** Your accounts on the enabled git hosts. */
  gitConnections: () => request<GitConnection[]>("GET", "/api/me/git"),
  /** Connecting goes to the host to authorize, and comes back to Connections; disconnecting is at once. */
  setGitConnection: async (host: string, on: boolean): Promise<GitConnection[]> => {
    if (!on) return request<GitConnection[]>("DELETE", `/api/me/git/${host}`);
    const r = await request<{ url: string }>("POST", `/api/me/git/${host}/connect`);
    location.assign(r.url);
    return new Promise<GitConnection[]>(() => {}); // the page is leaving
  },
  /** People invited into a live session, to watch or drive. */
  sessionGuests: (id: string) => request<SessionGuest[]>("GET", `/api/sessions/${id}/guests`),
  setSessionGuests: (id: string, g: SessionGuest[]) =>
    request<SessionGuest[]>("PUT", `/api/sessions/${id}/guests`, g.map(({ username, access }) => ({ username, access }))),
  /** The shim saves the work first; the pod goes. 409 when the work couldn't be saved. */
  pauseSession: (id: string) => request<Session>("POST", `/api/sessions/${id}/pause`),
  /** A new pod, with the saved work restored; the session is "starting" until it runs. */
  resumeSession: (id: string) => request<Session>("POST", `/api/sessions/${id}/resume`),

  stopSession: (id: string) => request<void>("DELETE", `/api/sessions/${id}`),
  /** Only an ended session; withBranch removes its branches too. */
  deleteSession: (id: string, withBranch: boolean) => request<void>("POST", `/api/sessions/${id}/delete${withBranch ? "?branch=1" : ""}`),
  /** A branch that changes AGENTS.md, memory/ or .pi/ merges only confirmed: 409 carries `instruction_changes` otherwise. */
  /** A confirmation names the commit whose changes were read (`head`); a branch that moved since is 409 with `branch_moved`. */
  mergeSession: (id: string, confirm?: { head: string }) =>
    request<MergeResult>("POST", `/api/sessions/${id}/merge`, confirm ? { confirm_instructions: true, head: confirm.head } : { confirm_instructions: false }),
  /** AGENTS.md, memory/ and .pi/ files the branch changes against the default branch, as of commit `head`. */
  /** What the session's agent follows: the org baseline it runs under, and whether personal instructions apply. */
  sessionInstructions: (id: string) => request<SessionInstructions>("GET", `/api/sessions/${id}/instructions`),
  /** Fix with Garth: push the session onto the app's deploy branch and redeploy it. */
  getShip: (id: string) => request<ShipState>("GET", `/api/sessions/${id}/ship`),
  ship: (id: string) => request<ShipState>("POST", `/api/sessions/${id}/ship`),
  rollbackShip: (id: string) => request<ShipState>("POST", `/api/sessions/${id}/ship/rollback`),
  instructionChanges: (id: string) => request<{ head: string; changes: InstructionChange[] }>("GET", `/api/sessions/${id}/instruction-changes`),
  /** The session preview's address: a link that carries its own access, since the page can't use the sign-in cookie. */
  previewBase: (id: string) => request<{ base: string }>("GET", `/api/sessions/${id}/preview`),
  sessionSocketURL: (id: string) =>
    `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/sessions/${id}/ws`,


  projectTree: (id: string, ref: string, path: string) =>
    request<FileEntry[]>("GET", `/api/projects/${id}/tree?${new URLSearchParams({ ref, path })}`),
  projectBlob: (id: string, ref: string, path: string) =>
    request<FileContent>("GET", `/api/projects/${id}/blob?${new URLSearchParams({ ref, path })}`),
  /** A branch as a zip: a plain link, so the browser downloads it. */
  projectArchiveURL: (id: string, ref: string) => `/api/projects/${id}/archive?${new URLSearchParams({ ref })}`,
  projectBranches: (id: string, _def?: string) =>
    request<{ name: string; default: boolean; updated: string }[]>("GET", `/api/projects/${id}/branches`),

  /** GET /api/me/spend · /api/projects/{id}/spend · /api/admin/users/{name}/spend ?from=&to=&split=&project=&model=
   *  — the gateway's metered calls summed per UTC day. Also ?format=csv, which the export uses when built. */
  spend: (scope: SpendScope, q: SpendQuery) => request<SpendReport>("GET", spendURL(scope, q)),
  myUsage: () => request<Usage>("GET", "/api/me/usage"),
  mySessions: () => request<{ active: UsageSessionRow[]; ended: UsageSessionRow[] }>("GET", "/api/me/sessions"),
  /** GET /api/me/profile · PATCH /api/me/profile */
  profile: () => request<Profile>("GET", "/api/me/profile"),
  saveProfile: (p: Partial<Profile>) => request<Profile>("PATCH", "/api/me/profile", p),

  /** GET /api/admin/overview */
  adminOverview: () => request<AdminOverview>("GET", "/api/admin/overview"),
  /** GET /api/admin/users · PATCH /api/admin/users/{name} */
  adminUsers: () => request<AdminUser[]>("GET", "/api/admin/users"),
  /** A budget present but undefined is cleared (back to the default). */
  adminPatchUser: (name: string, p: Partial<AdminUser> & { email?: string }) =>
    request<AdminUser>("PATCH", `/api/admin/users/${encodeURIComponent(name)}`, withNulls(p, ["budget", "daily_budget"])),
  adminSessions: () => request<AdminLiveSession[]>("GET", "/api/admin/sessions"),
  adminStopSession: (id: string) => request<void>("DELETE", `/api/admin/sessions/${id}`),
  /** GET /api/admin/models · PATCH /api/admin/models/{id} */
  adminModels: () => request<ModelPolicy[]>("GET", "/api/admin/models"),
  /** The enabled models, each marked whether this person may use it. */
  models: () => request<ModelChoice[]>("GET", "/api/models"),
  /** Ask the administrators for a model limited to other groups. */
  requestModel: (id: string, reason?: string) => request<{ ok: boolean }>("POST", `/api/models/${encodeURIComponent(id)}/request`, { reason }),
  adminPatchModel: (id: string, p: Partial<ModelPolicy>) => request<ModelPolicy[]>("PATCH", `/api/admin/models/${encodeURIComponent(id)}`, p),
  /** GET /api/admin/models/catalog — what Bedrock offers in this region, with this account's access */
  modelCatalog: () => request<CatalogModel[]>("GET", "/api/admin/models/catalog"),
  /** GET /api/admin/models/openrouter — what OpenRouter lists, when it is set up */
  openRouterCatalog: () => request<OpenRouterCatalog>("GET", "/api/admin/models/openrouter"),
  openRouterKey: () => request<OpenRouterKey>("GET", "/api/admin/openrouter/key"),
  /** Checked with OpenRouter before it is saved. */
  setOpenRouterKey: (key: string) => request<OpenRouterKey>("PUT", "/api/admin/openrouter/key", { key }),
  removeOpenRouterKey: () => request<OpenRouterKey>("DELETE", "/api/admin/openrouter/key"),
  /** POST /api/admin/models */
  adminAddModel: (m: Omit<ModelPolicy, "month_cost" | "is_default" | "groups">) => request<ModelPolicy[]>("POST", "/api/admin/models", m),
  /** DELETE /api/admin/models/{id} */
  adminRemoveModel: (id: string) => request<ModelPolicy[]>("DELETE", `/api/admin/models/${encodeURIComponent(id)}`),
  /** Which git URLs a project may be imported from. */
  /** Readable by everyone (the new-project dialog); only an administrator saves it. */
  sourcePolicy: () => request<SourcePolicy>("GET", "/api/sources"),
  saveSourcePolicy: (p: SourcePolicy) => request<SourcePolicy>("PUT", "/api/admin/sources", p),
  /** Where a sandbox may connect. */
  egressPolicy: () => request<EgressPolicy>("GET", "/api/admin/sandbox/egress"),
  saveEgressPolicy: (p: EgressPolicy) => request<EgressPolicy>("PUT", "/api/admin/sandbox/egress", p),
  /** GET /api/admin/policies · PATCH */
  /** Readable by everyone signed in (pages decide what to offer from it); saving is an administrator's. */
  adminPolicies: () => request<Policies>("GET", "/api/policies"),
  /** A budget present but undefined is cleared. */
  adminSavePolicies: (p: Partial<Policies>) =>
    request<Policies>("PATCH", "/api/admin/policies", withNulls(p, ["default_user_budget", "default_user_daily_budget", "org_budget", "org_daily_budget"])),
  adminSandbox: () => request<SandboxInfo>("GET", "/api/admin/sandbox"),
  adminPool: () => request<WarmPool>("GET", "/api/admin/sandbox/pool"),
  /** Organization, everyone, a person, a project. */
  adminAlerts: () => request<AlertRule[]>("GET", "/api/admin/alerts"),
  /** A person's own. */
  myAlerts: () => request<AlertRule[]>("GET", "/api/me/alerts"),
  saveAlert: (r: Partial<AlertRule>) => request<AlertRule>(r.id ? "PUT" : "POST", r.id ? `/api/alerts/${r.id}` : "/api/alerts", r),
  deleteAlert: (id: string) => request<{ ok: boolean }>("DELETE", `/api/alerts/${id}`),
  /** Everything that fired. */
  alertEvents: () => request<AlertEvent[]>("GET", "/api/admin/alerts/events"),
  /** What was delivered to you. */
  notifications: () => request<AlertEvent[]>("GET", "/api/me/notifications"),
  markNotificationsRead: () => request<{ ok: boolean }>("POST", "/api/me/notifications/read"),
  /** Anyone may create a group (unless Policies say administrators only) and manages the ones they create. */
  groups: () => request<Group[]>("GET", "/api/groups"),
  group: (id: string) => request<Group>("GET", `/api/groups/${id}`),
  /** Only administrators make an org-wide group. */
  createGroup: (name: string, description: string, orgWide = false) => request<Group>("POST", "/api/groups", { name, description, org_wide: orgWide }),
  /** Paste usernames or addresses; the members it has stay. */
  addGroupMembers: (id: string, names: string) => request<{ added: string[]; skipped: { name: string; why: string }[]; group: Group }>("POST", `/api/groups/${id}/members`, { names }),
  setGroupDefaults: (id: string, d: { default_model: string; member_budget: number | null; member_daily_budget: number | null }) => request<Group>("PUT", `/api/admin/groups/${id}/defaults`, d),
  patchGroup: (id: string, p: { name?: string; description?: string; members?: Group["members"]; org_wide?: boolean }) => request<Group>("PATCH", `/api/groups/${id}`, p),
  deleteGroup: (id: string) => request<void>("DELETE", `/api/groups/${id}`),
  /** Administrators: the org policy project ("" clears it). */
  orgPolicy: () => request<OrgPolicyState>("GET", "/api/admin/org-policy"),
  setOrgPolicy: (projectId: string) => request<OrgPolicyState>("PUT", "/api/admin/org-policy", { project_id: projectId }),
  /** Administrators: the tags people and groups can carry, and their values. */
  tags: () => request<Tag[]>("GET", "/api/admin/tags"),
  createTag: (t: { key: string; description: string; cost_allocation: boolean }) => request<Tag[]>("POST", "/api/admin/tags", t),
  patchTag: (key: string, p: { description?: string; cost_allocation?: boolean }) => request<Tag[]>("PATCH", `/api/admin/tags/${encodeURIComponent(key)}`, p),
  deleteTag: (key: string) => request<void>("DELETE", `/api/admin/tags/${encodeURIComponent(key)}`),
  /** Replace a person's or a group's tags, key to value. */
  setUserTags: (name: string, tags: Record<string, string>) => request<Record<string, string>>("PUT", `/api/admin/users/${encodeURIComponent(name)}/tags`, tags),
  setGroupTags: (id: string, tags: Record<string, string>) => request<Group>("PUT", `/api/admin/groups/${id}/tags`, tags),
  /** Owning group, group grants, template. */
  projectExtras: (id: string) => request<ProjectExtras>("GET", `/api/projects/${id}/extras`),
  setGroupGrants: (id: string, g: ProjectExtras["group_grants"]) =>
    request<ProjectExtras>("PUT", `/api/projects/${id}/groups`, g.map(({ group_id, role, expires_at }) => ({ group_id, role, expires_at }))),
  transferProject: (id: string, _name: string, groupId: string) => request<ProjectExtras>("POST", `/api/projects/${id}/transfer`, { group_id: groupId }),
  setProjectTemplate: (id: string, t: string) => request<ProjectExtras>("PATCH", `/api/projects/${id}`, { template: t }),
  adminProjects: () => request<AdminProject[]>("GET", "/api/admin/projects"),
  /** GET /api/admin/users/{name} */
  /** What a Toft administrator enters to trust Garth as an issuer. */
  toftIssuer: () => request<{ issuer: string; enabled: boolean; subject_claim: string; discovery: string }>("GET", "/api/admin/toft/issuer"),
  adminDeleteUser: (name: string) => request<void>("DELETE", `/api/admin/users/${encodeURIComponent(name)}`),
  adminDeleteProject: (id: string) => request<void>("DELETE", `/api/admin/projects/${id}`),
  adminUser: (name: string) => request<AdminUserDetail>("GET", `/api/admin/users/${encodeURIComponent(name)}`),
  /** The client secret is write-only. */
  oidc: () => request<OidcConfig>("GET", "/api/admin/sign-in/oidc"),
  saveOidc: (p: Partial<OidcConfig> & { client_secret?: string }) => request<OidcConfig>("PUT", "/api/admin/sign-in/oidc", p),
  testOidc: () => request<OidcConfig>("POST", "/api/admin/sign-in/oidc/test"),
  githubSignIn: () => request<GitHubSignIn>("GET", "/api/admin/sign-in/github"),
  saveGitHubSignIn: (p: { enabled?: boolean; client_id?: string; client_secret?: string }) => request<GitHubSignIn>("PUT", "/api/admin/sign-in/github", p),
  announcementEmails: () => request<{ can_send: boolean; announcements: AnnouncementEmail[] }>("GET", "/api/admin/announcement-emails"),
  announcementEmail: (id: string) => request<{ announcement: AnnouncementEmail; recipients: AnnouncementRecipient[]; resendable: number; can_send: boolean }>("GET", `/api/admin/announcement-emails/${id}`),
  createAnnouncementEmail: (p: AnnouncementDraft) => request<AnnouncementEmail>("POST", "/api/admin/announcement-emails", p),
  saveAnnouncementEmail: (id: string, p: AnnouncementDraft) => request<{ announcement: AnnouncementEmail }>("PUT", `/api/admin/announcement-emails/${id}`, p),
  deleteAnnouncementEmail: (id: string) => request<void>("DELETE", `/api/admin/announcement-emails/${id}`),
  estimateAnnouncementAudience: (audience: AnnouncementAudience) => request<AnnouncementEstimate>("GET", `/api/admin/announcement-emails/estimate?audience=${audience}`),
  testAnnouncementEmail: (id: string) => request<{ sent_to: string }>("POST", `/api/admin/announcement-emails/${id}/test`),
  sendAnnouncementEmail: (id: string) => request<{ announcement: AnnouncementEmail }>("POST", `/api/admin/announcement-emails/${id}/send`),
  resendAnnouncementEmail: (id: string) => request<{ announcement: AnnouncementEmail }>("POST", `/api/admin/announcement-emails/${id}/resend`),
  duplicateAnnouncementEmail: (id: string) => request<AnnouncementEmail>("POST", `/api/admin/announcement-emails/${id}/duplicate`),
  /** The Toft installs sessions deploy to, by name; readable by everyone. */
  sessionToftApps: (sessionId: string) => request<{ signed_in: boolean; install?: string; apps: SessionToftApp[] }>("GET", `/api/sessions/${sessionId}/toft/apps`),
  toftApps: (projectId: string) => request<ToftAppLink[]>("GET", `/api/projects/${projectId}/toft-apps`),
  /** app_id is the app's id on Toft, which a link from Toft carries; typed in the settings it is the slug alone. */
  linkToftApp: (projectId: string, install_id: string, app: string, app_id?: string) => request<ToftAppLink[]>("POST", `/api/projects/${projectId}/toft-apps`, { install_id, app, app_id }),
  unlinkToftApp: (projectId: string, install_id: string, app: string) =>
    request<ToftAppLink[]>("DELETE", `/api/projects/${projectId}/toft-apps/${encodeURIComponent(install_id)}/${encodeURIComponent(app)}`),
  /** Changes nothing: what a link from a Toft app can open. */
  openFromToft: (q: { toft: string; app: string; app_id?: string; repo?: string; fix?: string; branch?: string }) => request<OpenFromToft>("POST", "/api/open/toft", q),
  toftInstalls: () => request<ToftInstall[]>("GET", "/api/toft"),
  addToftInstall: (name: string, url: string) => request<ToftInstall[]>("POST", "/api/admin/toft", { name, url }),
  updateToftInstall: (id: string, p: { name?: string; url?: string; is_default?: boolean }) => request<ToftInstall[]>("PATCH", `/api/admin/toft/${id}`, p),
  removeToftInstall: (id: string) => request<ToftInstall[]>("DELETE", `/api/admin/toft/${id}`),
  /** Discovered from the cluster's SandboxTemplates (`garth/template` label). */
  templates: () => request<SandboxTemplate[]>("GET", "/api/sandbox/templates"),
  patchTemplate: (id: string, p: Partial<Pick<SandboxTemplate, "is_default" | "who" | "groups">>) => request<SandboxTemplate[]>("PATCH", `/api/admin/sandbox/templates/${id}`, p),
  /** Owner (or the owning group's managers) and administrators. */
  projectSettings: (id: string, _fallback?: { name: string; default_branch: string }) => request<ProjectSettings>("GET", `/api/projects/${id}/settings`),
  /** A budget or model present but undefined is cleared. */
  saveProjectSettings: (id: string, p: Partial<Omit<ProjectSettings, "vars">>) =>
    request<ProjectSettings>("PATCH", `/api/projects/${id}/settings`, withNulls(p, ["default_model", "monthly_budget", "daily_budget"])),
  /** A secret's value is write-only (omit it to keep the stored one), and it names the hosts it is sent to. */
  putProjectVar: (id: string, v: { name: string; secret: boolean; value?: string; hosts?: string[] }) =>
    request<ProjectSettings>("PUT", `/api/projects/${id}/vars/${v.name}`, { secret: v.secret, value: v.value, hosts: v.hosts }),
  deleteProjectVar: (id: string, name: string) => request<ProjectSettings>("DELETE", `/api/projects/${id}/vars/${name}`),
  /** GET /api/me/sign-ins · DELETE /api/me/sign-ins/{id} · DELETE /api/me/sign-ins (every other) */
  signIns: () => request<SignInSession[]>("GET", "/api/me/sign-ins"),
  revokeSignIn: (id: string) => request<SignInSession[]>("DELETE", `/api/me/sign-ins/${id}`),
  revokeOtherSignIns: () => request<SignInSession[]>("DELETE", "/api/me/sign-ins"),
  systemInfo: () => request<SystemInfo>("GET", "/api/admin/system"),
  /** Runs every health check again. */
  checkSystem: () => request<SystemInfo>("POST", "/api/admin/system/check"),
  /** An ended session\'s conversation, kept by the control plane as it passed. */
  transcript: (id: string) => request<SessionTranscript>("GET", `/api/sessions/${id}/transcript`),
  /** GET /api/admin/audit */
  adminAudit: (f: { actor?: string; target?: string; since?: string; before?: string; kind?: string; q?: string; automatic?: string; limit?: number; before_id?: number } = {}) => {
    const p = new URLSearchParams();
    for (const [k, v] of Object.entries(f)) if (v) p.set(k, String(v));
    return request<AuditEvent[]>("GET", `/api/admin/audit${p.size ? `?${p}` : ""}`);
  },
};
