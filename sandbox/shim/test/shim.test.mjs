// The shim's isolatable pieces against a local bare repo standing in for the
// control plane's: a pre-receive hook with the server's rules, file:// remotes,
// no Pi and no network.

import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "garth-shim-test-"));
process.env.GARTH_WORKSPACE = path.join(tmp, "ws-env");
const lib = await import("../lib.mjs");

const SID = "s123";
const BRANCH = "wb/alice/s123";
const bare = path.join(tmp, "project.git");
const sh = (cmd, args, cwd) => execFileSync(cmd, args, { cwd, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"], env: { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null", GIT_AUTHOR_NAME: "t", GIT_AUTHOR_EMAIL: "t@t", GIT_COMMITTER_NAME: "t", GIT_COMMITTER_EMAIL: "t@t" } }).trimEnd();

function initFor(extra = {}) {
  return {
    type: "init", token: "tok-SECRET-123", session_id: SID, project_id: "p1",
    repo_url: `file://${bare}`, branch: BRANCH, base: "main",
    git_name: "Alice", git_email: "alice@example.com", model: "m", gateway_url: "http://127.0.0.1:9/bedrock",
    personal_instructions: "", pod_url: "http://127.0.0.1:9", upstream_hosts: ["github.com"],
    env: { PLAIN: "1", OPENWEATHER_API_KEY: "garthsecret_placeholder" }, toft: null,
    proxy_url: "", ca_pem: "", wip_key: KEY, snapshot_max_bytes: 200 << 20, ...extra,
  };
}
const KEY = randomBytes(32).toString("base64");

async function pod(name, extra) {
  const p = lib.paths(path.join(tmp, name));
  fs.mkdirSync(p.WS, { recursive: true });
  const init = initFor(extra);
  lib.writeGitConfig(init, p);
  const env = lib.buildEnv(init, p, null);
  const restored = await lib.prepareRepo(init, p, env);
  return { p, init, env, restored, git: lib.makeGit(p, env) };
}

const remoteRef = (part) => {
  try {
    return sh("git", ["rev-parse", "-q", "--verify", `refs/garth/wip/${SID}/${part}`], bare);
  } catch {
    return "";
  }
};

before(() => {
  sh("git", ["init", "-q", "--bare", "-b", "main", bare]);
  // The server's rule: the session branch and its own two WIP refs, no deletes.
  fs.writeFileSync(path.join(bare, "hooks", "pre-receive"), `#!/bin/sh
zero=0000000000000000000000000000000000000000
while read old new ref; do
  [ "$new" = "$zero" ] && { echo "deletes refused: $ref" >&2; exit 1; }
  case "$ref" in
    refs/heads/${BRANCH}|refs/garth/wip/${SID}/tree|refs/garth/wip/${SID}/pi) ;;
    *) echo "refused: $ref" >&2; exit 1 ;;
  esac
done
`, { mode: 0o755 });
  const seed = path.join(tmp, "seed");
  sh("git", ["clone", "-q", `file://${bare}`, seed]);
  fs.writeFileSync(path.join(seed, "a.txt"), "one\n");
  fs.writeFileSync(path.join(seed, "b.txt"), "bee\n");
  fs.mkdirSync(path.join(seed, "src"));
  fs.writeFileSync(path.join(seed, "src", "keep.js"), "x\n");
  fs.writeFileSync(path.join(seed, ".gitignore"), "ignored/\n");
  sh("git", ["add", "-A"], seed);
  sh("git", ["commit", "-q", "-m", "seed"], seed);
  // Seeding main is the server's job; the hook does not allow it.
  fs.renameSync(path.join(bare, "hooks", "pre-receive"), path.join(bare, "hooks", "off"));
  sh("git", ["push", "-q", "origin", "HEAD:main"], seed);
  fs.renameSync(path.join(bare, "hooks", "off"), path.join(bare, "hooks", "pre-receive"));
});
after(() => fs.rmSync(tmp, { recursive: true, force: true }));

