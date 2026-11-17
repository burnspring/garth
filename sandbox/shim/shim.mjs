// The session shim: the one process in a sandbox pod the control plane talks to.
//
// It listens on :7681 for a WebSocket from the control plane, which holds the
// only connection and relays browsers through it. The first message must be
// "init"; the first init binds the pod to a session token, and any later
// connection must present the same token (a reconnect after a page reload or
// a control-plane restart) and is replayed the history so far. It then clones
// the project onto the session branch (or restores a saved snapshot of it),
// starts Pi in RPC mode against the model gateway, and relays:
//   {"type":"pi","cmd":…}   lines to Pi's stdin; Pi's stdout back as {"type":"pi","event":…}
//   {"type":"git",…}        status, diff and commit-and-push, on the session branch only
//   {"type":"fs",…}         the Files tab: list, read, upload, write inside the repo
//   {"type":"term",…}       terminals: open, input, close
//   {"type":"control",…}    the control plane's own asks (snapshot now)
// Toft is not here: the control plane answers for it, and the person's key
// never enters the pod.

import { spawn } from "node:child_process";
import { createInterface } from "node:readline";
import { existsSync, writeFileSync, readdirSync, rmSync } from "node:fs";
import { StringDecoder } from "node:string_decoder";
import { WebSocketServer } from "ws";
import {
  listeningPorts, paths, buildEnv, writeCa, writeGitConfig, makeGit, prepareRepo, snapshot, fsOp, errText, writePolicy, modelsConfig, acceptInit, tryCanary, watchGit, unpushedCount, linkHome,
} from "./lib.mjs";

const PORT = 7681;
// The control plane's public key, from the template: with it set, only an
// init that key signed binds this pod.
const INIT_KEY = process.env.GARTH_INIT_KEY || "";
if (!INIT_KEY) console.error("garth shim: GARTH_INIT_KEY is not set; the first connection to this port binds the sandbox");
const P = paths(process.env.GARTH_WORKSPACE || "/workspace");
const HISTORY_MAX = 5000;
const SNAPSHOT_EVERY = 3 * 60_000;
const MAX_TERMS = 4;
const SKILLS_ROOT = "/opt/toft/.claude/skills";
const GARTH_DIR = "/opt/garth";
const PTY_HELPER = new URL("./term_pty.py", import.meta.url).pathname;
const IMAGE_SKILLS = existsSync(SKILLS_ROOT)
  ? readdirSync(SKILLS_ROOT).map((d) => `${SKILLS_ROOT}/${d}`).filter((d) => existsSync(`${d}/SKILL.md`))
  : [];
// Replies to one request, or output too bulky to replay: a reconnecting
// client asks again rather than reading them back.
const EPHEMERAL = new Set(["fs_result", "term_out", "term_exit", "git_result", "control_result"]);

let session = null; // the init message that bound this pod
let env = null; // the environment Pi, the terminals and our own git run with
let git = null;
let pi = null; // the Pi child process
let ready = null; // promise for setup
let setUp = false;
let client = null; // the current WebSocket
const history = []; // replayed to a reconnecting client
const terms = new Map(); // id -> child

function send(obj, keep = !EPHEMERAL.has(obj.type)) {
  const line = JSON.stringify(obj);
  if (keep) {
    history.push(line);
    if (history.length > HISTORY_MAX) history.splice(0, history.length - HISTORY_MAX);
  }
  if (client && client.readyState === 1) client.send(line);
}
// Timed, so the page can say how long each start-up step took.
// A start-up step (project, restore, agent) names its row on the page.
const status = (text, step) => send({ type: "status", text, at: new Date().toISOString(), ...(step ? { step } : {}) });

async function setup(init) {
  const ca = writeCa(init, P);
  env = buildEnv(init, P, ca);
  writeGitConfig(init, P);
  linkHome(P);
  git = makeGit(P, env);
  const restored = await prepareRepo(init, P, env, status);
  if (restored) {
    last = restored.last;
    send({ type: "wip", at: restored.at, ok: true });
  }
  writeFileSync(`${P.AGENT_DIR}/models.json`, JSON.stringify(modelsConfig(init), null, 2));
  // Pi's global agent dir is outside the repo, so the person's own
  // instructions apply to them alone and are never committed.
  const agents = `${P.AGENT_DIR}/AGENTS.md`;
  if (init.personal_instructions) writeFileSync(agents, init.personal_instructions);
  else rmSync(agents, { force: true });
  status("Starting the agent…", "agent");
  startPi(init);
  setUp = true;
  setInterval(() => requestSnapshot(), SNAPSHOT_EVERY);
  // A commit or push from a terminal shows on the page as one from the
  // agent does: the status goes out whenever git's state moves.
  watchGit(P.REPO, () => gitStatus().catch(() => {}));
  status(`Ready on branch ${init.branch}.`);
}

