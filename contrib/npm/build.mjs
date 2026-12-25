#!/usr/bin/env node
// Builds the npm packages from the archives of a cloudemu release.
//
//   node build.mjs 2.16.0 dist
//
// There is one package per platform with the binary in it, and the `cloudemu`
// package that depends on all of them. npm installs only the one that fits. The
// binaries come from the GitHub release and are checked against checksums.txt.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const releases = "https://github.com/stackshy/cloudemu/releases/download";
const here = import.meta.dirname;

// Release archive -> npm's names for the platform. The Linux binaries are
// static, so they need no separate musl package.
const platforms = [
  { archive: "linux_amd64.tar.gz", os: "linux", cpu: "x64" },
  { archive: "linux_arm64.tar.gz", os: "linux", cpu: "arm64" },
  { archive: "darwin_amd64.tar.gz", os: "darwin", cpu: "x64" },
  { archive: "darwin_arm64.tar.gz", os: "darwin", cpu: "arm64" },
  { archive: "windows_amd64.zip", os: "win32", cpu: "x64" },
  { archive: "windows_arm64.zip", os: "win32", cpu: "arm64" },
];

function fail(message) {
  console.error(message);
  process.exit(1);
}

async function download(url) {
  const response = await fetch(url);
  if (!response.ok) fail(`${url}: ${response.status}`);
  return Buffer.from(await response.arrayBuffer());
}

function unpack(archive, file) {
  const [command, args] = archive.endsWith(".zip") ? ["unzip", ["-p", archive, file]] : ["tar", ["-xzOf", archive, file]];
  return execFileSync(command, args, { maxBuffer: 2 ** 30 });
}

const [versionArg, out] = process.argv.slice(2);
if (!versionArg || !out) fail("usage: build.mjs <version> <output directory>");
const version = versionArg.replace(/^v/, "");
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/.test(version)) fail(`"${versionArg}" is not a release version such as 2.16.0`);

const common = {
  version,
  license: "MIT",
  homepage: "https://cloudemu.info",
  bugs: "https://github.com/stackshy/cloudemu/issues",
  repository: { type: "git", url: "git+https://github.com/stackshy/cloudemu.git", directory: "contrib/npm" },
};
const writeJSON = (path, value) => writeFileSync(path, JSON.stringify(value, null, 2) + "\n");

const url = `${releases}/v${version}`;
const checksums = new Map(
  (await download(`${url}/checksums.txt`))
    .toString()
    .trim()
    .split("\n")
    .map((line) => line.split(/\s+/).reverse()),
);

const work = mkdtempSync(join(tmpdir(), "cloudemu-npm-"));
const optionalDependencies = {};
let license;
for (const { archive, os, cpu } of platforms) {
  const name = `cloudemu_${version}_${archive}`;
  const data = await download(`${url}/${name}`);
  if (createHash("sha256").update(data).digest("hex") !== checksums.get(name)) {
    fail(`checksum of ${name} does not match the release`);
  }
  const path = join(work, name);
  writeFileSync(path, data);

  const pkg = `@cloudemu/${os}-${cpu}`;
  const dir = join(out, `${os}-${cpu}`);
  const binary = os === "win32" ? "cloudemu.exe" : "cloudemu";
  mkdirSync(join(dir, "bin"), { recursive: true });
  writeFileSync(join(dir, "bin", binary), unpack(path, binary));
  chmodSync(join(dir, "bin", binary), 0o755);
  license = unpack(path, "LICENSE");
  writeFileSync(join(dir, "LICENSE"), license);
  writeFileSync(join(dir, "README.md"), `The cloudemu binary for ${os} ${cpu}. Install [cloudemu](https://www.npmjs.com/package/cloudemu) instead.\n`);
  writeJSON(join(dir, "package.json"), {
    name: pkg,
    description: `The cloudemu binary for ${os} ${cpu}`,
    ...common,
    os: [os],
    cpu: [cpu],
    files: ["bin"],
    preferUnplugged: true, // Yarn has to unpack it, a binary can't run from a zip
  });
  optionalDependencies[pkg] = version;
}
rmSync(work, { recursive: true });

const main = join(out, "cloudemu");
cpSync(join(here, "cloudemu"), main, { recursive: true });
cpSync(join(here, "README.md"), join(main, "README.md"));
writeFileSync(join(main, "LICENSE"), license);
writeJSON(join(main, "package.json"), {
  name: "cloudemu",
  description: "Local emulator for AWS, Azure, GCP and Kubernetes",
  keywords: ["aws", "azure", "gcp", "kubernetes", "emulator", "mock", "testing", "localstack", "s3", "dynamodb"],
  ...common,
  bin: { cloudemu: "bin/cloudemu.js" },
  main: "index.js",
  types: "index.d.ts",
  files: ["bin", "index.js", "index.d.ts"],
  engines: { node: ">=18" },
  optionalDependencies,
});
