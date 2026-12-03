// Starts the Turborepo S3 cache server in the background and exports TURBO_* env vars.
// Built-ins only: no npm dependencies.
const { spawn } = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const path = require("path");

const input = (name) => (process.env[`INPUT_${name.toUpperCase()}`] || "").trim();
// Runner command data escaping: % CR LF.
const escapeData = (s) => s.replace(/%/g, "%25").replace(/\r/g, "%0D").replace(/\n/g, "%0A");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function tail(file, lines = 20) {
  try {
    return fs.readFileSync(file, "utf8").trimEnd().split("\n").slice(-lines).join("\n");
  } catch {
    return "";
  }
}

async function main() {
  const bucket = input("bucket");
  if (!bucket) throw new Error("input 'bucket' is required");
  const rawPort = input("port") || "41230";
  if (!/^\d{1,5}$/.test(rawPort) || +rawPort < 1 || +rawPort > 65535) throw new Error("input 'port' must be 1-65535");
  const port = String(Number(rawPort)); // drop leading zeros: must match Go's ready line
  const team = input("team");
  if (!/^[A-Za-z0-9_-]{1,100}$/.test(team)) throw new Error("input 'team' must match [A-Za-z0-9_-]{1,100}");
  const token = input("token") || crypto.randomBytes(32).toString("hex");
  console.log(`::add-mask::${escapeData(token)}`);
  if (!/^[\x21-\x7e]{1,512}$/.test(token)) throw new Error("input 'token' must be printable ASCII without spaces or newlines");

  // The runner checks the action out to _actions/<owner>/<repo>/<ref>.
  const ref = process.env.GITHUB_ACTION_REF || path.basename(__dirname);
  const repo =
    process.env.GITHUB_ACTION_REPOSITORY ||
    `${path.basename(path.dirname(path.dirname(__dirname)))}/${path.basename(path.dirname(__dirname))}`;
  const goos = { linux: "linux", darwin: "darwin", win32: "windows" }[process.platform];
  const arch = { x64: "amd64", arm64: "arm64" }[process.arch];
  if (!goos || !arch) throw new Error(`unsupported runner ${process.platform}/${process.arch}`);
  const name = `turbo-cache-server-${goos}-${arch}${goos === "windows" ? ".exe" : ""}`;
  const url = `https://github.com/${repo}/releases/download/${ref}/${name}`;

  console.log(`Downloading ${url}`);
  const res = await fetch(url);
  if (!res.ok) throw new Error(`download failed: ${res.status} ${url}`);
  const dir = process.env.RUNNER_TEMP || require("os").tmpdir();
  const bin = path.join(dir, name);
  fs.rmSync(bin, { force: true }); // replace, not overwrite: macOS kills rewritten signed binaries
  fs.writeFileSync(bin, Buffer.from(await res.arrayBuffer()), { mode: 0o755 });

  const logFile = path.join(dir, "turbo-cache-server.log");
  const log = fs.openSync(logFile, "w"); // truncate: the ready line must come from this child
  const child = spawn(bin, [], {
    detached: true,
    stdio: ["ignore", log, log],
    env: {
      ...process.env,
      CACHE_BUCKET: bucket,
      CACHE_PREFIX: input("prefix"),
      TURBO_TOKEN: token,
      LISTEN_ADDR: `127.0.0.1:${port}`,
    },
  });
  fs.closeSync(log);
  let exited = null;
  child.on("error", (err) => (exited = `failed to start: ${err.message}`));
  child.on("exit", (code, signal) => (exited = `exited (code ${code}, signal ${signal})`));
  child.unref();

  const api = `http://127.0.0.1:${port}`;
  const fail = (msg) => new Error(`${msg}\n${tail(logFile)}`);
  const deadline = Date.now() + 30000;
  // Wait for our child to report a successful bind before sending the token anywhere.
  const ready = `listening on 127.0.0.1:${port},`;
  while (!tail(logFile, 1000).includes(ready)) {
    if (exited) throw fail(`server ${exited}`);
    if (Date.now() >= deadline) throw fail("server not ready after 30s");
    await sleep(200);
  }
  const status = await fetch(`${api}/v8/artifacts/status`, {
    headers: { Authorization: `Bearer ${token}` },
    signal: AbortSignal.timeout(Math.max(1, deadline - Date.now())),
  })
    .then(async (r) => `${r.status} ${await r.text()}`.trim())
    .catch((err) => err.message);
  if (exited) throw fail(`server ${exited}`);
  if (status !== '200 {"status":"enabled"}') throw fail(`status check failed: ${status}`);

  fs.appendFileSync(
    process.env.GITHUB_ENV,
    `TURBO_API=${api}\nTURBO_TOKEN=${token}\nTURBO_TEAM=${team}\n`,
  );
  console.log(`Turborepo cache server ready at ${api}`);
}

main().catch((err) => {
  console.log(`::error::${escapeData(err.message)}`);
  process.exit(1);
});