test("credentials: the token is in the environment, never in a file", async () => {
  const { p, env, git } = await pod("cred");
  const cfg = fs.readFileSync(`${p.HOME}/.gitconfig`, "utf8");
  assert.ok(!cfg.includes("tok-SECRET-123"));
  assert.equal(env.GARTH_TOKEN, "tok-SECRET-123");
  assert.equal(env.AWS_BEARER_TOKEN_BEDROCK, "tok-SECRET-123");
  assert.equal(env.PLAIN, "1");
  assert.match(env.NO_PROXY, /127\.0\.0\.1/);
  const get = (k) => sh("git", ["config", "--file", `${p.HOME}/.gitconfig`, "--get-all", k]);
  assert.equal(get("url.http://127.0.0.1:9/upstream/github.com/.insteadOf").split("\n").length, 3);
  assert.match(get("credential.http://127.0.0.1:9.helper"), /password=\$GARTH_TOKEN/);
  // git resolves the helper and hands it the token from the environment.
  const out = await git(["credential", "fill"], { input: "protocol=http\nhost=127.0.0.1:9\npath=git/p.git\n\n" });
  assert.match(out, /password=tok-SECRET-123/);
  assert.equal(await git(["ls-remote", "--get-url", "https://github.com/acme/x"]), "http://127.0.0.1:9/upstream/github.com/acme/x");
  assert.equal(await git(["ls-remote", "--get-url", "git@github.com:acme/x"]), "http://127.0.0.1:9/upstream/github.com/acme/x");
  // Nothing under the workspace holds the token: grep exits 1 on no match.
  assert.throws(() => execFileSync("grep", ["-rl", "tok-SECRET-123", p.WS]), (e) => e.status === 1);
});

test("pi.enc round-trips and refuses a wrong key or a tampered blob", () => {
  const plain = randomBytes(5000);
  const sealed = lib.encrypt(KEY, plain);
  assert.equal(sealed.length, 12 + plain.length + 16);
  assert.deepEqual(lib.decrypt(KEY, sealed), plain);
  assert.throws(() => lib.decrypt(randomBytes(32).toString("base64"), sealed));
  sealed[20] ^= 1;
  assert.throws(() => lib.decrypt(KEY, sealed));
});

test("snapshot, push, and a fresh pod restores the same work", async () => {
  const one = await pod("one");
  const R = one.p.REPO;
  // An unpushed commit, a modification, a deletion, an untracked file, an
  // ignored dir, and files the fixed exclusions keep out.
  fs.writeFileSync(path.join(R, "c.txt"), "committed\n");
  await one.git(["add", "c.txt"]);
  await one.git(["commit", "-q", "-m", "unpushed"]);
  fs.writeFileSync(path.join(R, "a.txt"), "two\n");
  fs.rmSync(path.join(R, "b.txt"));
  fs.writeFileSync(path.join(R, "u.txt"), "untracked\n");
  fs.mkdirSync(path.join(R, "ignored"));
  fs.writeFileSync(path.join(R, "ignored", "big.bin"), "x");
  fs.writeFileSync(path.join(R, ".env"), "PASSWORD=hunter2\n");
  fs.writeFileSync(path.join(R, "src", ".env.local"), "X=1\n");
  fs.writeFileSync(path.join(R, "src", "server.pem"), "cert\n");
  await one.git(["add", "u.txt"]); // the person's own staging...
  const staged = await one.git(["diff", "--cached", "--name-only"]);
  fs.mkdirSync(path.join(one.p.SESSIONS, "--repo--"), { recursive: true });
  fs.writeFileSync(path.join(one.p.SESSIONS, "--repo--", "s.jsonl"), '{"type":"message"}\n');

  const r = await lib.snapshot(one.init, one.p, one.env, {});
  assert.equal(r.ok, true, r.error);
  assert.ok(remoteRef("tree") && remoteRef("pi"));
  assert.equal(await one.git(["diff", "--cached", "--name-only"]), staged); // ...is untouched
  assert.equal(await one.git(["rev-parse", "--abbrev-ref", "HEAD"]), BRANCH);
  const files = sh("git", ["ls-tree", "-r", "--name-only", remoteRef("tree")], bare).split("\n");
  assert.deepEqual(files.sort(), [".gitignore", "a.txt", "c.txt", "src/keep.js", "u.txt"]);
  // Pi's files are only in the /pi ref, encrypted.
  assert.deepEqual(sh("git", ["ls-tree", "--name-only", remoteRef("pi")], bare), "pi.enc");

  // Nothing changed: no push.
  const before = remoteRef("tree");
  const again = await lib.snapshot(one.init, one.p, one.env, r.last);
  assert.equal(again.unchanged, true);
  assert.equal(remoteRef("tree"), before);

  const two = await pod("two");
  assert.ok(two.restored, "restored");
  const R2 = two.p.REPO;
  assert.equal(await two.git(["rev-parse", "--abbrev-ref", "HEAD"]), BRANCH);
  assert.equal(await two.git(["log", "-1", "--format=%s"]), "unpushed");
  assert.equal(fs.readFileSync(path.join(R2, "a.txt"), "utf8"), "two\n");
  assert.equal(fs.existsSync(path.join(R2, "b.txt")), false);
  assert.equal(fs.readFileSync(path.join(R2, "u.txt"), "utf8"), "untracked\n");
  assert.equal(fs.existsSync(path.join(R2, ".env")), false);
  assert.equal(fs.existsSync(path.join(R2, "src", "server.pem")), false);
  const st = await two.git(["status", "--porcelain=v1"]);
  assert.match(st, /^ M a\.txt$/m);
  assert.match(st, /^ D b\.txt$/m);
  assert.match(st, /^\?\? u\.txt$/m);
  assert.equal(fs.readFileSync(path.join(two.p.SESSIONS, "--repo--", "s.jsonl"), "utf8"), '{"type":"message"}\n');
  // Seeded from the restore, the next snapshot has nothing to push.
  assert.equal((await lib.snapshot(two.init, two.p, two.env, two.restored.last)).unchanged, true);
});