function startPi(init) {
  const resume = existsSync(P.SESSIONS) && readdirSync(P.SESSIONS).length > 0;
  const args = ["--mode", "rpc", "--provider", init.provider || "amazon-bedrock", "--model", init.model, "--session-dir", P.SESSIONS, "--approve"];
  if (resume) args.push("--continue");
  // Skills baked into the image (toft-cli, toft-sdk), alongside the project's
  // own .pi/skills, when the session is given Toft.
  if (init.toft?.url) for (const dir of IMAGE_SKILLS) args.push("--skill", dir);
  // Garth's standing instructions and Toft prompt templates, from the image,
  // with the org policy's baseline (init.policy) after them.
  const policy = writePolicy(init, P, GARTH_DIR);
  args.push(...policy.args);
  for (const s of policy.shadowed) {
    status(`Org policy: this project's skill “${s}” has the same name as an org skill. The org's is the one the agent uses; rename the project's.`);
  }
  pi = spawn("pi", args, { cwd: P.REPO, stdio: ["pipe", "pipe", "pipe"], env });
  createInterface({ input: pi.stdout }).on("line", (line) => {
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      return;
    }
    send({ type: "pi", event });
    // A finished turn is the natural checkpoint: the most a lost node costs.
    if (event?.type === "agent_end" || event?.type === "agent_settled") requestSnapshot();
  });
  createInterface({ input: pi.stderr }).on("line", (line) => console.error("[pi]", line));
  pi.on("exit", (code) => {
    send({ type: "status", text: `Agent exited (${code}); it restarts on your next message.` });
    pi = null;
  });
}

// ---- Snapshots ----
//
// One at a time, and a request while one runs waits for the next rather than
// starting its own: two pushes of the same refs would race.
let last = {};
let chain = Promise.resolve();
let queued = null;

function requestSnapshot() {
  if (queued) return queued;
  queued = chain.then(() => {
    queued = null;
    return takeSnapshot();
  });
  chain = queued.catch(() => {});
  return queued;
}

async function takeSnapshot() {
  let r;
  try {
    r = await snapshot(session, P, env, last);
  } catch (e) {
    r = { ok: false, at: new Date().toISOString(), error: `Not backed up: ${errText(e)}` };
  }
  if (r.unchanged) return r; // the last report still stands
  if (r.ok) last = r.last;
  const report = { type: "wip", at: r.at, ok: r.ok };
  if (r.error) report.error = r.error;
  if (r.file) report.file = r.file;
  send(report);
  return r;
}

async function onControl(msg) {
  if (msg.op !== "snapshot") return send({ type: "control_result", op: msg.op, error: `unknown op ${msg.op}` });
  const r = await requestSnapshot();
  if (r.ok) send({ type: "control_result", op: "snapshot", ok: true, at: r.at || new Date().toISOString() });
  else send({ type: "control_result", op: "snapshot", error: r.error });
}

// The pod is going away (pause, node drain): save what is unsaved, then go.
let stopping = false;
process.on("SIGTERM", async () => {
  if (stopping) return;
  stopping = true;
  try {
    if (setUp) await requestSnapshot();
  } finally {
    for (const t of terms.values()) t.kill("SIGKILL");
    pi?.kill();
    process.exit(0);
  }
});

// ---- Git ----

async function gitStatus() {
  // No optional locks: status mustn't rewrite the index, which the watcher would see.
  const st = await git(["--no-optional-locks", "status", "--porcelain=v1", "-b"]);
  const ahead = await unpushedCount(git, session.branch, session.base).catch(() => 0);
  send({ type: "git_result", op: "status", status: st, unpushed: ahead });
}

async function onGit(msg) {
  try {
    if (msg.op === "status") {
      await gitStatus();
    } else if (msg.op === "diff") {
      let diff = await git(["diff", "HEAD"]);
      const untracked = await git(["ls-files", "--others", "--exclude-standard"]);
      if (diff.length > 300_000) diff = diff.slice(0, 300_000) + "\n… (diff truncated)";
      send({ type: "git_result", op: "diff", diff, untracked });
    } else if (msg.op === "commit_push") {
      await git(["add", "-A"]);
      const staged = await git(["diff", "--cached", "--name-only"]);
      let committed = false;
      if (staged) {
        await git(["commit", "-q", "-m", (msg.message || "Session changes").slice(0, 2000)]);
        committed = true;
      }
      const out = await git(["push", "-q", "origin", `HEAD:refs/heads/${session.branch}`], { withStderr: true });
      send({ type: "git_result", op: "commit_push", committed, files: staged, output: out });
    }
  } catch (e) {
    send({ type: "git_result", op: msg.op, error: errText(e) });
  }
}

// ---- Files ----

async function onFs(msg) {
  if (msg.op === "ports") return send({ type: "fs_result", id: msg.id, ok: true, ports: listeningPorts() });
  try {
    send({ type: "fs_result", id: msg.id, ok: true, ...(await fsOp(P.REPO, git, msg)) });
  } catch (e) {
    send({ type: "fs_result", id: msg.id, ok: false, error: e.message || String(e) });
  }
}

// ---- Terminals ----
//
// `script` gives bash a pseudo-terminal without a native module; the pty's
// size is set from inside with stty, since nothing outside can reach it.

const dim = (v, lo, hi, dflt) => (Number.isInteger(v) && v >= lo && v <= hi ? v : dflt);

