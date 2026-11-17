// The parts of the session shim that need neither Pi nor a WebSocket: the
// pod's credential plumbing, the work-in-progress snapshot and its restore,
// and the Files tab's view of the repo. shim.mjs wires them to the control
// plane; the tests drive them directly against a local bare repo.

import { spawn } from "node:child_process";
import { createCipheriv, createDecipheriv, createHash, createPublicKey, randomBytes, verify } from "node:crypto";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";

export function paths(ws) {
  return {
    WS: ws,
    REPO: `${ws}/repo`,
    AGENT_DIR: `${ws}/.pi-agent`,
    SESSIONS: `${ws}/.pi-sessions`,
    HOME: `${ws}/home`,
    WB: `${ws}/.wb`,
  };
}

export const errText = (e) => String(e?.stderr || e?.message || e).trim();

// spawn, collected: execFile cannot take stdin, and the snapshot feeds blobs
// and tarballs through it.
export function exec(cmd, args, { cwd, env, input, buffer = false, withStderr = false, maxBuffer = 64 << 20 } = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, args, { cwd, env, stdio: ["pipe", "pipe", "pipe"] });
    const out = [];
    const err = [];
    let size = 0;
    let over = false;
    child.stdout.on("data", (d) => {
      size += d.length;
      if (size > maxBuffer) {
        over = true;
        child.kill();
      } else out.push(d);
    });
    child.stderr.on("data", (d) => err.push(d));
    child.on("error", reject);
    child.on("close", (code, signal) => {
      const stdout = Buffer.concat(out);
      const stderr = Buffer.concat(err).toString();
      if (over) return reject(Object.assign(new Error(`${cmd}: output over ${maxBuffer} bytes`), { tooLarge: true }));
      if (code !== 0) {
        const e = new Error(`${cmd} ${args[0] ?? ""} failed (${code ?? signal}): ${stderr.trim()}`);
        return reject(Object.assign(e, { stderr: stderr.trim() || e.message, code }));
      }
      if (buffer) return resolve(stdout);
      resolve(stdout.toString() + (withStderr ? stderr : ""));
    });
    child.stdin.on("error", () => {}); // EPIPE when the child exits before reading it all
    child.stdin.end(input ?? undefined);
  });
}

// ---- Who may bind this pod ----
//
// The shim's port is all that stands between a sandbox and whoever reaches
// it, and the cluster's network policy is the only thing deciding who does.
// With the control plane's public key in the template (GARTH_INIT_KEY), the
// shim takes its session only from an init that key signed, and only one
// made for this pod — so a neighbour that gets to the port, or replays its
// own init here, binds nothing.

// ownAddresses are this pod's addresses.
export function ownAddresses() {
  return Object.values(os.networkInterfaces()).flat().filter(Boolean).map((a) => a.address);
}

// acceptInit returns the init to act on, or throws. keyB64 is GARTH_INIT_KEY
// (base64 DER, SubjectPublicKeyInfo); without one, the message is taken as
// it came, as before.
export function acceptInit(msg, keyB64, addrs = ownAddresses()) {
  if (!keyB64) return msg;
  if (typeof msg.signed !== "string" || typeof msg.sig !== "string") throw new Error("init is not signed");
  const key = createPublicKey({ key: Buffer.from(keyB64, "base64"), format: "der", type: "spki" });
  const ok = verify("sha256", Buffer.from(msg.signed), { key, dsaEncoding: "ieee-p1363" }, Buffer.from(msg.sig, "base64"));
  if (!ok) throw new Error("init signature does not verify");
  const init = JSON.parse(msg.signed);
  if (init.type !== "init") throw new Error("not an init");
  if (!init.pod_ip || !addrs.includes(init.pod_ip)) throw new Error("init is for another pod");
  return init;
}

// tryCanary resolves true when the address can't be reached — what the
// network policy promises — and false when a connection opens.
export function tryCanary(addr, timeout = 3000) {
  return new Promise((resolve) => {
    const i = String(addr).lastIndexOf(":");
    const host = addr.slice(0, i).replace(/^\[|\]$/g, "");
    const port = Number(addr.slice(i + 1));
    if (i < 0 || !host || !port) return resolve(true);
    const sock = net.connect({ host, port });
    const done = (kept) => {
      sock.destroy();
      resolve(kept);
    };
    sock.setTimeout(timeout, () => done(true));
    sock.on("connect", () => done(false));
    sock.on("error", () => done(true));
  });
}

// ---- Credentials ----
//
// The session token is the pod's only secret, and it lives in memory and in
// child environments, never on disk: the workspace volume is snapshotted to
// object storage on pause, and anything a teammate's .pi/ extension can read
// from a file it can read later from that snapshot too.

const podBase = (init) => String(init.pod_url || "").replace(/\/+$/, "");

