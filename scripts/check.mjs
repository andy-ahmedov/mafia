// The same complete check is used locally and by GitHub Actions.
import { spawnSync } from "node:child_process";
import { mkdirSync, readdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
process.chdir(root);

function run(executable, args, extraEnv = {}, captureOutput = false) {
  console.log(`\nChecking: ${path.basename(executable)} ${args.join(" ")}`);
  const result = spawnSync(executable, args, {
    cwd: root,
    env: { ...process.env, ...extraEnv },
    stdio: captureOutput ? ["inherit", "pipe", "inherit"] : "inherit",
    encoding: "utf8",
  });
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status || 1);
  if (captureOutput) {
    process.stdout.write(result.stdout);
    return result.stdout.trim();
  }
}

run("go", ["version"]);
run("go", ["mod", "verify"]);
run("go", ["test", "./..."]);
run("go", ["vet", "./..."]);
run("go", ["test", "-race", "./..."]);
mkdirSync("dist/check-tools", { recursive: true });
const windows = { GOOS: "windows", GOARCH: "amd64", CGO_ENABLED: "0" };
run("go", ["build", "-o", "dist/mafia-host.exe", "./cmd/mafia-host"], windows);

// Install outside the app module: this is a pinned developer tool, not a
// runtime dependency. A versioned install ignores this project's go.mod, so
// explicitly reuse its selected toolchain to support the same Go syntax.
// The host executable analyzes both target platforms.
const toolDir = path.resolve("dist/check-tools");
const projectToolchain = run("go", ["env", "GOVERSION"], {}, true);
run("go", ["install", "golang.org/x/vuln/cmd/govulncheck@v1.8.0"], { GOBIN: toolDir, GOTOOLCHAIN: projectToolchain });
const scanner = path.join(toolDir, process.platform === "win32" ? "govulncheck.exe" : "govulncheck");
run(scanner, ["./..."]);
run(scanner, ["./..."], windows);

for (const directory of ["web/ui", "scripts"]) {
  for (const file of readdirSync(directory).sort()) {
    if (/\.(mjs|js)$/.test(file)) run(process.execPath, ["--check", `${directory}/${file}`]);
  }
}
const unitTests = readdirSync("web/ui").filter((file) => file.endsWith(".test.mjs")).sort();
run(process.execPath, ["--test", ...unitTests.map((file) => `web/ui/${file}`)]);
for (const script of ["check_setup_ui.mjs", "check_session_ui.mjs", "check_ui.mjs"]) {
  run(process.execPath, [`scripts/${script}`]);
}
console.log("\nAll checks passed. Windows execution and physical controllers require separate acceptance.");
