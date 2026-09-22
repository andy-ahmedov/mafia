// Optional browser acceptance: MAFIA_PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node scripts/check_ui.mjs
import { spawn } from "node:child_process";
import { mkdtemp, readFile, mkdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
import { checkTimerAmendments } from "./check_timer_ui.mjs";
const { chromium } = await import(
  process.env.MAFIA_PLAYWRIGHT_MODULE || "playwright"
);
const work = await mkdtemp(path.join(tmpdir(), "mafia-ui-"));
const urlFile = path.join(work, "url");
let fixture, browser, page, fixtureError;
let fixtureLog = "";
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
let url;
const errors = [];
const network = [];
let successfulHeartbeats = 0;
const out = process.env.MAFIA_UI_OUTPUT || "dist/ui-review";
async function view() {
  return page.evaluate(async () => {
    const r = await fetch("/api/view", {
      headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") },
    });
    return r.json();
  });
}
async function command(type, details = {}) {
  return page.evaluate(
    async ({ type, details }) => {
      const r = await fetch("/api/commands", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token"),
        },
        body: JSON.stringify({
          type,
          commandId: crypto.randomUUID(),
          ...details,
        }),
      });
      if (!r.ok) throw new Error(await r.text());
      return r.json();
    },
    { type, details },
  );
}
async function until(fn, label, timeoutMs = 90000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await fn()) return;
    await wait(100);
  }
  throw new Error(
    `Timeout: ${label}; state=${JSON.stringify((await view()).lab)}; notice=${await page.locator("#notice").innerText()}; audio=${await page.locator("#lab-audio-status").innerText()}`,
  );
}
async function screenshot(name) {
  await page.screenshot({
    path: path.join(out, name + ".png"),
    fullPage: true,
  });
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    `horizontal overflow ${name}`,
  );
}
async function renderedLab(label, stableWindow = false) {
  let lab;
  await until(async () => {
    lab = (await view()).lab;
    const status = await page.locator("#lab-status").textContent();
    const rendered = status.includes(`Матч: ${lab.gameId}\n`) &&
      Number(status.match(/Ревизия: (\d+)/)?.[1]) === lab.revision &&
      status.includes(`Состояние: ${lab.execution}\n`) &&
      status.endsWith(`Окно: ${lab.window?.id || "—"}`);
    // Do not turn a click waiting for the DOM into a command for another
    // context. Short transition windows may finish naturally before cleanup.
    return rendered && (!stableWindow || lab.phase === "GAME_OVER" || !lab.window ||
      (lab.window.status === "active" && lab.window.remainingMs > 1500));
  }, label);
  return lab;
}
async function abortTestGame(label) {
  const lab = await renderedLab(`${label}: current context rendered`, true);
  if (lab.phase === "GAME_OVER") return;
  await page.locator("#lab-abort").click();
  await until(async () => (await view()).lab.phase === "GAME_OVER", label);
}
async function deal(count) {
  for (let i = 1; i <= count; i++) {
    await page
      .locator("#lab-name")
      .fill(
        ["Энди", "Гасым", "Айрат", "Сархан", "Салах"][i - 1] || `Игрок ${i}`,
      );
    await page.locator("#lab-name-form button").click();
    await page.locator("#deal-confirm").waitFor({ state: "visible" });
    if (i === 1) {
      await until(
        async () => !(await page.locator("#deal-reveal").isDisabled()),
        "card autohide",
      );
      assert(await page.locator("#lab-card .card-back").count());
      await page.locator("#deal-reveal").click();
      await until(
        async () => !(await page.locator("#deal-confirm").isDisabled()),
        "card reveal",
      );
      await screenshot(`deal-${count}`);
    }
    await page.locator("#deal-confirm").click();
    await until(async () => {
      const l = (await view()).lab;
      return i === count ? l.phase === "READY" : l.dealSeat === i + 1;
    }, "advance deal");
  }
  for (let i = 1; i <= count; i++) {
    await page.locator("#lab-sim-device").selectOption(String(i));
    await page.locator("#remote-ready").click();
    await until(
      async () => (await view()).lab.players[i - 1].ready,
      "ready accepted",
    );
  }
}
async function checkLateResumePreview() {
  const address = (lab) => ({ gameId: lab.gameId, context: lab.context, windowId: lab.window?.id || 0 });
  const originalPause = (await view()).lab;
  let releaseAudio;
  let audioRequested = false;
  const audioGate = new Promise((resolve) => { releaseAudio = resolve; });
  const delayResume = async (route) => {
    audioRequested = true;
    await audioGate;
    // A failed assertion may cancel the pending media request during cleanup.
    await route.continue().catch(() => {});
  };
  await page.route("**/ui/audio/technical_resume.wav", delayResume);
  try {
    await page.locator("#lab-resume").click();
    await until(async () => audioRequested, "resume preview is loading", 10000);
    // Prepare another pause through real, correctly addressed commands while
    // the first preview is still loading. No game state or audio ACK is faked.
    await command("testResume", address(originalPause));
    await command("testPause", address((await view()).lab));
    const nextPause = (await view()).lab;
    assert.notEqual(nextPause.context, originalPause.context);
    await until(async () => {
      const status = await page.locator("#lab-status").textContent();
      return Number(status.match(/Ревизия: (\d+)/)?.[1]) >= nextPause.revision;
    }, "new pause reaches the browser", 5000);
    const responsePromise = page.waitForResponse((response) =>
      new URL(response.url()).pathname === "/api/commands" &&
      response.request().postDataJSON()?.type === "testResume");
    const errorsBefore = errors.length;
    releaseAudio();
    const response = await responsePromise;
    const request = response.request().postDataJSON();
    for (const [key, value] of Object.entries(address(originalPause)))
      assert.equal(request[key], value, `late resume retains its original ${key}`);
    assert.equal(response.status(), 400, "server rejects the stale resume preview");
    assert.match(await response.text(), /партия или этап изменились/);
    await until(async () => (await page.locator("#notice").innerText()).includes("партия или этап изменились"), "late preview rejection is handled");
    await wait(100);
    // Chromium reports the intentionally rejected request as a resource error.
    // Any other browser error in this interval remains a test failure.
    const expectedErrors = errors.splice(errorsBefore);
    assert(expectedErrors.length <= 1);
    assert(expectedErrors.every((message) => /^Failed to load resource:.*status of 400/.test(message)), JSON.stringify(expectedErrors));
    const after = (await view()).lab;
    assert.equal(after.execution, "PAUSED", "old preview cannot resume the new pause");
    assert.equal(after.context, nextPause.context);
  } finally {
    releaseAudio();
    await page.unroute("**/ui/audio/technical_resume.wav", delayResume);
  }
}
async function checkSSEPause() {
  const config = (await view()).presets["Домашняя, 5"];
  config.start.mafiaIntroduction = false;
  config.start.firstPhase = "day";
  config.day.speechesEnabled = false;
  config.day.discussionEnabled = false;
  config.defense.enabled = false;
  config.voting.candidateSource = "all_alive";
  config.voting.inputMode = "simultaneous";
  config.timers.roleCardAutoHideSec = 5;
  config.timers.voteSimultaneousSec = 12;
  await command("saveConfig", { config });
  await page.locator("#lab-start").click();
  await deal(5);
  await until(async () => {
    const lab = (await view()).lab;
    return lab.phase === "DAY_VOTE" && lab.window?.status === "active";
  }, "SSE regression vote opens after real narration");

  await page.locator("#lab-sim-device").selectOption("1");
  await page.locator('[data-target="2"]').click();
  await until(async () => !(await page.locator("#remote-confirm").isDisabled()), "SSE vote draft");
  await page.locator("#remote-confirm").click();
  await until(async () => (await view()).lab.players[0].decision?.target === 2, "SSE confirmed vote");
  await page.locator("#lab-sim-device").selectOption("2");
  await page.locator("#remote-pass").click();
  await until(async () => (await view()).lab.players[1].decision?.reason === "pass", "SSE confirmed pass");
  await page.locator("#lab-sim-device").selectOption("3");
  await page.locator('[data-target="4"]').click();
  await until(async () => (await view()).lab.players[2].draft === 4, "SSE unconfirmed draft");

  const before = (await view()).lab;
  assert(before.window.remainingMs > 5000, "SSE fault must precede the vote deadline");
  const originalDeadline = Date.now() + before.window.remainingMs;
  const accepted = before.players.slice(0, 2).map((player) => player.decision);
  const heartbeatCount = successfulHeartbeats;
  await page.evaluate(() => window.__mafiaSSEFault.disconnect());
  try {
    await until(async () => (await view()).lab.execution === "PAUSED", "SSE loss pauses with a live HTTP heartbeat", 5000);
    assert(await page.locator("#lab-connection").isVisible(), "lost event stream disables local controls");
    for (const selector of ["#lab-pause", "#lab-abort", "#lab-skip"])
      assert(await page.locator(selector).isDisabled(), `SSE loss disables ${selector}`);
    const paused = (await view()).lab;
    assert.equal(paused.phase, "DAY_VOTE");
    assert.deepEqual(paused.players.slice(0, 2).map((player) => player.decision), accepted);
    await screenshot("sse-disconnected-paused");

    // Remain disconnected beyond the deadline that existed before the fault.
    await wait(Math.max(0, originalDeadline - Date.now()) + 600);
    const afterDeadline = (await view()).lab;
    assert.equal(afterDeadline.execution, "PAUSED", "SSE outage must keep the server paused");
    assert.equal(afterDeadline.phase, "DAY_VOTE", "SSE outage must not advance voting");
    assert.deepEqual(afterDeadline.players.slice(0, 2).map((player) => player.decision), accepted);
    assert(afterDeadline.players.slice(2).every((player) => !player.decision), "unconfirmed players must not acquire timeout decisions");
    assert(successfulHeartbeats - heartbeatCount >= 3, "HTTP heartbeat remained healthy throughout the SSE outage");
  } finally {
    await page.evaluate(() => window.__mafiaSSEFault.restore());
  }

  await until(async () => !(await page.locator("#lab-connection").isVisible()), "SSE reconnect updates the screen");
  await wait(1200);
  assert.equal((await view()).lab.execution, "PAUSED", "SSE reconnect must not resume automatically");
  assert.equal(await page.locator("#notice").textContent(), "", "reconnect clears the transport-owned notice");
  await screenshot("sse-reconnected-paused");
  await checkLateResumePreview();
  await page.locator("#lab-resume").click();
  await until(async () => {
    const lab = (await view()).lab;
    return lab.execution === "RUNNING" && lab.phase === "DAY_VOTE" && lab.window?.status === "active";
  }, "explicit resume after SSE outage");
  assert.deepEqual((await view()).lab.players.slice(0, 2).map((player) => player.decision), accepted);
  await abortTestGame("SSE regression game aborted");
}
try {
  await mkdir(out, { recursive: true });
  fixture = spawn(
    "go",
    [
      "test",
      "./internal/httpapi",
      "-run",
      "^TestBrowserHarness$",
      "-count=1",
      "-v",
    ],
    {
      env: { ...process.env, MAFIA_BROWSER_URL_FILE: urlFile },
      stdio: ["ignore", "pipe", "pipe"],
      detached: process.platform !== "win32",
    },
  );
  fixture.stdout.on("data", (b) => (fixtureLog += b));
  fixture.stderr.on("data", (b) => (fixtureLog += b));
  fixture.on("error", (error) => { fixtureError = error; });
  for (let i = 0; i < 1200; i++) {
    try {
      url = (await readFile(urlFile, "utf8")).trim();
      break;
    } catch {
      if (fixtureError) throw fixtureError;
      if (fixture.exitCode !== null || fixture.signalCode !== null) break;
      await wait(100);
    }
  }
  if (!url) throw new Error(fixtureLog || "Browser fixture did not start");
  browser = await chromium.launch({
    headless: true,
    ...(process.env.MAFIA_CHROME
      ? { executablePath: process.env.MAFIA_CHROME }
      : {}),
    args: ["--no-sandbox", "--autoplay-policy=no-user-gesture-required"],
  });
  page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  page.setDefaultTimeout(12000);
  // Fail only the event transport. Views, commands, heartbeat and real audio keep
  // using the server; reloading the page reinstalls this controlled fault hook.
  await page.addInitScript(() => {
    const nativeFetch = window.fetch.bind(window);
    let controller;
    let disconnected = false;
    window.__mafiaSSEFault = {
      disconnect() {
        disconnected = true;
        controller?.abort();
      },
      restore() {
        disconnected = false;
      },
    };
    window.fetch = (input, options = {}) => {
      const url = new URL(input instanceof Request ? input.url : input, location.href);
      if (url.pathname !== "/api/events") return nativeFetch(input, options);
      if (disconnected)
        return Promise.reject(new TypeError("Acceptance test: SSE transport disconnected"));
      controller = new AbortController();
      const originalSignal = options.signal || (input instanceof Request ? input.signal : null);
      return nativeFetch(input, {
        ...options,
        signal: originalSignal
          ? AbortSignal.any([originalSignal, controller.signal])
          : controller.signal,
      });
    };
  });
  page.on("response", async (r) => {
    if (r.url().endsWith("/api/heartbeat") && r.status() === 200)
      successfulHeartbeats++;
    if (r.url().includes("/api/") && r.status() >= 400) {
      const request = r.request().postDataJSON() || {};
      console.log("HTTP", r.status(), JSON.stringify({
        path: new URL(r.url()).pathname,
        type: request.type,
        gameId: request.gameId,
        context: request.context,
        windowId: request.windowId,
      }), await r.text().catch(() => ""));
    }
  });
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().includes("favicon"))
      errors.push(m.text());
  });
  page.on("request", (r) => {
    if (!r.url().startsWith(new URL(url).origin)) network.push(r.url());
  });
  page.on("dialog", (d) => d.accept());
  await page.goto(url);
  await page.locator("#lab-start").waitFor({ state: "visible" });
  await screenshot("initial");
  await page.locator('[data-tab="rules"]').click();
  assert(
    await page
      .locator('[data-path="day.speechesEnabled"]')
      .first()
      .innerText()
      .then((s) => s.includes("по очереди")),
  );
  await screenshot("settings");
  await page.locator('[data-tab="devices"]').click();
  await screenshot("diagnostics");
  await page.locator("#lab-tab").click();
  await page.locator("#lab-sound-check").click();
  await until(
    async () =>
      (await page.locator("#lab-audio-status").innerText()).includes(
        "Файл воспроизведён",
      ),
    "real sound preview",
  );
  await checkTimerAmendments({ page, view, command, until, screenshot, errors, abortTestGame });
  let v = await view();
  let c = v.presets["Домашняя, 5"];
  c.start.mafiaIntroduction = true;
  c.timers.mafiaIntroductionSec = 5;
  c.timers.sleepSec = 1;
  c.timers.roleSleepSec = 1;
  c.day.discussionEnabled = false;
  c.defense.enabled = false;
  c.voting.candidateSource = "all_alive";
  c.voting.inputMode = "simultaneous";
  c.timers.roleCardAutoHideSec = 5;
  c.timers.voteSimultaneousSec = 180;
  await command("saveConfig", { config: c });
  await until(
    async () =>
      (await page.locator('input[data-path="playerCount"]').inputValue()) === String(c.playerCount),
    "config in UI",
  );
  await page.locator("#lab-start").click();
  await deal(5);
  await until(
    async () =>
      (await view()).lab.phase === "DAY_VOTE" &&
      (await view()).lab.window?.status === "active",
    "vote audio",
  );
  await page.locator("#lab-sim-device").selectOption("1");
  assert(await page.locator('[data-target="1"]').isDisabled());
  await page.locator('[data-target="2"]').click();
  await until(
    async () => !(await page.locator("#remote-confirm").isDisabled()),
    "selected draft",
  );
  await page.locator("#remote-confirm").click();
  await until(
    async () => (await view()).lab.players[0].decision?.target === 2,
    "confirmed vote",
  );
  await page.locator("#lab-sim-device").selectOption("2");
  await page.locator("#remote-pass").click();
  await until(
    async () => (await view()).lab.players[1].decision?.reason === "pass",
    "explicit pass",
  );
  await page.locator("#lab-sim-device").selectOption("3");
  await page.locator('[data-target="4"]').click();
  await until(
    async () => !(await page.locator("#remote-clear").isDisabled()),
    "draft clear allowed",
  );
  await page.locator("#remote-clear").click();
  await until(
    async () => !(await view()).lab.players[2].draft,
    "draft cleared",
  );
  await page.locator('[data-target="5"]').click();
  await until(
    async () => (await view()).lab.players[2].draft === 5,
    "draft selected",
  );
  await screenshot("vote-5");
  await page.locator("#lab-pause").click();
  await until(async () => (await view()).lab.execution === "PAUSED", "pause");
  await until(
    async () =>
      (await page.locator("#lab-time-label").innerText()) === "На паузе",
    "pause rendered",
  );
  const pausedTime = await page.locator("#lab-time").innerText();
  await wait(1200);
  assert.equal(await page.locator("#lab-time").innerText(), pausedTime);
  for (const [width, height] of [
    [1366, 768],
    [1920, 1080],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await screenshot(`pause-${width}`);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  // Buffering may take longer than the old five-second watchdog allowance.
  await page.route("**/ui/audio/technical_resume.wav", async (route) => {
    await wait(6500);
    await route.continue();
  });
  await page.locator("#lab-resume").dblclick();
  await until(
    async () => (await view()).lab.execution === "RUNNING",
    "resume audio",
  );
  await until(
    async () => (await view()).lab.window?.status === "active",
    "resumed vote",
  );
  assert.equal((await view()).lab.players[0].decision.target, 2);
  await wait(1000);
  // Navigation must safely pause and preserve accepted decisions.
  await page.reload();
  await page.locator("#lab-tab").waitFor({ state: "visible" });
  await until(
    async () => (await view()).lab.execution === "PAUSED",
    "active reload pauses safely",
  );
  assert.equal((await view()).lab.players[0].decision.target, 2);
  await page.unroute("**/ui/audio/technical_resume.wav");
  await page.locator("#lab-resume").click();
  await until(
    async () =>
      (await view()).lab.window?.status === "active" &&
      (await view()).lab.execution === "RUNNING",
    "resume after reload",
  );
  await page.locator("#lab-skip").click();
  await until(
    async () => (await view()).lab.window?.kind === "vote_feedback",
    "vote feedback",
  );
  const feedback = (await view()).lab;
  assert.deepEqual(
    feedback.cue.clips.map((c) => c.id),
    ["vote_pass_2", "vote_timeout_3", "vote_timeout_4", "vote_timeout_5"],
  );
  assert.equal(feedback.players[0].decision.target, 2);
  await until(
    async () => (await view()).lab.window?.kind !== "vote_feedback",
    "spoken feedback finishes",
  );
  await abortTestGame("abort");
  await checkSSEPause();
  v = await view();
  c = v.presets["Все роли, 15"];
  c.start.mafiaIntroduction = false;
  c.start.firstPhase = "night";
  c.timers.roleCardAutoHideSec = 5;
  c.timers.sleepSec = 1;
  await command("saveConfig", { config: c });
  await page.locator("#lab-start").click();
  await deal(15);
  const seen = new Set();
  for (let i = 0; i < 25 && seen.size < 5; i++) {
    await until(
      async () => (await view()).lab.window?.status === "active",
      "night audio",
    );
    let l = (await view()).lab;
    if (l.window.kind === "night_action") {
      seen.add(l.window.role);
      const actor = l.players.find((p) =>
        p.controls.actions.includes("select"),
      );
      assert(actor, `no actor ${l.window.role}`);
      await page.locator("#lab-sim-device").selectOption(String(actor.seat));
      await page
        .locator(`[data-target="${actor.controls.targets[0]}"]`)
        .click();
      await until(
        async () => !(await page.locator("#remote-confirm").isDisabled()),
        "night target",
      );
      await page.locator("#remote-confirm").click();
      await until(
        async () =>
          (await view()).lab.players[actor.seat - 1].decision?.reason ===
          "confirmed",
        "night decision",
      );
      await screenshot(`night-${l.window.role}-15`);
    }
    await page.locator("#lab-skip").click();
    await wait(350);
  }
  assert.equal(seen.size, 5, "all active night roles exercised");
  for (const [width, height] of [
    [1366, 768],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await screenshot(`players15-${width}`);
  }
  assert.equal(network.length, 0, "runtime contacted external resources");
  assert.deepEqual(errors, []);
  console.log(
    "PASS: real audio, opening sequence, delayed resume/double click, stale resume preview rejection, vote feedback, role autohide/reveal, 5/15 players, vote/pass/clear, frozen pause timer, resume/active reload, SSE loss with live heartbeat pauses past the original deadline and preserves decisions, five night roles, responsive screens, offline resources; " +
      out,
  );
} finally {
  if (page) await page.evaluate(() => fetch("/api/shutdown", {
    method: "POST",
    headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") },
    signal: AbortSignal.timeout(1500),
  })).catch(() => {});
  if (browser) await browser.close().catch(() => {});
  if (fixture?.pid) {
    try {
      if (process.platform === "win32") fixture.kill("SIGTERM");
      else process.kill(-fixture.pid, "SIGTERM");
    } catch (error) {
      if (error.code !== "ESRCH") throw error;
    }
  }
  await rm(work, { recursive: true, force: true });
}