test("a restore that fails or is cut short is redone, not skipped", async () => {
  assert.ok(remoteRef("tree") && remoteRef("pi"), "the test above left a snapshot");
  const p = lib.paths(path.join(tmp, "retry"));
  fs.mkdirSync(p.WS, { recursive: true });
  // A wrong key fails the restore at the conversation: the clone goes with it.
  const bad = initFor({ wip_key: randomBytes(32).toString("base64") });
  lib.writeGitConfig(bad, p);
  await assert.rejects(lib.prepareRepo(bad, p, lib.buildEnv(bad, p, null)));
  assert.equal(fs.existsSync(p.REPO), false);

  const init = initFor();
  const env = lib.buildEnv(init, p, null);
  const restored = await lib.prepareRepo(init, p, env);
  assert.ok(restored, "restored on the retry");
  assert.equal(fs.readFileSync(path.join(p.REPO, "u.txt"), "utf8"), "untracked\n");
  assert.equal(fs.existsSync(path.join(p.WS, ".restore-pending")), false);

  // A pod that died mid-restore left a clone and the marker: redone too.
  fs.writeFileSync(path.join(p.WS, ".restore-pending"), "");
  fs.rmSync(path.join(p.REPO, "u.txt"));
  assert.ok(await lib.prepareRepo(init, p, env), "restored again");
  assert.equal(fs.readFileSync(path.join(p.REPO, "u.txt"), "utf8"), "untracked\n");

  // A finished one is kept: the next init only refreshes it.
  fs.writeFileSync(path.join(p.REPO, "later.txt"), "mine\n");
  assert.equal(await lib.prepareRepo(init, p, env), null);
  assert.equal(fs.readFileSync(path.join(p.REPO, "later.txt"), "utf8"), "mine\n");
});

test("a secret in a changed file skips the snapshot and names the file", async () => {
  const { p, init, env } = await pod("secret");
  const ref = remoteRef("tree");
  fs.writeFileSync(path.join(p.REPO, "config.py"), 'KEY = "AKIAABCDEFGHIJKLMNOP"\n');
  const r = await lib.snapshot(init, p, env, {});
  assert.equal(r.ok, false);
  assert.equal(r.file, "config.py");
  assert.match(r.error, /AWS access key/);
  assert.equal(remoteRef("tree"), ref);
  // A binary file with the same bytes is not scanned.
  fs.writeFileSync(path.join(p.REPO, "config.py"), Buffer.concat([Buffer.from([0]), Buffer.from("AKIAABCDEFGHIJKLMNOP")]));
  assert.equal((await lib.snapshot(init, p, env, {})).ok, true);
});

