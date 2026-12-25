"use strict";

// npm installs only the optional dependency that fits this machine.
function binary() {
  const name = `@cloudemu/${process.platform}-${process.arch}`;
  const file = process.platform === "win32" ? "cloudemu.exe" : "cloudemu";
  try {
    return require.resolve(`${name}/bin/${file}`);
  } catch {
    throw new Error(
      `cloudemu: ${name} is not installed. Either there is no build for this platform, ` +
        "or npm ran with --omit=optional.",
    );
  }
}

module.exports = { binary };
