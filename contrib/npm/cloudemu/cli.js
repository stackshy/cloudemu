#!/usr/bin/env node
"use strict";

const { spawn } = require("node:child_process");
const { binary } = require("./index.js");

let path;
try {
  path = binary();
} catch (err) {
  console.error(err.message);
  process.exit(1);
}

const child = spawn(path, process.argv.slice(2), { stdio: "inherit" });

// A signal can be sent to this process alone, as `docker stop` does, so pass it
// on. Windows has no signals: there Ctrl-C reaches cloudemu by itself, and
// child.kill would end it before it has saved its state.
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) {
  process.on(signal, () => {
    if (process.platform !== "win32") child.kill(signal);
  });
}

child.on("error", (err) => {
  console.error(`cloudemu: ${err.message}`);
  process.exit(1);
});
child.on("exit", (code, signal) => {
  if (signal) {
    process.removeAllListeners(signal);
    process.kill(process.pid, signal);
  } else {
    process.exit(code);
  }
});