export function writeCa(init, p) {
  if (!init.ca_pem) return null;
  fs.mkdirSync(p.WB, { recursive: true });
  // The listener intercepts TLS for hosts that carry a project secret, so its
  // CA must be trusted alongside the public ones, not instead of them.
  const system = ["/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt"].find((f) => fs.existsSync(f));
  const pem = init.ca_pem.endsWith("\n") ? init.ca_pem : init.ca_pem + "\n";
  const bundle = `${p.WB}/ca-bundle.pem`;
  const ca = `${p.WB}/ca.pem`;
  fs.writeFileSync(bundle, (system ? fs.readFileSync(system, "utf8").replace(/\n?$/, "\n") : "") + pem);
  fs.writeFileSync(ca, pem); // Node adds NODE_EXTRA_CA_CERTS to its own roots
  return { bundle, ca };
}

export function buildEnv(init, p, ca = null, base = process.env) {
  const pod = podBase(init);
  const noProxy = [pod ? new URL(pod).hostname : "", "localhost", "127.0.0.1"].filter(Boolean).join(",");
  const proxy = init.proxy_url
    ? { HTTPS_PROXY: init.proxy_url, HTTP_PROXY: init.proxy_url, https_proxy: init.proxy_url, http_proxy: init.proxy_url }
    : {};
  const certs = ca
    ? { SSL_CERT_FILE: ca.bundle, REQUESTS_CA_BUNDLE: ca.bundle, CURL_CA_BUNDLE: ca.bundle, GIT_SSL_CAINFO: ca.bundle, NODE_EXTRA_CA_CERTS: ca.ca, PIP_CERT: ca.bundle }
    : {};
  const toft = init.toft?.url ? { TOFT_URL: init.toft.url, TOFT_TOKEN: init.toft.token } : {};
  const project = {};
  for (const [k, v] of Object.entries(init.env || {})) {
    if (/^[A-Za-z_][A-Za-z0-9_]*$/.test(k)) project[k] = String(v);
  }
  return {
    // The project's variables first, so none of them can redirect the token,
    // the proxy or git's config.
    ...project,
    PATH: base.PATH || "/usr/local/bin:/usr/bin:/bin",
    // Where the image keeps uv's Pythons, so uv uses them rather than fetch its own.
    ...(base.UV_PYTHON_INSTALL_DIR ? { UV_PYTHON_INSTALL_DIR: base.UV_PYTHON_INSTALL_DIR } : {}),
    ...(base.UV_PYTHON_PREFERENCE ? { UV_PYTHON_PREFERENCE: base.UV_PYTHON_PREFERENCE } : {}),
    HOME: p.HOME,
    LANG: "C.UTF-8",
    GARTH_TOKEN: init.token,
    GIT_CONFIG_GLOBAL: `${p.HOME}/.gitconfig`,
    // Only the gateway accepts the token as a Bedrock key. No AWS
    // credentials, no instance metadata.
    AWS_BEARER_TOKEN_BEDROCK: init.token,
    // The same token is the OpenRouter "key": only the gateway takes it.
    ...(init.openrouter ? { OPENROUTER_API_KEY: init.token } : {}),
    AWS_REGION: "us-east-1",
    AWS_BEDROCK_FORCE_HTTP1: "1",
    AWS_EC2_METADATA_DISABLED: "true",
    PI_CODING_AGENT_DIR: p.AGENT_DIR,
    PI_TELEMETRY: "0",
    PI_SKIP_VERSION_CHECK: "1",
    PI_OFFLINE: "1",
    ...proxy,
    NO_PROXY: noProxy,
    no_proxy: noProxy,
    ...certs,
    ...installEnv(init),
    ...toft,
  };
}

// The image's Go module cache, served as a proxy: what it holds is gettable
// whatever Project dependencies says.
const GO_CACHE = "/opt/go/mod/cache/download";

// installEnv points pip, uv, npm and go where Project dependencies
// (Admin → Sandbox) says: nowhere, the administrator's mirrors, or the public
// registries. The egress proxy enforces it; this makes a refused install fail
// at once and say why, instead of retrying against a proxy that refuses it.
// After the project's variables, so a project can't point them elsewhere.
export function installEnv(init, goCache = fs.existsSync(GO_CACHE) ? `file://${GO_CACHE}` : "") {
  const mode = init.package_installs || "public"; // a control plane from before the setting
  const local = goCache ? `${goCache},` : "";
  if (mode === "off") {
    return { PIP_NO_INDEX: "1", UV_OFFLINE: "1", npm_config_offline: "true", GOPROXY: `${local}off`, GOSUMDB: "off" };
  }
  if (mode === "mirrors") {
    const m = {};
    for (const x of init.mirrors || []) m[String(x.kind).toLowerCase()] = x.url;
    const pypi = m.pypi || m.python || m.pip;
    const npm = m.npm || m.node;
    const go = m.go || m.golang;
    return {
      ...(pypi ? { PIP_INDEX_URL: pypi, UV_INDEX_URL: pypi } : { PIP_NO_INDEX: "1", UV_OFFLINE: "1" }),
      ...(npm ? { npm_config_registry: npm } : { npm_config_offline: "true" }),
      GOPROXY: `${local}${go || "off"}`,
      GOSUMDB: "off",
    };
  }
  return { GOPROXY: `${local}https://proxy.golang.org,direct` };
}