function onTerm(msg) {
  const id = String(msg.id ?? "");
  const t = terms.get(id);
  if (msg.op === "input") return t?.stdin.write(String(msg.data ?? ""));
  if (msg.op === "resize") return t?.stdio[3]?.write(`${dim(msg.rows, 4, 500, 24)} ${dim(msg.cols, 10, 1000, 80)}\n`);
  if (msg.op === "close") return t?.kill("SIGHUP");
  if (msg.op !== "open") return;
  if (!id || t) return send({ type: "term_exit", id, code: -1, error: "That terminal is already open." });
  if (terms.size >= MAX_TERMS) return send({ type: "term_exit", id, code: -1, error: `At most ${MAX_TERMS} terminals.` });
  const cols = dim(msg.cols, 10, 1000, 80);
  const rows = dim(msg.rows, 4, 500, 24);
  // A real pty (term_pty.py): full-screen programs work and resizes reach them.
  const child = spawn("python3", [PTY_HELPER, String(rows), String(cols)], {
    cwd: P.REPO,
    env: { ...env, TERM: "xterm-256color" },
    stdio: ["pipe", "pipe", "pipe", "pipe"],
  });
  terms.set(id, child);
  for (const stream of [child.stdout, child.stderr]) {
    // Chunks split UTF-8 sequences; the decoder carries the partial bytes over.
    const dec = new StringDecoder("utf8");
    stream.on("data", (d) => {
      const data = dec.write(d);
      if (data) send({ type: "term_out", id, data });
    });
  }
  child.stdin.on("error", () => {});
  child.stdio[3].on("error", () => {}); // a resize after the helper died
  child.on("error", (e) => {
    terms.delete(id);
    send({ type: "term_exit", id, code: -1, error: e.message });
  });
  child.on("exit", (code, signal) => {
    if (terms.get(id) !== child) return;
    terms.delete(id);
    send({ type: "term_exit", id, code: code ?? (signal ? -1 : 0) });
  });
}

function onPi(msg) {
  if (!pi) startPi(session);
  pi.stdin.write(JSON.stringify(msg.cmd) + "\n");
}

// 25 MB uploads arrive base64-encoded, a third larger.
const wss = new WebSocketServer({ port: PORT, maxPayload: 40 << 20 });
wss.on("connection", (ws) => {
  let bound = false;
  const timer = setTimeout(() => ws.close(4001, "init expected"), 10_000);
  // A malformed frame (bad UTF-8, a bad opcode) is reported here; ws closes
  // the connection itself, and without a listener the shim would crash.
  ws.on("error", (e) => console.error("garth shim: connection error:", e.message));
  ws.on("message", (data) =>
    onMessage(data).catch((e) => console.error("garth shim: message failed:", errText(e))),
  );
  async function onMessage(data) {
    let msg;
    try {
      msg = JSON.parse(data.toString());
    } catch {
      return;
    }
    if (!msg || typeof msg !== "object" || Array.isArray(msg)) return;
    if (!bound) {
      if (msg.type !== "init") return ws.close(4001, "init expected");
      try {
        msg = acceptInit(msg, INIT_KEY);
      } catch (e) {
        console.error("garth shim: init refused:", e.message);
        return ws.close(4003, "init refused");
      }
      if (session && msg.token !== session.token) return ws.close(4003, "wrong session");
      clearTimeout(timer);
      bound = true;
      if (client && client !== ws) client.close(4000, "replaced by a newer connection");
      client = ws;
      for (const line of history) ws.send(line);
      // The one "Ready" line may have rolled out of the history; a new
      // connection still needs it to know setup is done.
      if (setUp && session) {
        const readyText = `Ready on branch ${session.branch}.`;
        if (!history.some((l) => l.includes(JSON.stringify(readyText)))) ws.send(JSON.stringify({ type: "status", text: readyText }));
      }
      // What the network policy should make impossible, tried from inside:
      // the control plane's System page shows the answer.
      if (msg.isolation_canary) {
        tryCanary(msg.isolation_canary).then((kept) =>
          send({ type: "isolation", ok: kept, detail: kept ? "" : `connected to ${msg.isolation_canary}` }, false),
        );
      }
      if (!session) {
        session = msg;
        ready = setup(msg).catch((e) => {
          send({ type: "error", message: "Setup failed: " + errText(e) });
          session = null;
        });
      }
      return;
    }
    await ready;
    if (!session || !setUp) return;
    // Awaited, so a throw in any of them reaches onMessage's catch.
    if (msg.type === "pi") onPi(msg);
    else if (msg.type === "git") await onGit(msg);
    else if (msg.type === "fs") await onFs(msg);
    else if (msg.type === "term") onTerm(msg);
    else if (msg.type === "control") await onControl(msg);
  }
  ws.on("close", () => {
    clearTimeout(timer);
    if (client !== ws) return;
    client = null;
    // Nobody is left to read them, and a new connection cannot name them.
    for (const t of terms.values()) t.kill("SIGHUP");
  });
});
console.error(`garth shim listening on :${PORT}`);