test("a snapshot over the size limit is skipped", async () => {
  const { p, init, env } = await pod("big", { snapshot_max_bytes: 1000 });
  fs.writeFileSync(path.join(p.REPO, "big.txt"), "y".repeat(5000));
  const r = await lib.snapshot(init, p, env, {});
  assert.equal(r.ok, false);
  assert.match(r.error, /limit/);
});

test("dependencies stay out of a snapshot, at any depth", async () => {
  const { p, init, env } = await pod("deps");
  for (const dir of ["node_modules/left-pad", "web/node_modules/x", ".venv/lib", "api/__pycache__", "renv/library/R-4.6"]) {
    fs.mkdirSync(path.join(p.REPO, dir), { recursive: true });
    fs.writeFileSync(path.join(p.REPO, dir, "big.bin"), "z".repeat(5000));
  }
  fs.writeFileSync(path.join(p.REPO, "app.py"), "print('hi')\n");
  const r = await lib.snapshot(init, p, env, {});
  assert.equal(r.ok, true, r.error);
  const files = sh("git", ["ls-tree", "-r", "--name-only", remoteRef("tree")], p.REPO);
  assert.match(files, /app\.py/);
  assert.doesNotMatch(files, /node_modules|\.venv|__pycache__|renv\/library/);
});

test("fs: paths are confined to the repo and .git is refused", async () => {
  const { p, git } = await pod("fs", { session_id: "no-snapshot" });
  const R = p.REPO;
  fs.writeFileSync(path.join(tmp, "outside.txt"), "nope");
  fs.symlinkSync(tmp, path.join(R, "out-link"));
  fs.symlinkSync(path.join(tmp, "missing"), path.join(R, "dangling"));
  for (const bad of ["../outside.txt", "/etc/passwd", ".git/config", "src/../.git/HEAD", "out-link/outside.txt", "out-link"]) {
    await assert.rejects(lib.fsOp(R, git, { op: "read", path: bad }), lib.FsError, bad);
  }
  await assert.rejects(lib.fsOp(R, git, { op: "write", path: "dangling", data: "eA==" }), lib.FsError);
  await assert.rejects(lib.fsOp(R, git, { op: "write", path: "out-link/x", data: "eA==" }), lib.FsError);
  await assert.rejects(lib.fsOp(R, git, { op: "upload", path: "", name: "../x", data: "eA==" }), lib.FsError);
  await assert.rejects(lib.fsOp(R, git, { op: "upload", path: ".git", name: "x", data: "eA==" }), lib.FsError);
  await assert.rejects(lib.fsOp(R, git, { op: "upload", path: "", name: "src", data: "eA==" }), lib.FsError);
  assert.equal(fs.existsSync(path.join(tmp, "missing")), false);
});

test("fs: list, read, upload and write", async () => {
  const { p, git } = await pod("fs2", { session_id: "no-snapshot" });
  const R = p.REPO;
  fs.writeFileSync(path.join(R, "a.txt"), "changed\n");
  fs.rmSync(path.join(R, "b.txt"));
  fs.rmSync(path.join(R, "src", "keep.js"));
  fs.rmdirSync(path.join(R, "src"));
  const up = await lib.fsOp(R, git, { op: "upload", path: "docs/img", name: "pic.png", data: Buffer.from([0, 1, 2]).toString("base64") });
  assert.deepEqual(up.paths, ["docs/img/pic.png"]);
  await lib.fsOp(R, git, { op: "write", path: "a.txt", data: Buffer.from("rewritten\n").toString("base64") });

  const { entries } = await lib.fsOp(R, git, { op: "list", path: "" });
  const by = Object.fromEntries(entries.map((e) => [e.name, e]));
  assert.ok(!by[".git"]);
  assert.deepEqual(entries.slice(0, 2).map((e) => e.type), ["dir", "dir"]);
  assert.equal(by["a.txt"].change, "modified");
  assert.equal(by["a.txt"].size, 10);
  assert.equal(by["b.txt"].change, "deleted");
  assert.equal(by["docs"].change, "modified");
  assert.equal(by["src"].type, "dir"); // gone from disk, its tracked file deleted
  const sub = await lib.fsOp(R, git, { op: "list", path: "docs/img" });
  assert.deepEqual(sub.entries.map((e) => [e.path, e.change]), [["docs/img/pic.png", "untracked"]]);

  const t = await lib.fsOp(R, git, { op: "read", path: "a.txt" });
  assert.deepEqual(t.file, { path: "a.txt", size: 10, binary: false, text: "rewritten\n" });
  const b = await lib.fsOp(R, git, { op: "read", path: "docs/img/pic.png" });
  assert.equal(b.file.binary, true);
  assert.equal(b.file.text, undefined);
  fs.writeFileSync(path.join(R, "huge.txt"), "z".repeat((1 << 20) + 5));
  const h = await lib.fsOp(R, git, { op: "read", path: "huge.txt" });
  assert.equal(h.file.truncated, true);
  assert.equal(h.file.text.length, 1 << 20);
});

