// Real-server session-transfer acceptance. Uses the same optional Playwright runner as check_ui.mjs.
import { spawn } from "node:child_process";
import { mkdtemp, readFile, mkdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import assert from "node:assert/strict";

const { chromium } = await import(process.env.MAFIA_PLAYWRIGHT_MODULE || "playwright");
const work = await mkdtemp(path.join(tmpdir(), "mafia-session-ui-"));
const out = process.env.MAFIA_UI_OUTPUT || "dist/session-ui-review";
const urlFile = path.join(work, "url");
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
let fixture, browser, owner, replacement, fixtureError;
let fixtureLog = "";
const errors = [];
const external = [];
let recoveries = 0;

async function view(page) {
  return page.evaluate(async () => {
    const response = await fetch("/api/view", { headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") || "" } });
    if (!response.ok) throw new Error(`view: ${response.status}`);
    return response.json();
  });
}

async function until(check, label, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await check()) return;
    await wait(100);
  }
  throw new Error(`Timeout: ${label}`);
}

try {
  await mkdir(out, { recursive: true });
  fixture = spawn("go", ["test", "./internal/httpapi", "-run", "^TestBrowserHarness$", "-count=1", "-v"], {
    env: { ...process.env, MAFIA_BROWSER_URL_FILE: urlFile },
    stdio: ["ignore", "pipe", "pipe"],
    detached: process.platform !== "win32",
  });
  fixture.stdout.on("data", (data) => (fixtureLog += data));
  fixture.stderr.on("data", (data) => (fixtureLog += data));
  fixture.on("error", (error) => { fixtureError = error; });
  let url;
  await until(async () => {
    try { url = (await readFile(urlFile, "utf8")).trim(); return !!url; }
    catch {
      if (fixtureError) throw fixtureError;
      if (fixture.exitCode !== null || fixture.signalCode !== null) throw new Error(fixtureLog || "Browser fixture exited before startup");
      return false;
    }
  }, "fixture startup", 120000);
  browser = await chromium.launch({
    headless: true,
    ...(process.env.MAFIA_CHROME ? { executablePath: process.env.MAFIA_CHROME } : {}),
    args: ["--no-sandbox", "--autoplay-policy=no-user-gesture-required"],
  });
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  context.on("page", (page) => {
    page.setDefaultTimeout(12000);
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (request) => {
      const target = new URL(request.url());
      if (target.pathname === "/api/session/recover") recoveries++;
      if (/^https?:$/.test(target.protocol) && target.origin !== new URL(url).origin) external.push(target.origin);
    });
  });
  owner = await context.newPage();
  await owner.addInitScript(() => {
    window.sessionTestAudio = [];
    const play = HTMLMediaElement.prototype.play;
    HTMLMediaElement.prototype.play = function (...args) {
      if (!window.sessionTestAudio.includes(this)) window.sessionTestAudio.push(this);
      return play.apply(this, args);
    };
  });
  await owner.goto(url);
  await owner.locator("#lab-start").click();
  await owner.locator("#lab-name").fill("Сохранённый игрок");
  await owner.locator("#lab-name-form button").click();
  await owner.locator("#deal-confirm").click();
  await until(async () => (await view(owner)).lab.players[0].cardConfirmed, "persisted card confirmation");
  const originalToken = await owner.evaluate(() => sessionStorage.getItem("mafia-tab-token"));
  const saved = (await view(owner)).lab;

  // Hold a successful command's JSON after commit. It must not restore data
  // or touch removed controls if ownership is revoked before the UI sees it.
  await owner.evaluate(() => {
    const nativeFetch = window.fetch;
    window.fetch = async (...args) => {
      const response = await nativeFetch(...args);
      if (args[0] === "/api/commands" && JSON.parse(args[1]?.body || "{}").type === "testName") {
        window.fetch = nativeFetch;
        const read = response.json.bind(response);
        response.json = async () => {
          const result = await read();
          await new Promise((resolve) => { window.releaseSessionNameResponse = resolve; });
          return result;
        };
      }
      return response;
    };
  });
  await owner.locator("#lab-name").fill("Ожидающий ответ");
  await owner.locator("#lab-name-form button").click();
  await owner.waitForFunction(() => !!window.releaseSessionNameResponse);

  replacement = await context.newPage();
  await replacement.goto(new URL("/", url).href);
  assert.equal(await replacement.evaluate(() => sessionStorage.getItem("mafia-tab-token")), null, "new tab has lost the owner token");
  await replacement.locator("#session-recovery").waitFor({ state: "visible" });
  replacement.once("dialog", (dialog) => dialog.dismiss());
  await replacement.locator("#recover-control").click();
  assert.equal(recoveries, 0, "cancel does not request transfer");
  assert.equal((await view(owner)).lab.gameId, saved.gameId, "cancel preserves the owner");
  await replacement.setViewportSize({ width: 375, height: 812 });
  assert(await replacement.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "recovery fits a narrow screen");
  await replacement.screenshot({ path: path.join(out, "recovery-mobile.png"), fullPage: true });
  await replacement.setViewportSize({ width: 1440, height: 1000 });

  // Reusing the launch link yields 409 and the same explicit recovery action.
  const launchTab = await context.newPage();
  const conflict = launchTab.waitForResponse((response) => new URL(response.url()).pathname === "/api/session");
  await launchTab.goto(url);
  assert.equal((await conflict).status(), 409);
  await launchTab.locator("#session-recovery").waitFor({ state: "visible" });
  assert.equal(recoveries, 0, "bootstrap conflict never takes over automatically");
  await launchTab.close();

  await owner.bringToFront();
  if ((await view(owner)).lab.execution === "RUNNING") await owner.locator("#lab-pause").click();
  else await owner.locator("#lab-sound-check").click();
  await owner.waitForFunction(() => window.sessionTestAudio.some((audio) => !audio.paused));
  replacement.once("dialog", (dialog) => dialog.accept());
  const transferred = replacement.waitForResponse((response) => new URL(response.url()).pathname === "/api/session/recover");
  await Promise.all([replacement.waitForEvent("domcontentloaded"), replacement.locator("#recover-control").click()]);
  assert.equal((await transferred).status(), 200);
  await replacement.locator("#lab-resume").waitFor({ state: "visible" });
  const recovered = (await view(replacement)).lab;
  assert.equal(recovered.gameId, saved.gameId);
  assert.equal(recovered.execution, "PAUSED", "transfer does not resume the game");
  assert.equal(recovered.players[0].cardConfirmed, true, "saved confirmation survives transfer");
  assert.equal(recovered.players[0].name, "Сохранённый игрок");
  assert.equal(recovered.dealSeat, saved.dealSeat);
  assert.notEqual(await replacement.evaluate(() => sessionStorage.getItem("mafia-tab-token")), originalToken);
  await owner.locator("#session-recovery").waitFor({ state: "visible" });
  assert.equal(await owner.evaluate(() => sessionStorage.getItem("mafia-tab-token")), null, "old tab drops its token");
  assert.equal(await owner.locator("#lab").textContent(), "", "old game DOM is removed");
  assert.equal(await owner.locator("body").getByText("Сохранённый игрок", { exact: true }).count(), 0);
  assert(await owner.locator("#shutdown").isDisabled());
  assert.equal(await owner.locator("[data-tab]:enabled").count(), 0, "old controls are unavailable");
  assert(await owner.evaluate(() => window.sessionTestAudio.every((audio) => audio.paused && !audio.getAttribute("src"))), "revoked tab stops and releases playing audio");
  await owner.evaluate(() => window.releaseSessionNameResponse());

  let oldRequests = 0;
  const countOldRequests = (request) => { if (new URL(request.url()).pathname.startsWith("/api/")) oldRequests++; };
  owner.on("request", countOldRequests);
  await wait(2300); // More than two heartbeat/reconnect intervals.
  owner.off("request", countOldRequests);
  assert.equal(oldRequests, 0, "revoked tab stops heartbeat and reconnect retries");
  assert.equal(recoveries, 1, "revoked tab does not take control back automatically");
  const statuses = await owner.evaluate(async (token) => {
    const statuses = [];
    for (const [endpoint, method, body] of [
      ["view", "GET"], ["events", "GET"],
      ["commands", "POST", { type: "startTestGame", commandId: crypto.randomUUID() }],
      ["heartbeat", "POST", { streamId: 1, screenReady: true }], ["shutdown", "POST"],
    ]) {
      const response = await fetch(`/api/${endpoint}`, {
        method, headers: { "X-Mafia-Tab": token, "Content-Type": "application/json" },
        ...(body ? { body: JSON.stringify(body) } : {}),
      });
      statuses.push(response.status);
      await response.body?.cancel();
    }
    return statuses;
  }, originalToken);
  assert.deepEqual(statuses, [401, 401, 401, 401, 401], "old token is rejected with the browser's new shared cookie");
  assert.equal((await view(replacement)).lab.execution, "PAUSED");
  assert.deepEqual(errors, [], "browser exceptions");
  assert.deepEqual(external, [], "external runtime requests");
  await owner.screenshot({ path: path.join(out, "revoked-owner.png"), fullPage: true });
  console.log("PASS: missing tab token, explicit cancel/confirm, bootstrap conflict, narrow recovery screen, persisted confirmation and pause, revoked DOM/token/controls/audio, no reconnect or takeover loop, old credentials rejected on all protected endpoints");
} finally {
  if (replacement || owner) await (replacement || owner).evaluate(() => fetch("/api/shutdown", {
    method: "POST", headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") || "" },
    signal: AbortSignal.timeout(1500),
  })).catch(() => {});
  if (browser) await browser.close().catch(() => {});
  if (fixture?.pid) {
    try { process.platform === "win32" ? fixture.kill("SIGTERM") : process.kill(-fixture.pid, "SIGTERM"); }
    catch (error) { if (error.code !== "ESRCH") throw error; }
  }
  await rm(work, { recursive: true, force: true });
}
