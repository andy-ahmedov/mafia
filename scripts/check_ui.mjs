// Optional browser acceptance: MAFIA_PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node scripts/check_ui.mjs
import { spawn } from "node:child_process";
import { mkdtemp, readFile, mkdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
const { chromium } = await import(
  process.env.MAFIA_PLAYWRIGHT_MODULE || "playwright"
);
const work = await mkdtemp(path.join(tmpdir(), "mafia-ui-"));
const urlFile = path.join(work, "url");
const fixture = spawn(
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
  },
);
let fixtureLog = "";
fixture.stdout.on("data", (b) => (fixtureLog += b));
fixture.stderr.on("data", (b) => (fixtureLog += b));
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
let url;
for (let i = 0; i < 200; i++) {
  try {
    url = (await readFile(urlFile, "utf8")).trim();
    break;
  } catch {
    await wait(100);
  }
}
if (!url) throw new Error(fixtureLog || "Browser fixture did not start");
const browser = await chromium.launch({
  headless: true,
  ...(process.env.MAFIA_CHROME
    ? { executablePath: process.env.MAFIA_CHROME }
    : {}),
  args: ["--no-sandbox", "--autoplay-policy=no-user-gesture-required"],
});
const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
page.setDefaultTimeout(12000);
const errors = [];
const network = [];
page.on("response", async (r) => {
  if (r.url().includes("/api/") && r.status() >= 400)
    console.log("HTTP", r.status(), await r.text().catch(() => ""));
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
const out = process.env.MAFIA_UI_OUTPUT || "dist/ui-review";
await mkdir(out, { recursive: true });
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
async function until(fn, label) {
  for (let i = 0; i < 900; i++) {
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
try {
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
      (await page.locator("#lab-player-count").innerText()).includes("5"),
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
  await page.locator("#lab-abort").click();
  await until(async () => (await view()).lab.phase === "GAME_OVER", "abort");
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
    "PASS: real audio, opening sequence, delayed resume/double click, vote feedback, role autohide/reveal, 5/15 players, vote/pass/clear, frozen pause timer, resume/active reload, five night roles, responsive screens, offline resources; " +
      out,
  );
} finally {
  try {
    await page.evaluate(async () =>
      fetch("/api/shutdown", {
        method: "POST",
        headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") },
      }),
    );
  } catch {}
  await browser.close();
  await wait(300);
  fixture.kill("SIGTERM");
}