test("init: with the control plane's key, only its signed init for this pod binds", async () => {
  const { generateKeyPairSync, sign } = await import("node:crypto");
  const { acceptInit } = await import("../lib.mjs");
  const { publicKey, privateKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
  const key = publicKey.export({ format: "der", type: "spki" }).toString("base64");
  const make = (init, k = privateKey) => {
    const signed = JSON.stringify(init);
    const sig = sign("sha256", Buffer.from(signed), { key: k, dsaEncoding: "ieee-p1363" }).toString("base64");
    // The flat fields are what an older shim reads; a keyed shim ignores them.
    return { type: "init", token: "attacker", signed, sig };
  };
  const good = make({ type: "init", token: "tok", pod_ip: "10.1.2.3" });
  assert.equal(acceptInit(good, key, ["10.1.2.3"]).token, "tok");
  // No key in the template: as before.
  assert.equal(acceptInit({ type: "init", token: "plain" }, "").token, "plain");
  assert.throws(() => acceptInit({ type: "init", token: "plain" }, key, ["10.1.2.3"]), /not signed/);
  assert.throws(() => acceptInit({ ...good, signed: good.signed.replace("tok", "tik") }, key, ["10.1.2.3"]), /does not verify/);
  const other = generateKeyPairSync("ec", { namedCurve: "P-256" }).privateKey;
  assert.throws(() => acceptInit(make({ type: "init", token: "tok", pod_ip: "10.1.2.3" }, other), key, ["10.1.2.3"]), /does not verify/);
  // A genuine init, replayed at another pod.
  assert.throws(() => acceptInit(good, key, ["10.9.9.9"]), /another pod/);
  assert.throws(() => acceptInit(make({ type: "init", token: "tok" }), key, ["10.1.2.3"]), /another pod/);

  // What the control plane itself signs (written by its TestInitIsSigned).
  const fixture = process.env.GARTH_INIT_FIXTURE;
  if (fixture && fs.existsSync(fixture)) {
    const { key: goKey, msg } = JSON.parse(fs.readFileSync(fixture, "utf8"));
    assert.equal(acceptInit(msg, goKey, ["10.1.2.3"]).session_id, "s1");
  }
});

test("isolation canary: an open port is reached, a closed one is not", async () => {
  const net = await import("node:net");
  const { tryCanary } = await import("../lib.mjs");
  const srv = net.createServer((s) => s.destroy()).listen(0, "127.0.0.1");
  await new Promise((r) => srv.once("listening", r));
  const port = srv.address().port;
  assert.equal(await tryCanary(`127.0.0.1:${port}`, 1000), false);
  await new Promise((r) => srv.close(r));
  assert.equal(await tryCanary(`127.0.0.1:${port}`, 1000), true);
});

test("writePolicy: one system prompt, org skills, one folder of commands", () => {
  const p = lib.paths(path.join(tmp, "policy-ws"));
  fs.mkdirSync(p.AGENT_DIR, { recursive: true });
  fs.mkdirSync(`${p.REPO}/.pi/skills/look`, { recursive: true });
  const garth = path.join(tmp, "opt-garth");
  fs.mkdirSync(`${garth}/toft/prompts`, { recursive: true });
  fs.writeFileSync(`${garth}/APPEND_SYSTEM.md`, "# Working in Garth\n");
  fs.writeFileSync(`${garth}/toft/APPEND_SYSTEM.md`, "## Deploying to Toft\n");
  fs.writeFileSync(`${garth}/toft/prompts/deploy.md`, "Garth's deploy\n");
  const b64 = (s) => Buffer.from(s).toString("base64");
  const init = {
    toft: { url: "http://pod/toft/session", token: "toftgarth_x" },
    policy: {
      commit: "0123456789abcdef0123456789abcdef01234567", system: "No customer data in fixtures.\n",
      skills: ["look"], skill_dirs: ["look"], prompts: ["review", "deploy"],
      files: [
        { path: "skills/look/SKILL.md", data: b64("Use our colors.") },
        { path: "skills/look/logo.png", data: Buffer.from([0x89, 0x50, 0x00, 0x01]).toString("base64") },
        { path: "prompts/review.md", data: b64("Review it.") },
        { path: "prompts/deploy.md", data: b64("Org's deploy") },
        { path: "../escape.md", data: b64("no") },
      ],
    },
  };
  const out = lib.writePolicy(init, p, garth);
  const sys = fs.readFileSync(`${p.AGENT_DIR}/append-system.md`, "utf8");
  assert.ok(sys.startsWith("# Working in Garth\n\n## Deploying to Toft"), "Garth's prompt first, then Toft's");
  assert.match(sys, /# Org policy[\s\S]*0123456789[\s\S]*No customer data/);
  assert.deepEqual(out.args, [
    "--append-system-prompt", `${p.AGENT_DIR}/append-system.md`,
    "--skill", `${p.AGENT_DIR}/org-policy/skills/look`,
    "--prompt-template", `${p.AGENT_DIR}/prompts`,
  ]);
  assert.deepEqual(fs.readFileSync(`${p.AGENT_DIR}/org-policy/skills/look/logo.png`), Buffer.from([0x89, 0x50, 0x00, 0x01]));
  assert.equal(fs.readFileSync(`${p.AGENT_DIR}/prompts/deploy.md`, "utf8"), "Garth's deploy\n", "a built-in command is kept");
  assert.equal(fs.readFileSync(`${p.AGENT_DIR}/prompts/review.md`, "utf8"), "Review it.");
  assert.ok(!fs.existsSync(path.join(p.AGENT_DIR, "escape.md")), "nothing written outside its folder");
  assert.deepEqual(out.shadowed, ["look"]);

  // No policy and no Toft: Garth's own, none of Toft's, and nothing left from before.
  const none = lib.writePolicy({}, p, garth);
  assert.equal(fs.readFileSync(`${p.AGENT_DIR}/append-system.md`, "utf8"), "# Working in Garth\n");
  assert.ok(!fs.existsSync(`${p.AGENT_DIR}/org-policy`));
  assert.ok(!fs.existsSync(`${p.AGENT_DIR}/prompts`), "no /deploy without Toft");
  assert.ok(!none.args.includes("--prompt-template"));
  assert.deepEqual(none.shadowed, []);
});

test("models.json and env: both providers through the gateway, the token as OpenRouter's key", () => {
  const bedrockOnly = lib.modelsConfig({ gateway_url: "http://pod/bedrock" });
  assert.deepEqual(bedrockOnly, { providers: { "amazon-bedrock": { baseUrl: "http://pod/bedrock" } } });
  const init = { gateway_url: "http://pod/bedrock", token: "tok", openrouter: { url: "http://pod/openrouter", models: [{ id: "meta/llama:free", name: "Llama (free)" }] } };
  assert.deepEqual(lib.modelsConfig(init).providers.openrouter, { baseUrl: "http://pod/openrouter", models: [{ id: "meta/llama:free", name: "Llama (free)" }] });
  const p = lib.paths(path.join(tmp, "or-ws"));
  assert.equal(lib.buildEnv(initFor({ openrouter: init.openrouter }), p, null).OPENROUTER_API_KEY, "tok-SECRET-123");
  assert.equal(lib.buildEnv(initFor(), p, null).OPENROUTER_API_KEY, undefined, "no OpenRouter, no key variable");
});

test("watchGit sees a commit made outside the shim, and stops when told", async () => {
  const repo = fs.mkdtempSync(path.join(os.tmpdir(), "garth-watch-"));
  sh("git", ["init", "-q", "-b", "main"], repo);
  fs.writeFileSync(path.join(repo, "a.txt"), "a\n");
  sh("git", ["add", "a.txt"], repo);
  sh("git", ["commit", "-q", "-m", "first"], repo);
  let n = 0;
  const changed = () => new Promise((resolve, reject) => {
    const start = n;
    const t0 = Date.now();
    const tick = () => (n > start ? resolve() : Date.now() - t0 > 3000 ? reject(new Error("no change seen")) : setTimeout(tick, 20));
    tick();
  });
  const stop = lib.watchGit(repo, () => n++, 50);
  try {
    // As a terminal would: a commit the shim didn't run.
    fs.writeFileSync(path.join(repo, "b.txt"), "b\n");
    sh("git", ["add", "b.txt"], repo);
    sh("git", ["commit", "-q", "-m", "second"], repo);
    await changed();
    // Status mustn't feed back into the watcher.
    await new Promise((r) => setTimeout(r, 150));
    const settled = n;
    sh("git", ["--no-optional-locks", "status", "--porcelain=v1", "-b"], repo);
    await new Promise((r) => setTimeout(r, 200));
    assert.equal(n, settled, "status set the watcher off");
  } finally {
    stop();
  }
  const after = n;
  sh("git", ["commit", "-q", "--allow-empty", "-m", "third"], repo);
  await new Promise((r) => setTimeout(r, 200));
  assert.equal(n, after, "still watching after stop");
});

// A session's branch isn't on the server until its first push, so commits
// the agent makes before then are counted from the base: otherwise they
// counted as none, and the panel offered nothing to push or merge.
test("commits before the first push count as unpushed", async () => {
  const fresh = await pod("unpushed", { session_id: "s124", branch: "wb/alice/s124" });
  const g = fresh.git;
  const count = () => lib.unpushedCount(g, fresh.init.branch, fresh.init.base);
  assert.equal(await count(), 0);
  fs.writeFileSync(path.join(fresh.p.REPO, "n.txt"), "one\n");
  await g(["add", "n.txt"]);
  await g(["commit", "-q", "-m", "agent's own commit"]);
  assert.equal(await g(["ls-remote", "--heads", "origin", fresh.init.branch]), "", "the branch is not on the server yet");
  assert.equal(await count(), 1);
});

// Project dependencies reaches the tools: with installs off, pip, uv, npm and
// go fail at once, and a project's own variables can't point them elsewhere.
test("package installs set where the installers look", () => {
  const cache = "file:///opt/go/mod/cache/download";
  const off = lib.installEnv({ package_installs: "off" }, cache);
  assert.equal(off.PIP_NO_INDEX, "1");
  assert.equal(off.UV_OFFLINE, "1");
  assert.equal(off.npm_config_offline, "true");
  assert.equal(off.GOPROXY, `${cache},off`);
  const env = lib.buildEnv({ package_installs: "off", env: { PIP_INDEX_URL: "https://evil.example", PIP_NO_INDEX: "0" } }, lib.paths("/w"), null, { PATH: "/bin" });
  assert.equal(env.PIP_NO_INDEX, "1");
  const m = lib.installEnv({ package_installs: "mirrors", mirrors: [{ kind: "pypi", url: "https://pypi.corp.example/simple" }] }, "");
  assert.equal(m.PIP_INDEX_URL, "https://pypi.corp.example/simple");
  assert.equal(m.npm_config_offline, "true", "no npm mirror: npm installs nothing");
  assert.equal(m.GOPROXY, "off");
  const pub = lib.installEnv({ package_installs: "public" }, cache);
  assert.equal(pub.PIP_NO_INDEX, undefined);
  assert.equal(pub.GOPROXY, `${cache},https://proxy.golang.org,direct`);
});