// linkHome points the session's home at what the image keeps for it:
// DuckDB's extensions, so INSTALL and LOAD don't download.
export function linkHome(p) {
  const duck = "/opt/duckdb/.duckdb";
  if (fs.existsSync(duck) && !fs.existsSync(`${p.HOME}/.duckdb`)) fs.symlinkSync(duck, `${p.HOME}/.duckdb`);
}

const cfgValue = (s) => '"' + String(s).replace(/[\x00-\x1f]/g, " ").replace(/\\/g, "\\\\").replace(/"/g, '\\"') + '"';
const cfgSection = (name, sub) => `[${name} ${cfgValue(sub)}]`;
const HOST = /^[A-Za-z0-9.-]+(:[0-9]+)?$/;

// The global gitconfig is the whole of git's credential story, and its text
// holds no secret: the helper reads $GARTH_TOKEN when git asks.
export function gitConfigText(init) {
  const pod = podBase(init);
  const lines = [
    "[user]",
    `\tname = ${cfgValue(init.git_name || "Garth")}`,
    `\temail = ${cfgValue(init.git_email || "garth@localhost")}`,
  ];
  if (pod) {
    lines.push(
      cfgSection("credential", pod),
      `\thelper = ${cfgValue('!f() { echo username=session; echo "password=$GARTH_TOKEN"; }; f')}`,
      // The listener is reached directly; the egress proxy is for the rest.
      cfgSection("http", pod),
      `\tproxy = ""`,
    );
    // Every way git can name a host, so a submodule or dependency written as
    // ssh still goes through the listener, which adds the person's token.
    for (const h of init.upstream_hosts || []) {
      if (!HOST.test(h)) continue;
      lines.push(
        cfgSection("url", `${pod}/upstream/${h}/`),
        `\tinsteadOf = ${cfgValue(`https://${h}/`)}`,
        `\tinsteadOf = ${cfgValue(`git@${h}:`)}`,
        `\tinsteadOf = ${cfgValue(`ssh://git@${h}/`)}`,
      );
    }
  }
  return lines.join("\n") + "\n";
}

export function writeGitConfig(init, p) {
  fs.mkdirSync(p.HOME, { recursive: true });
  fs.writeFileSync(`${p.HOME}/.gitconfig`, gitConfigText(init));
}

export function makeGit(p, env) {
  const genv = { ...env, GIT_TERMINAL_PROMPT: "0" };
  return async (args, opts = {}) => {
    const out = await exec("git", args, { cwd: opts.cwd || p.REPO, ...opts, env: { ...genv, ...opts.env } });
    return opts.buffer || opts.raw ? out : out.trimEnd();
  };
}

// ---- Work in progress ----
//
// Unpushed work lives only on the pod's disk, so after each turn it goes to
// two hidden refs on the control plane: the working tree (as a commit whose
// parent is HEAD, so unpushed commits ride along) and, separately and
// encrypted, Pi's conversation.

export const wipRef = (init, part) => `refs/garth/wip/${init.session_id}/${part}`;

// Whatever .gitignore says: these are where credentials are kept, and git
// keeps a pushed object until gc, so leaving them out is the only fix.
// Secrets stay out of the saved work, and so do dependencies, which a
// session installs again from the lock files (and which would fill the
// snapshot's size limit).
const EXCLUDE = [
  ".env*", "*.pem", "*.key", "id_*", ".npmrc",
  "node_modules/**", ".venv/**", "venv/**", "__pycache__/**", "renv/library/**", ".Rproj.user/**",
].map((g) => `:(exclude,glob)**/${g}`);

const SECRETS = [
  [/AKIA[0-9A-Z]{16}/, "an AWS access key"],
  [/-----BEGIN [A-Z ]*PRIVATE KEY-----/, "a private key"],
  [/gh[pousr]_[A-Za-z0-9]{36,}/, "a GitHub token"],
  [/xox[baprs]-[A-Za-z0-9-]{10,}/, "a Slack token"],
  [/sk-[A-Za-z0-9]{20,}/, "an API key"],
  [/sk-ant-[A-Za-z0-9_-]{20,}/, "an Anthropic API key"],
];

export const isBinary = (buf) => buf.subarray(0, 8000).includes(0);

export function findSecret(buf) {
  if (isBinary(buf)) return null;
  const text = buf.toString("latin1"); // the patterns are ASCII; no decoding cost
  for (const [re, what] of SECRETS) if (re.test(text)) return what;
  return null;
}

const SNAP_AUTHOR = {
  GIT_AUTHOR_NAME: "Garth",
  GIT_AUTHOR_EMAIL: "garth@localhost",
  GIT_COMMITTER_NAME: "Garth",
  GIT_COMMITTER_EMAIL: "garth@localhost",
};

// The conversation is encrypted with a key only the control plane keeps, so
// the ref is useless to anyone who fetches it, and a forged one fails to
// authenticate instead of planting instructions the agent believes it gave.
export function encrypt(keyB64, plain) {
  const key = Buffer.from(keyB64, "base64");
  const iv = randomBytes(12);
  const c = createCipheriv("aes-256-gcm", key, iv);
  const body = Buffer.concat([c.update(plain), c.final()]);
  return Buffer.concat([iv, body, c.getAuthTag()]);
}

export function decrypt(keyB64, sealed) {
  const key = Buffer.from(keyB64, "base64");
  if (sealed.length < 28) throw new Error("pi.enc is too short");
  const d = createDecipheriv("aes-256-gcm", key, sealed.subarray(0, 12));
  d.setAuthTag(sealed.subarray(sealed.length - 16));
  return Buffer.concat([d.update(sealed.subarray(12, sealed.length - 16)), d.final()]);
}

// Names, sizes and mtimes: enough to tell whether Pi wrote anything, without
// tarring the session dir every three minutes to find out.
export function fingerprint(dir) {
  const h = createHash("sha256");
  let files = 0;
  const walk = (d, rel) => {
    let ents;
    try {
      ents = fs.readdirSync(d, { withFileTypes: true });
    } catch {
      return;
    }
    for (const e of ents.sort((a, b) => (a.name < b.name ? -1 : 1))) {
      const full = path.join(d, e.name);
      const r = rel ? `${rel}/${e.name}` : e.name;
      if (e.isDirectory()) walk(full, r);
      else {
        const st = fs.lstatSync(full);
        h.update(`${r}\0${st.size}\0${st.mtimeMs}\0`);
        files++;
      }
    }
  };
  walk(dir, "");
  return files ? h.digest("hex") : "";
}

// cat-file --batch output: "<sha> <type> <size>\n<content>\n", repeated.
function parseBatch(buf) {
  const out = [];
  let pos = 0;
  while (pos < buf.length) {
    const nl = buf.indexOf(10, pos);
    if (nl < 0) break;
    const [sha, type, size] = buf.subarray(pos, nl).toString().split(" ");
    pos = nl + 1;
    if (type === "missing" || size === undefined) continue;
    const n = Number(size);
    out.push({ sha, content: buf.subarray(pos, pos + n) });
    pos += n + 1;
  }
  return out;
}

// One attempt. `last` is what the previous successful snapshot pushed
// ({tree, head, pi}); the result says unchanged, saved (with the new `last`),
// or why it was skipped.
export async function snapshot(init, p, env, last = {}) {
  const git = makeGit(p, env);
  const head = await git(["rev-parse", "-q", "--verify", "HEAD"]).catch(() => "");

  // A scratch index, so the person's own staging and branch are untouched.
  // Seeded from their index so `add -A` reuses its stat cache instead of
  // rehashing every file; read-tree -m keeps that cache for unchanged paths.
  const idx = path.join(os.tmpdir(), `garth-wip-${process.pid}-${init.session_id}.index`);
  const ienv = { env: { GIT_INDEX_FILE: idx } };
  let tree;
  try {
    fs.rmSync(idx, { force: true });
    if (head) {
      try {
        fs.copyFileSync(`${p.REPO}/.git/index`, idx);
        await git(["read-tree", "-m", head], ienv);
      } catch {
        fs.rmSync(idx, { force: true });
        await git(["read-tree", head], ienv); // mid-merge index, or none yet
      }
    } else await git(["read-tree", "--empty"], ienv);
    await git(["add", "-A", "--", ".", ...EXCLUDE], ienv);
    tree = await git(["write-tree"], ienv);
  } finally {
    fs.rmSync(idx, { force: true });
  }

  const pi = fingerprint(p.SESSIONS);
  const treeChanged = tree !== last.tree || head !== last.head;
  // An empty session dir would overwrite a saved conversation with nothing.
  const piChanged = pi !== "" && pi !== last.pi;
  if (!treeChanged && !piChanged) return { ok: true, unchanged: true };

  const max = Number(init.snapshot_max_bytes) || 200 << 20;
  const at = new Date().toISOString();
  const refspecs = [];
  let bytes = 0;

  if (treeChanged) {
    const from = head || (await git(["mktree"], { input: "" }));
    const raw = await git(["diff-tree", "-r", "-z", "--no-commit-id", "--diff-filter=AMT", from, tree], { raw: true });
    // ":<old mode> <new mode> <old sha> <new sha> <status>\0<path>\0"
    const parts = raw.split("\0");
    const blobs = new Map();
    for (let i = 0; i + 1 < parts.length; i += 2) {
      const [, mode, , sha] = parts[i].slice(1).split(" ");
      if (mode !== "160000") blobs.set(sha, parts[i + 1]); // submodules are not ours to read
    }
    if (blobs.size) {
      const sizes = await git(["cat-file", "--batch-check=%(objectsize)"], { input: [...blobs.keys()].join("\n") + "\n" });
      bytes += sizes.split("\n").reduce((n, s) => n + (Number(s) || 0), 0);
      if (bytes > max) return tooBig(bytes, max);
      // Read back what would be pushed, not the disk, which may have moved on.
      const contents = await git(["cat-file", "--batch"], { input: [...blobs.keys()].join("\n") + "\n", buffer: true, maxBuffer: max + (16 << 20) });
      for (const { sha, content } of parseBatch(contents)) {
        const what = findSecret(content);
        if (what) {
          const file = blobs.get(sha);
          return { ok: false, at, file, error: `Not backed up: ${file} looks like it holds ${what}. Remove it, or add it to .gitignore.` };
        }
      }
    }
    const commit = await git(["commit-tree", tree, ...(head ? ["-p", head] : []), "-m", `Garth snapshot ${at}`], { env: SNAP_AUTHOR });
    refspecs.push(`+${commit}:${wipRef(init, "tree")}`);
  }

  if (piChanged) {
    let tar;
    try {
      tar = await exec("tar", ["-C", p.SESSIONS, "-cf", "-", "."], { buffer: true, maxBuffer: max });
    } catch (e) {
      if (e.tooLarge) return tooBig(max + 1, max);
      throw e;
    }
    bytes += tar.length;
    if (bytes > max) return tooBig(bytes, max);
    const blob = await git(["hash-object", "-w", "--stdin"], { input: encrypt(init.wip_key, tar) });
    const piTree = await git(["mktree"], { input: `100644 blob ${blob}\tpi.enc\n` });
    // No parent: each conversation snapshot replaces the last, and the old
    // ones become garbage instead of history.
    const commit = await git(["commit-tree", piTree, "-m", `Garth conversation ${at}`], { env: SNAP_AUTHOR });
    refspecs.push(`+${commit}:${wipRef(init, "pi")}`);
  }

  await git(["push", "-q", "origin", ...refspecs]);
  return { ok: true, at, last: { tree, head, pi: piChanged ? pi : last.pi } };
}

function tooBig(bytes, max) {
  const mb = (n) => Math.ceil(n / (1 << 20));
  return { ok: false, at: new Date().toISOString(), error: `Not backed up: the snapshot would be over ${mb(bytes)} MB; the limit is ${mb(max)} MB.` };
}

// Clone (or refresh) the project and land on the session branch. A pod with
// no clone whose session has a snapshot restores it, so the person finds
// their work as they left it: unpushed commits on the branch, the rest
// uncommitted, and the conversation where it was. Returns the restored
// snapshot's {at, last}, or null.
//
// A marker stands while a fresh clone and its restore are under way. A clone
// left by a restore that failed or was cut short is removed, never reused:
// reusing it would skip the restore, and the next snapshot would overwrite
// the saved work with a pristine branch.
export async function prepareRepo(init, p, env, status = () => {}) {
  for (const d of [p.AGENT_DIR, p.SESSIONS, p.HOME]) fs.mkdirSync(d, { recursive: true });
  const git = makeGit(p, env);
  const pending = `${p.WS}/.restore-pending`;
  if (fs.existsSync(pending)) fs.rmSync(p.REPO, { recursive: true, force: true });
  let restored = null;
  if (!fs.existsSync(`${p.REPO}/.git`)) {
    fs.writeFileSync(pending, "");
    try {
      status("Cloning the project…", "project");
      await git(["clone", "-q", init.repo_url, p.REPO], { cwd: p.WS });
      if (await git(["ls-remote", "origin", wipRef(init, "tree")])) {
        status("Restoring your saved work…", "restore");
        restored = await restore(init, p, git);
      }
    } catch (e) {
      fs.rmSync(p.REPO, { recursive: true, force: true });
      throw e;
    }
  } else {
    status("Updating the project…", "project");
    // Also scrubs a token an older shim left in the remote URL.
    await git(["remote", "set-url", "origin", init.repo_url]);
    await git(["fetch", "-q", "origin"]);
  }
  if (!restored) {
    const current = await git(["rev-parse", "--abbrev-ref", "HEAD"]).catch(() => "");
    if (current !== init.branch) {
      const remoteHas = await git(["ls-remote", "--heads", "origin", init.branch]);
      await git(["checkout", "-q", "-B", init.branch, `origin/${remoteHas ? init.branch : init.base}`]);
    }
  }
  fs.rmSync(pending, { force: true });
  return restored;
}

async function restore(init, p, git) {
  await git(["fetch", "-q", "origin", wipRef(init, "tree")]);
  const snap = await git(["rev-parse", "FETCH_HEAD"]);
  const parent = await git(["rev-parse", "-q", "--verify", `${snap}^`]).catch(() => "");
  if (!parent) return null; // taken before the project had a commit: nothing to stand on

  await git(["checkout", "-q", "-B", init.branch, parent]);
  await git(["checkout", snap, "--", "."]);
  // checkout adds and overwrites but never removes; the deletions are the
  // files the parent has and the snapshot does not.
  const gone = await git(["diff", "--name-only", "-z", "--diff-filter=D", parent, snap], { raw: true });
  for (const f of gone.split("\0").filter(Boolean)) fs.rmSync(path.join(p.REPO, f), { force: true });
  await git(["reset", "-q"]); // the restored changes show as uncommitted, as they were

  // The conversation comes from the /pi ref only, never from the tree: a
  // path in the tree can be committed by a teammate and merged. A saved
  // conversation that cannot be fetched fails the restore: going on without
  // it, the next snapshot would replace it with an empty one.
  let pi = fingerprint(p.SESSIONS);
  let piCommit = "";
  if (await git(["ls-remote", "origin", wipRef(init, "pi")])) {
    await git(["fetch", "-q", "origin", wipRef(init, "pi")]);
    piCommit = await git(["rev-parse", "FETCH_HEAD"]);
  }
  if (piCommit) {
    const sealed = await git(["cat-file", "blob", `${piCommit}:pi.enc`], { buffer: true, maxBuffer: 1 << 30 });
    const tar = decrypt(init.wip_key, sealed);
    fs.rmSync(p.SESSIONS, { recursive: true, force: true });
    fs.mkdirSync(p.SESSIONS, { recursive: true });
    await exec("tar", ["-C", p.SESSIONS, "-xf", "-"], { input: tar });
    pi = fingerprint(p.SESSIONS);
  }
  const at = await git(["log", "-1", "--format=%cI", snap]);
  const tree = await git(["rev-parse", `${snap}^{tree}`]);
  return { at: new Date(at).toISOString(), last: { tree, head: parent, pi } };
}

// ---- Files ----
//
// The Files tab reads and writes the working tree through these. Paths come
// from a browser, so every one is resolved, symlinks included, and refused
// unless it lands inside the repo and outside .git.

export class FsError extends Error {}

const within = (root, p) => p === root || p.startsWith(root + path.sep);
const hasGitSegment = (rel) => rel.split(path.sep).includes(".git");
const posix = (rel) => rel.split(path.sep).join("/");

export function resolveInRepo(repo, rel) {
  if (typeof rel !== "string" || rel.includes("\0")) throw new FsError("Give a path inside the project.");
  const root = fs.realpathSync(repo);
  const abs = path.resolve(root, rel);
  const r = path.relative(root, abs);
  if (!within(root, abs)) throw new FsError("That path is outside the project.");
  if (hasGitSegment(r)) throw new FsError("The .git directory is not available here.");
  // The deepest part that exists, with every symlink in it followed, must
  // still be inside: a link to /etc is refused, and so is a dangling one,
  // which a write would follow.
  let probe = abs;
  for (;;) {
    let exists = true;
    try {
      fs.lstatSync(probe);
    } catch {
      exists = false;
    }
    if (exists) break;
    probe = path.dirname(probe);
  }
  let real;
  try {
    real = fs.realpathSync(probe);
  } catch {
    throw new FsError("That path is a broken link.");
  }
  if (!within(root, real) || hasGitSegment(path.relative(root, real))) throw new FsError("That path is outside the project.");
  return { abs, rel: posix(r), exists: probe === abs, real: probe === abs ? real : null };
}

// unpushedCount is how many commits HEAD has that the server doesn't. Until
// the session first pushes, its branch isn't on the server at all, so its
// commits are counted from the branch it started on — without that, commits
// the agent made itself before any push counted as none, and the panel had
// nothing to push. With neither ref (an empty project) every commit counts.
export async function unpushedCount(git, branch, base) {
  for (const ref of [`origin/${branch}`, `origin/${base}`]) {
    if (await git(["rev-parse", "-q", "--verify", `${ref}^{commit}`]).then(() => true, () => false)) {
      return Number(await git(["rev-list", "--count", `${ref}..HEAD`])) || 0;
    }
  }
  return Number(await git(["rev-list", "--count", "HEAD"]).catch(() => "0")) || 0;
}

export function parseStatus(raw) {
  const changes = new Map();
  const toks = raw.split("\0");
  for (let i = 0; i < toks.length; i++) {
    const t = toks[i];
    if (t.length < 4) continue;
    const xy = t.slice(0, 2);
    const file = t.slice(3);
    if (xy[0] === "R" || xy[0] === "C") i++; // the next token is the old path
    if (xy === "!!") continue;
    let change = "modified";
    if (xy === "??") change = "untracked";
    else if (xy.includes("D")) change = "deleted";
    else if (xy[0] === "A" || xy[0] === "R" || xy[0] === "C") change = "added";
    changes.set(file, change);
  }
  return changes;
}

const FS_MAX_UPLOAD = 25 << 20;
const FS_MAX_TEXT = 1 << 20;

function decode(data) {
  if (typeof data !== "string") throw new FsError("No data.");
  if (Math.floor((data.length * 3) / 4) > FS_MAX_UPLOAD + 3) throw new FsError("Files are limited to 25 MB.");
  const buf = Buffer.from(data, "base64");
  if (buf.length > FS_MAX_UPLOAD) throw new FsError("Files are limited to 25 MB.");
  return buf;
}

function writeInside(target, buf) {
  if (target.exists && fs.statSync(target.real).isDirectory()) throw new FsError("A folder already has that name.");
  fs.mkdirSync(path.dirname(target.abs), { recursive: true });
  // An existing link was checked to land inside; a new file must not turn
  // out to be a link someone made since.
  const dest = target.real || target.abs;
  const fd = fs.openSync(dest, fs.constants.O_WRONLY | fs.constants.O_CREAT | fs.constants.O_TRUNC | fs.constants.O_NOFOLLOW, 0o644);
  try {
    fs.writeSync(fd, buf);
  } finally {
    fs.closeSync(fd);
  }
}

export async function fsOp(repo, git, msg) {
  if (msg.op === "list") {
    const dir = resolveInRepo(repo, msg.path || "");
    const raw = await git(["status", "--porcelain=v1", "-z", "--untracked-files=all"], { raw: true });
    const changes = parseStatus(raw);
    const prefix = dir.rel ? dir.rel + "/" : "";
    const entries = new Map();
    if (dir.exists) {
      if (!fs.statSync(dir.real).isDirectory()) throw new FsError("That is not a folder.");
      for (const e of fs.readdirSync(dir.real)) {
        if (e === ".git") continue;
        const st = fs.lstatSync(path.join(dir.real, e));
        const type = st.isDirectory() ? "dir" : "file";
        const entry = { name: e, path: prefix + e, type, modified: st.mtime.toISOString() };
        if (type === "file") entry.size = st.size;
        entries.set(e, entry);
      }
    }
    for (const [file, change] of changes) {
      if (!file.startsWith(prefix)) continue;
      const rest = file.slice(prefix.length);
      const slash = rest.indexOf("/");
      const name = slash < 0 ? rest : rest.slice(0, slash);
      if (!name) continue;
      let entry = entries.get(name);
      if (!entry) {
        // Gone from disk but tracked: shown, so a deletion can be seen.
        entry = { name, path: prefix + name, type: slash < 0 ? "file" : "dir" };
        entries.set(name, entry);
      }
      if (slash < 0) entry.change = change;
      else entry.change = "modified";
    }
    if (!dir.exists && !entries.size) throw new FsError("No such folder.");
    const list = [...entries.values()].sort((a, b) =>
      a.type !== b.type ? (a.type === "dir" ? -1 : 1) : a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
    );
    return { entries: list };
  }
  if (msg.op === "read") {
    const f = resolveInRepo(repo, msg.path);
    if (!f.exists) throw new FsError("No such file.");
    const st = fs.statSync(f.real);
    if (st.isDirectory()) throw new FsError("That is a folder.");
    const fd = fs.openSync(f.real, "r");
    const buf = Buffer.alloc(Math.min(st.size, FS_MAX_TEXT));
    try {
      fs.readSync(fd, buf, 0, buf.length, 0);
    } finally {
      fs.closeSync(fd);
    }
    const file = { path: f.rel, size: st.size, binary: isBinary(buf) };
    if (!file.binary) {
      file.text = buf.toString("utf8");
      if (st.size > FS_MAX_TEXT) file.truncated = true;
    }
    return { file };
  }
  if (msg.op === "upload") {
    const name = msg.name;
    if (typeof name !== "string" || !name || name === "." || name === ".." || /[\/\\\0]/.test(name)) throw new FsError("Give a file name.");
    const dir = resolveInRepo(repo, msg.path || "");
    if (dir.exists && !fs.statSync(dir.real).isDirectory()) throw new FsError("That is not a folder.");
    const target = resolveInRepo(repo, path.join(dir.rel, name));
    writeInside(target, decode(msg.data));
    return { paths: [target.rel] };
  }
  if (msg.op === "write") {
    const target = resolveInRepo(repo, msg.path);
    if (!target.rel) throw new FsError("Give a file path.");
    writeInside(target, decode(msg.data));
    return { paths: [target.rel] };
  }
  throw new FsError(`Unknown fs op "${msg.op}".`);
}

// ---- Ports listening in the sandbox, for the preview ----

// listeningPorts reads /proc/net/tcp{,6} for sockets in LISTEN (state 0A)
// and names the process holding each, from /proc/<pid>/fd. The shim's own
// port is left out: it is the control plane's, not a preview.
export function listeningPorts(proc = "/proc", skip = [7681]) {
  const byInode = new Map();
  for (const f of ["net/tcp", "net/tcp6"]) {
    let text = "";
    try { text = fs.readFileSync(`${proc}/${f}`, "utf8"); } catch { continue; }
    for (const line of text.split("\n").slice(1)) {
      const cols = line.trim().split(/\s+/);
      if (cols.length < 10 || cols[3] !== "0A") continue;
      const port = parseInt(cols[1].split(":").pop(), 16);
      if (!port || skip.includes(port)) continue;
      byInode.set(cols[9], port);
    }
  }
  const out = new Map();
  for (const port of byInode.values()) out.set(port, { port, process: "" });
  let pids = [];
  try { pids = fs.readdirSync(proc).filter((d) => /^\d+$/.test(d)); } catch { /* not Linux */ }
  for (const pid of pids) {
    let fds = [];
    try { fds = fs.readdirSync(`${proc}/${pid}/fd`); } catch { continue; }
    for (const fd of fds) {
      let link = "";
      try { link = fs.readlinkSync(`${proc}/${pid}/fd/${fd}`); } catch { continue; }
      const m = /^socket:\[(\d+)\]$/.exec(link);
      if (!m || !byInode.has(m[1])) continue;
      let cmd = "";
      try { cmd = fs.readFileSync(`${proc}/${pid}/cmdline`, "utf8").split("\0").filter(Boolean).join(" "); } catch { /* gone */ }
      out.set(byInode.get(m[1]), { port: byInode.get(m[1]), process: cmd.slice(0, 120) });
    }
  }
  return [...out.values()].sort((a, b) => a.port - b.port);
}

// writePolicy lays out what Pi reads for this session, outside the repo:
// one appended system prompt (Garth's, then the org baseline's SYSTEM.md
// under an "Org policy" heading), the baseline's skills, and one folder of
// slash commands (Garth's, then the org's). One file and one folder, so Pi
// is never given a flag twice. garthDir is the image's /opt/garth.
//
// It returns the Pi arguments to add and the project skills that share an
// org skill's name.
export function writePolicy(init, p, garthDir) {
  const dir = `${p.AGENT_DIR}/org-policy`;
  const prompts = `${p.AGENT_DIR}/prompts`;
  const system = `${p.AGENT_DIR}/append-system.md`;
  for (const d of [dir, prompts]) fs.rmSync(d, { recursive: true, force: true });
  const pol = init.policy || null;
  const args = [];
  const parts = [];
  // Toft's part (its instructions and /deploy and the rest) only when the
  // session is given Toft: an administrator attached an install.
  const toft = init.toft?.url ? [`${garthDir}/toft`] : [];
  for (const d of [garthDir, ...toft]) {
    const f = `${d}/APPEND_SYSTEM.md`;
    if (fs.existsSync(f)) parts.push(fs.readFileSync(f, "utf8").trimEnd());
  }
  if (pol?.system?.trim()) {
    parts.push(`# Org policy\n\nYour organization's administrators set these instructions for every session (policy commit ${String(pol.commit).slice(0, 10)}). Follow them.\n\n${pol.system.trimEnd()}`);
  }
  for (const f of pol?.files || []) {
    const dst = path.resolve(dir, f.path);
    if (!dst.startsWith(dir + path.sep)) continue; // never outside its folder
    fs.mkdirSync(path.dirname(dst), { recursive: true });
    fs.writeFileSync(dst, Buffer.from(f.data || "", "base64"));
  }
  if (parts.length) {
    fs.writeFileSync(system, parts.join("\n\n") + "\n");
    args.push("--append-system-prompt", system);
  } else {
    fs.rmSync(system, { force: true });
  }
  // Pi takes --skill paths before the project's .pi/skills and keeps the
  // first of two skills with one name, so the org's applies.
  for (const d of pol?.skill_dirs || []) args.push("--skill", `${dir}/skills/${d}`);
  const promptDirs = [...toft.map((d) => `${d}/prompts`), `${garthDir}/prompts`, `${dir}/prompts`].filter((d) => fs.existsSync(d));
  if (promptDirs.length) {
    fs.mkdirSync(prompts, { recursive: true });
    for (const d of promptDirs) {
      for (const f of fs.readdirSync(d)) {
        if (f.endsWith(".md") && !fs.existsSync(`${prompts}/${f}`)) fs.copyFileSync(`${d}/${f}`, `${prompts}/${f}`);
      }
    }
    args.push("--prompt-template", prompts);
  }
  const projectSkills = `${p.REPO}/.pi/skills`;
  const shadowed = (pol?.skills || []).filter((s) => fs.existsSync(`${projectSkills}/${s}`));
  return { args, shadowed };
}

// modelsConfig is Pi's models.json: both providers point at the control
// plane's gateway. OpenRouter's models are listed outright, so each one an
// administrator offers is selectable even if Pi's own list lacks it.
export function modelsConfig(init) {
  const providers = { "amazon-bedrock": { baseUrl: init.gateway_url } };
  if (init.openrouter) {
    providers.openrouter = {
      baseUrl: init.openrouter.url,
      models: (init.openrouter.models || []).map((m) => ({ id: m.id, name: m.name })),
    };
  }
  return { providers };
}

// watchGit calls onChange (debounced) whenever the repository's git state
// moves: HEAD, the index, a branch or a remote-tracking ref — a commit,
// add, reset, checkout or push, whoever ran it (the agent, a terminal, the
// page). Lock files and objects are ignored: they come and go mid-command.
// It returns a function that stops watching.
export function watchGit(repo, onChange, wait = 300) {
  const dir = path.join(repo, ".git");
  let timer = null;
  const fire = (_ev, name) => {
    if (name && (String(name).endsWith(".lock") || String(name).startsWith("objects"))) return;
    clearTimeout(timer);
    timer = setTimeout(onChange, wait);
  };
  const watchers = [];
  const add = (p, opts = {}) => {
    try {
      const w = fs.watch(p, opts, fire);
      w.on("error", () => {});
      watchers.push(w);
    } catch {
      // Not there yet (no reflog, no refs): nothing to watch.
    }
  };
  add(dir); // HEAD, index, ORIG_HEAD, packed-refs
  add(path.join(dir, "logs")); // logs/HEAD: every commit, reset, checkout
  add(path.join(dir, "refs"), { recursive: true }); // branches and origin/*
  return () => {
    clearTimeout(timer);
    watchers.forEach((w) => w.close());
  };
}
