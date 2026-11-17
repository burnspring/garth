// The terminal helper on its own: a pty, pipes in and out, as the shim runs it.

import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const HELPER = new URL("../term_pty.py", import.meta.url).pathname;

test("term_pty: a large paste reaches the shell without deadlocking", { timeout: 20_000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "garth-pty-test-"));
  try {
    const child = spawn("python3", ["-B", HELPER, "24", "80"], {
      cwd: dir,
      env: { PATH: process.env.PATH, HOME: dir, TERM: "xterm-256color" },
      stdio: ["pipe", "pipe", "pipe", "pipe"],
    });
    child.stdout.resume(); // the shim always drains it
    child.stderr.resume();
    // Pasted at the prompt: bash echoes as it reads, so a helper that blocks
    // writing the paste never reads the echo, and bash stops reading.
    const line = "echo " + "x".repeat(94) + " >> pasted.txt\n";
    const lines = 400; // about 45 KB, past the pty's buffers
    child.stdin.write(line.repeat(lines) + "exit\n");
    const hung = setTimeout(() => child.kill("SIGKILL"), 15_000); // deadlocked
    const code = await new Promise((resolve) => child.on("exit", resolve));
    clearTimeout(hung);
    assert.equal(code, 0);
    assert.equal(fs.readFileSync(path.join(dir, "pasted.txt"), "utf8"), ("x".repeat(94) + "\n").repeat(lines));
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
