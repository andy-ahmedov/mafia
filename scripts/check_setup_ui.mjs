// Optional real-server browser acceptance for setup pages.
// MAFIA_PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs MAFIA_CHROME=/path/to/chrome node scripts/check_setup_ui.mjs
import { spawn } from "node:child_process";
import { mkdtemp, readFile, writeFile, mkdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import assert from "node:assert/strict";

const { chromium } = await import(
  process.env.MAFIA_PLAYWRIGHT_MODULE || "playwright"
);
const work = await mkdtemp(path.join(tmpdir(), "mafia-setup-ui-"));
const out = process.env.MAFIA_UI_OUTPUT || "dist/setup-ui-review";
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const urlFile = path.join(work, "url");
let fixture;
let fixtureError;
let fixtureLog = "";
let browser;
let page;
let url;
const errors = [];
const externalRequests = [];
const httpFailures = [];
let expectedValidationError = false;
let sessionRequests = 0;

async function view() {
  return page.evaluate(async () => {
    const response = await fetch("/api/view", {
      headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") },
    });
    if (!response.ok) throw new Error(await response.text());
    return response.json();
  });
}

async function until(check, label) {
  for (let attempt = 0; attempt < 200; attempt++) {
    if (await check()) return;
    await wait(100);
  }
  throw new Error(
    `Timeout: ${label}; notice=${await page.locator("#notice").innerText()}; ` +
      `config=${await page.locator("#config-status").textContent()}; fixture=${fixtureLog}`,
  );
}

async function tab(name) {
  const button = page.locator(`[data-tab="${name}"]`);
  await button.click();
  assert.equal(await button.getAttribute("aria-selected"), "true");
  assert(await page.locator(`#${name}`).isVisible());
  // Let the navigation border transition finish before visual capture.
  await wait(200);
}

function field(name) {
  return page.locator(`#form-sections .field[data-path="${name}"]`);
}

function control(name) {
  return field(name).locator("input, select").first();
}

async function changeNumber(name, value) {
  const input = control(name);
  await input.fill(String(value));
  await input.press("Tab");
}

async function diagnosticChannel(down) {
  await page.evaluate(async (down) => {
    const response = await fetch("/api/commands", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") },
      body: JSON.stringify({ type: "simulate", commandId: crypto.randomUUID(), index: 1, channel: "B17", down }),
    });
    if (!response.ok) throw new Error(await response.text());
  }, down);
}

async function tap(channel) {
  await page.locator("#sim-buttons").getByRole("button", { name: channel, exact: true }).click();
  await until(async () => (await view()).diagnostics.devices.every((device) => !device.lastRaw.length), "raw buttons released");
  // The normalizer requires a neutral interval before the next physical press.
  await wait(150);
}

async function screenshot(name, { resetScroll = true } = {}) {
  if (resetScroll) await page.evaluate(() => window.scrollTo(0, 0));
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: path.join(out, `${name}.png`) });
  await page.screenshot({ path: path.join(out, `${name}-full.png`), fullPage: true });
  await noHorizontalOverflow(name);
}

async function noHorizontalOverflow(name) {
  const dimensions = await page.evaluate(() => ({
    viewport: innerWidth,
    document: document.documentElement.scrollWidth,
  }));
  assert(dimensions.document <= dimensions.viewport, `horizontal overflow ${name}: ${JSON.stringify(dimensions)}`);
}

async function backdrop() {
  return page.evaluate(() => {
    const paintProperties = [
      "background-image", "background-color", "background-position",
      "background-size", "background-repeat", "background-attachment",
      "background-origin", "background-clip", "background-blend-mode",
      "opacity", "filter", "backdrop-filter", "mix-blend-mode",
    ];
    const placementProperties = [
      "position", "top", "right", "bottom", "left", "width", "height",
      "transform", "transform-origin", "z-index",
    ];
    return Object.fromEntries(["body", "::before", "::after"].map((layer) => {
      const style = getComputedStyle(document.body, layer === "body" ? null : layer);
      const visible = style.display !== "none" && style.visibility === "visible" &&
        Number(style.opacity) > 0 && (layer === "body" || !["none", "normal"].includes(style.content));
      return [layer, {
        visible,
        paint: Object.fromEntries(paintProperties.map((property) => [property, style.getPropertyValue(property)])),
        // The body follows content height; generated scene layers must keep their
        // viewport geometry across pages with very different amounts of content.
        ...(layer === "body" ? {} : {
          placement: Object.fromEntries(placementProperties.map((property) => [property, style.getPropertyValue(property)])),
        }),
        viewportAnchored: style.position === "fixed" || style.backgroundAttachment.includes("fixed"),
      }];
    }));
  });
}

async function controlPaint(selector) {
  return page.locator(selector).evaluate((element) => {
    const style = getComputedStyle(element);
    return Object.fromEntries([
      "background-image", "background-color", "color",
      "border-top-color", "border-right-color", "border-bottom-color",
      "border-left-color", "box-shadow",
    ].map((property) => [property, style.getPropertyValue(property)]));
  });
}

async function checkBackdrop(expected, name, { scrolledScreenshot = false } = {}) {
  const current = await backdrop();
  assert.deepEqual(current, expected, `shared backdrop: ${name}`);
  const imageLayers = Object.values(current).filter((layer) => layer.visible && layer.paint["background-image"].includes("url("));
  assert(imageLayers.length > 0, `visible background artwork: ${name}`);
  assert(imageLayers.every((layer) => layer.viewportAnchored), `background artwork stays anchored while scrolling: ${name}`);
  const distance = await page.evaluate(() => {
    const distance = Math.min(innerHeight, document.documentElement.scrollHeight - innerHeight);
    window.scrollTo({ top: distance, behavior: "instant" });
    return distance;
  });
  if (distance > 0) {
    await page.waitForFunction(() => scrollY > 0);
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.deepEqual(await backdrop(), expected, `scroll preserves backdrop: ${name}`);
    if (scrolledScreenshot) await screenshot(`${name}-scrolled`, { resetScroll: false });
  }
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
}

async function loadPreset(name) {
  await page.locator("#presets").selectOption(name);
  const previousRevision = (await view()).configRevision;
  await page.locator("#load-preset").click();
  await until(async () => (await view()).configRevision > previousRevision, `preset loaded: ${name}`);
  await until(async () => Number(await control("playerCount").inputValue()) === (await view()).config.playerCount, "preset rendered");
}

async function save() {
  const previousRevision = (await view()).configRevision;
  await page.locator("#save-config").click();
  await until(async () => (await view()).configRevision > previousRevision, "configuration saved");
  await until(async () => (await page.locator("#config-status").innerText()).includes("Настройки сохранены"), "save confirmation");
}

async function holdNextConfigResponse(type = "saveConfig", fail = false) {
  // Let the real server commit and publish SSE, delaying only the response
  // observed by the editor. Reading its body marks the handler's completion.
  return page.evaluate(({ type, fail }) => {
    const originalFetch = window.fetch;
    const gates = (window.configResponseGates ||= []);
    const gate = { held: false, handled: false };
    const id = gates.push(gate) - 1;
    window.fetch = async (...args) => {
      const matches = type === "view"
        ? args[0] === "/api/view"
        : args[0] === "/api/commands" && JSON.parse(args[1]?.body || "{}").type === type;
      if (!matches) return originalFetch(...args);
      window.fetch = originalFetch;
      const response = await originalFetch(...args);
      gate.held = true;
      await new Promise((resolve) => { gate.release = resolve; });
      if (fail) {
        setTimeout(() => { gate.handled = true; }, 0);
        throw new TypeError("Acceptance test: settings revision read unavailable");
      }
      for (const method of ["json", "text"]) {
        const read = response[method].bind(response);
        response[method] = async () => {
          const body = await read();
          setTimeout(() => { gate.handled = true; }, 0);
          return body;
        };
      }
      return response;
    };
    return id;
  }, { type, fail });
}

async function waitForConfigResponse(id) {
  await page.waitForFunction((id) => window.configResponseGates[id].held, id);
}

async function releaseConfigResponse(id) {
  await page.evaluate((id) => window.configResponseGates[id].release(), id);
  await page.waitForFunction((id) => window.configResponseGates[id].handled, id);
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
  for (let attempt = 0; attempt < 1200; attempt++) {
    try {
      url = (await readFile(urlFile, "utf8")).trim();
      break;
    } catch {
      if (fixtureError) throw fixtureError;
      if (fixture.exitCode !== null || fixture.signalCode !== null) break;
      await wait(100);
    }
  }
  assert(url, fixtureLog || "Browser fixture did not start");
  browser = await chromium.launch({
    headless: true,
    ...(process.env.MAFIA_CHROME ? { executablePath: process.env.MAFIA_CHROME } : {}),
    args: ["--no-sandbox", "--autoplay-policy=no-user-gesture-required"],
  });
  page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  page.setDefaultTimeout(12000);
  await page.addInitScript(() => {
    const nativeFetch = window.fetch.bind(window);
    let controller;
    let disconnected = false;
    let holdAfter = Infinity;
    const held = [];
    window.setupSSEFault = {
      disconnect() { disconnected = true; controller?.abort(); },
      restore() { disconnected = false; },
      holdConfigurations(revision) { holdAfter = revision; },
      hasConfiguration(revision) {
        return held.some((frame) => frame.revision === revision && frame.marker);
      },
      releaseConfiguration(revision) {
        const index = held.findIndex((frame) => frame.revision === revision && frame.marker);
        if (index < 0) throw new Error(`Missing held configuration ${revision}`);
        const frame = held.splice(index, 1)[0];
        frame.controller.enqueue(frame.bytes);
      },
      releaseConfigurations() {
        holdAfter = Infinity;
        for (const frame of held.splice(0)) frame.controller.enqueue(frame.bytes);
      },
    };
    window.fetch = async (input, options = {}) => {
      const url = new URL(input instanceof Request ? input.url : input, location.href);
      if (url.pathname !== "/api/events") return nativeFetch(input, options);
      if (disconnected) return Promise.reject(new TypeError("Acceptance test: SSE transport disconnected"));
      controller = new AbortController();
      const response = await nativeFetch(input, { ...options, signal: controller.signal });
      if (!response.ok) return response;
      const decoder = new TextDecoder();
      const encoder = new TextEncoder();
      let buffer = "";
      const stream = response.body.pipeThrough(new TransformStream({
        transform(chunk, controller) {
          buffer += decoder.decode(chunk, { stream: true });
          let end;
          while ((end = buffer.indexOf("\n\n")) >= 0) {
            const text = buffer.slice(0, end + 2);
            buffer = buffer.slice(end + 2);
            const data = text.split("\n").find((line) => line.startsWith("data: "));
            const snapshot = data && JSON.parse(data.slice(6));
            const bytes = encoder.encode(text);
            if (snapshot && snapshot.configRevision > holdAfter) {
              held.push({
                revision: snapshot.configRevision, bytes, controller,
                marker: snapshot.diagnostics.devices.find((device) => device.connectionId === "sim-01")?.lastRaw.includes("B17"),
              });
            } else controller.enqueue(bytes);
          }
        },
      }));
      return new Response(stream, { status: response.status, headers: response.headers });
    };
  });
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (message) => {
    if (message.type() !== "error") return;
    if (message.location().url.endsWith("/favicon.ico")) return;
    if (expectedValidationError && message.text().includes("status of 422")) return;
    errors.push(message.text());
  });
  page.on("response", (response) => {
    if (response.status() >= 400 && !response.url().endsWith("/favicon.ico")) httpFailures.push({ url: response.url(), status: response.status() });
  });
  page.on("request", (request) => {
    if (new URL(request.url()).pathname === "/api/session") sessionRequests++;
    if (/^https?:/.test(request.url()) && new URL(request.url()).origin !== new URL(url).origin) externalRequests.push(request.url());
  });
  page.on("dialog", (dialog) => dialog.accept());

  await page.goto(url);
  await page.locator("#lab-start").waitFor({ state: "visible" });
  assert.equal(sessionRequests, 1, "initial bootstrap exchanged once");
  assert.equal(new URL(page.url()).hash, "", "bootstrap removed from address");
  const originalTabToken = await page.evaluate(() => sessionStorage.getItem("mafia-tab-token"));
  const initialConfig = (await view()).config;
  const fieldCount = (await view()).fields.length;
  for (const [panel, link, hash] of [
    ["rules", '#rule-links a[href="#rule-section-0"]', "#rule-section-0"],
    ["devices", 'a[href="#calibration"]', "#calibration"],
  ]) {
    await tab(panel);
    await page.locator(link).click();
    assert.equal(new URL(page.url()).hash, hash);
    await page.reload();
    await until(async () => (await page.locator("#form-sections .field[data-path]").count()) === fieldCount, `fields restored after ${hash} reload`);
    assert.equal(sessionRequests, 1, "navigation anchors must not be exchanged as credentials");
    assert.equal(new URL(page.url()).hash, hash, "navigation anchor preserved");
    assert.equal(await page.locator(`[data-tab="${panel}"]`).getAttribute("aria-selected"), "true", "anchor panel restored");
    assert(await page.locator(hash).isVisible(), "anchor target visible");
    assert.equal(await page.evaluate(() => sessionStorage.getItem("mafia-tab-token")), originalTabToken, "owner session preserved");
    assert.deepEqual((await view()).config, initialConfig, "reload preserves saved rules");
    await screenshot(`reload-${panel}`, { resetScroll: false });
  }
  await page.evaluate(() => history.replaceState(null, "", location.pathname));
  await page.reload();
  await page.locator("#lab-start").waitFor({ state: "visible" });
  assert.equal(sessionRequests, 1, "clean URL reload reuses session");

  // Anchors select content, never grant a session to another browser context.
  const guest = await browser.newContext();
  try {
    const guestPage = await guest.newPage();
    guestPage.setDefaultTimeout(12000);
    let guestSessionRequests = 0;
    guestPage.on("request", (request) => {
      if (new URL(request.url()).pathname === "/api/session") guestSessionRequests++;
    });
    await guestPage.goto(new URL("/#rule-section-0", url).href);
    await guestPage.locator("#notice").filter({ hasText: "Нет управляющей сессии" }).waitFor();
    assert.equal(guestSessionRequests, 0, "guest anchor is not a bootstrap token");
    assert.equal(await guestPage.locator("#form-sections .field[data-path]").count(), 0);
    // A token-shaped invalid credential still reaches the server and fails.
    const invalid = new URL(url);
    invalid.hash = (invalid.hash[1] === "0" ? "1" : "0") + invalid.hash.slice(2);
    await guestPage.goto(invalid.href);
    await guestPage.reload(); // A fragment-only navigation does not restart the app.
    await guestPage.locator("#notice").filter({ hasText: "invalid bootstrap token" }).waitFor();
    assert.equal(guestSessionRequests, 1);
  } finally {
    await guest.close();
    await page.bringToFront();
  }
  await tab("devices");
  await page.locator('[data-tab="devices"]').focus();
  await page.keyboard.press("ArrowRight");
  assert.equal(await page.locator('[data-tab="rules"]').getAttribute("aria-selected"), "true");
  await page.keyboard.press("Home");
  assert.equal(await page.locator('[data-tab="devices"]').getAttribute("aria-selected"), "true");

  let state = await view();
  assert.equal(state.mode, "simulated");
  assert.equal(state.diagnostics.devices.length, 15);
  assert.equal(new Set(state.diagnostics.devices.map((device) => device.connectionId)).size, 15);
  assert.equal(await page.locator("#device-list > *").count(), 15);
  assert.match(await page.locator("#device-count").innerText(), /15/);
  assert(await page.locator("#sim-panel").isVisible());
  assert.equal(await page.locator("#sim-device option").count(), 15);
  await page.locator("#sim-device").selectOption("15");
  await tap("B2");
  await until(async () => (await view()).diagnostics.edges.some((edge) => edge.connectionId === "sim-15" && edge.channel === "B2" && edge.action === "NEXT"), "independent last device input");
  await until(async () => (await page.locator("#edge-list").innerText()).includes("sim-15"), "raw input shown");

  const neutralRaw = async () => (await view()).diagnostics.devices.every((device) => !device.lastRaw.length);
  const heldRaw = async (index, channel) => (await view()).diagnostics.devices.find((device) => device.connectionId === `sim-${String(index).padStart(2, "0")}`).lastRaw.includes(channel);
  const keyboardRequests = [];
  const recordKeyboardRequest = (request) => {
    if (!request.url().endsWith("/api/commands")) return;
    const body = request.postDataJSON();
    if (body?.type === "simulate") keyboardRequests.push({ index: body.index, channel: body.channel, down: body.down });
  };
  page.on("request", recordKeyboardRequest);
  await page.locator("#sim-device").selectOption("1");
  await page.locator("#sim-panel").focus();
  await page.keyboard.down("ArrowRight");
  await until(() => heldRaw(1, "B2"), "keyboard channel held");
  await tab("rules");
  await until(neutralRaw, "leaving the simulator releases the original channel before keyup");
  await page.keyboard.up("ArrowRight");
  assert.deepEqual(keyboardRequests, [{ index: 1, channel: "B2", down: true }, { index: 1, channel: "B2", down: false }]);
  await tab("devices");

  keyboardRequests.length = 0;
  await page.locator("#sim-panel").focus();
  await page.keyboard.down("ArrowRight");
  await until(() => heldRaw(1, "B2"), "original device pressed before switch");
  await page.keyboard.down("ArrowRight"); // Native key repeat must not create another press.
  await page.locator("#sim-device").selectOption("2");
  await until(neutralRaw, "device switch releases the previous device");
  await page.keyboard.up("ArrowRight");
  await view(); // Drain commands before checking that keyup did not address P02.
  assert.deepEqual(keyboardRequests, [{ index: 1, channel: "B2", down: true }, { index: 1, channel: "B2", down: false }], "repeat and late keyup must not target the newly selected device");

  // Releasing focus while a press response is delayed must preserve down/up order.
  keyboardRequests.length = 0;
  const pressedResponse = await holdNextConfigResponse("simulate");
  await page.locator("#sim-panel").focus();
  await page.keyboard.down("ArrowLeft");
  await waitForConfigResponse(pressedResponse);
  await tab("rules");
  await page.keyboard.up("ArrowLeft");
  await releaseConfigResponse(pressedResponse);
  await until(neutralRaw, "delayed press is followed by its release");
  assert.deepEqual(keyboardRequests, [{ index: 2, channel: "B1", down: true }, { index: 2, channel: "B1", down: false }]);
  await tab("devices");

  for (const signal of ["blur", "visibilitychange"]) {
    await page.locator("#sim-panel").focus();
    await page.keyboard.down("ArrowRight");
    await until(() => heldRaw(2, "B2"), `${signal}: channel held`);
    // Headless Chrome does not reliably hide background tabs, so inject the
    // lifecycle event while keeping all command and source handling real.
    await page.evaluate((signal) => {
      if (signal === "blur") window.dispatchEvent(new Event("blur"));
      else {
        Object.defineProperty(document, "hidden", { configurable: true, value: true });
        document.dispatchEvent(new Event("visibilitychange"));
      }
    }, signal);
    await until(neutralRaw, `${signal}: all held channels released`);
    await page.keyboard.up("ArrowRight");
    if (signal === "visibilitychange") {
      const ready = page.waitForRequest((request) => request.url().endsWith("/api/heartbeat") && request.postDataJSON()?.screenReady);
      await page.evaluate(() => { delete document.hidden; document.dispatchEvent(new Event("visibilitychange")); });
      await ready;
    }
  }

  await page.locator("#sim-panel").focus();
  await page.keyboard.down("ArrowRight");
  await until(() => heldRaw(2, "B2"), "SSE loss: channel held");
  await page.evaluate(() => window.setupSSEFault.disconnect());
  await until(neutralRaw, "SSE loss releases channels while command transport is available");
  await page.keyboard.up("ArrowRight");
  const readyAfterSSE = page.waitForRequest((request) => request.url().endsWith("/api/heartbeat") && request.postDataJSON()?.screenReady);
  await page.evaluate(() => window.setupSSEFault.restore());
  await readyAfterSSE;
  page.off("request", recordKeyboardRequest);

  await page.locator("#cal-device").selectOption("sim-01");
  await page.locator("#cal-mode").selectOption("four");
  await page.locator("#cal-start").click();
  await until(async () => (await view()).diagnostics.calibration?.total === 4, "calibration started");
  await page.locator("#cal-cancel").click();
  await until(async () => !(await view()).diagnostics.calibration, "calibration cancelled");
  await page.locator("#cal-start").click();
  await until(async () => (await view()).diagnostics.calibration?.done === 0, "calibration restarted");
  await page.locator("#sim-device").selectOption("1");
  await wait(150);
  for (const [index, channel] of ["B1", "B2", "B3", "B4"].entries()) {
    await tap(channel);
    await until(async () => {
      const calibration = (await view()).diagnostics.calibration;
      return index === 3 ? !calibration : calibration?.done === index + 1;
    }, `calibration accepted ${channel}`);
  }
  await tap("B4");
  await until(async () => (await view()).diagnostics.edges.some((edge) => edge.connectionId === "sim-01" && edge.channel === "B4" && edge.action === "CONFIRM"), "calibrated confirm input");

  await tab("rules");
  state = await view();
  const renderedPaths = await page.locator("#form-sections .field[data-path]").evaluateAll((nodes) => nodes.map((node) => node.dataset.path));
  assert.deepEqual(renderedPaths.sort(), state.fields.map((item) => item.path).sort(), "all server settings remain editable");
  assert.equal(await page.locator("#rule-links a").count(), 5);
  for (const item of state.fields) {
    assert(await field(item.path).isVisible(), `field visible: ${item.path}`);
    assert((await field(item.path).innerText()).includes(item.label), `field label: ${item.path}`);
  }

  const beforeDelayedSave = (await view()).config;
  await changeNumber("timers.daySpeechSec", 55);
  const firstSaveResponse = await holdNextConfigResponse();
  await page.locator("#save-config").click();
  await waitForConfigResponse(firstSaveResponse);
  await changeNumber("timers.daySpeechSec", 99);
  // Keep the second field focused: typed input is already a newer draft.
  await control("maxDays").fill("24");
  await releaseConfigResponse(firstSaveResponse);
  assert.equal(await control("timers.daySpeechSec").inputValue(), "99", "delayed save preserves newer edits to the same field");
  assert.equal(await control("maxDays").inputValue(), "24", "delayed save preserves focused edits to another field");
  assert.match(await page.locator("#config-status").innerText(), /несохранённые изменения/i, "only the submitted draft was saved");
  assert.equal((await view()).config.timers.daySpeechSec, 55, "server stores the submitted snapshot");
  assert.equal((await view()).config.maxDays, beforeDelayedSave.maxDays, "later edits are not silently submitted");

  // Further saves retain click order while the editor stays usable.
  const queuedSaveResponse = await holdNextConfigResponse();
  await page.locator("#save-config").click();
  await waitForConfigResponse(queuedSaveResponse);
  await changeNumber("timers.daySpeechSec", 88);
  await page.locator("#save-config").click();
  await control("timers.daySpeechSec").fill("77");
  assert.equal((await view()).config.timers.daySpeechSec, 99, "second save waits for the first response");
  await releaseConfigResponse(queuedSaveResponse);
  await until(async () => (await view()).config.timers.daySpeechSec === 88, "queued snapshot saved");
  assert.equal(await control("timers.daySpeechSec").inputValue(), "77", "queued saves preserve subsequent focused edits");
  assert.match(await page.locator("#config-status").innerText(), /несохранённые изменения/i);
  await save();
  assert.equal((await view()).config.timers.daySpeechSec, 77, "newest draft remains saveable");
  assert.equal((await view()).config.maxDays, 24);

  // Presets and reset must follow earlier saves, including queued snapshots.
  for (const [button, preset] of [["#load-preset", "Домашняя, 5"], ["#reset-config", "Домашняя, 7"]]) {
    const expected = (await view()).presets[preset];
    const writes = [];
    const recordWrite = (request) => {
      if (!request.url().endsWith("/api/commands")) return;
      const type = request.postDataJSON()?.type;
      if (["saveConfig", "loadPreset"].includes(type)) writes.push(type);
    };
    page.on("request", recordWrite);
    await changeNumber("timers.daySpeechSec", 55);
    const savedResponse = await holdNextConfigResponse();
    await page.locator("#save-config").click();
    await waitForConfigResponse(savedResponse);
    await changeNumber("timers.daySpeechSec", 88);
    await page.locator("#save-config").click();
    await page.locator("#presets").selectOption(preset);
    const loadedResponse = await holdNextConfigResponse("loadPreset");
    await page.locator(button).click();
    await releaseConfigResponse(savedResponse);
    await waitForConfigResponse(loadedResponse);
    assert.deepEqual(writes, ["saveConfig", "saveConfig", "loadPreset"], `${button} retains configuration command order`);
    assert.equal(await control("timers.daySpeechSec").inputValue(), "88", "earlier saves cannot replace the draft while preset completion is pending");
    assert.doesNotMatch(await page.locator("#config-status").innerText(), /Настройки сохранены/, "earlier saves cannot claim completion of a pending preset");
    await releaseConfigResponse(loadedResponse);
    await until(async () => (await control("timers.daySpeechSec").inputValue()) === String(expected.timers.daySpeechSec), `${button} rendered after its response`);
    assert.deepEqual((await view()).config, expected, `${button} remains the final saved configuration`);
    page.off("request", recordWrite);
  }

  // A delayed refresh after loading a preset cannot discard subsequent input.
  const beforePresetRefresh = await view();
  await page.evaluate((revision) => window.setupSSEFault.holdConfigurations(revision), beforePresetRefresh.configRevision);
  await page.locator("#presets").selectOption("Домашняя, 5");
  const refreshedPreset = await holdNextConfigResponse("view");
  await page.locator("#load-preset").click();
  await waitForConfigResponse(refreshedPreset);
  const presetRevision = (await view()).configRevision;
  // Mark a real old-configuration frame with fresh diagnostic data. Seeing B17
  // later proves the frame was processed, without sleeping or faking a view.
  await diagnosticChannel(true);
  await page.waitForFunction((revision) => window.setupSSEFault.hasConfiguration(revision), presetRevision);
  await diagnosticChannel(false);
  await until(async () => !(await view()).diagnostics.devices.find((device) => device.connectionId === "sim-01").lastRaw.includes("B17"), "server diagnostic marker released before save revision read");
  await control("maxDays").fill("24");
  await releaseConfigResponse(refreshedPreset);
  assert.equal(await control("maxDays").inputValue(), "24", "preset refresh preserves a newer focused edit");
  assert.match(await page.locator("#config-status").innerText(), /несохранённые изменения/i);
  assert.equal((await view()).config.maxDays, beforeDelayedSave.maxDays, "preset refresh does not save later edits");
  await save();
  const acceptedDraft = (await view()).config;
  assert.equal(acceptedDraft.playerCount, beforePresetRefresh.config.playerCount, "the newer draft was saved, not the pending preset");
  assert.equal(await page.locator("#sim-pressed").textContent(), "нет", "current revision read has not displayed the held diagnostic marker");
  await page.evaluate((revision) => window.setupSSEFault.releaseConfiguration(revision), presetRevision);
  await until(async () => (await page.locator("#sim-pressed").textContent()).includes("B17"), "late configuration frame still updates diagnostics");
  for (const name of ["playerCount", ...Object.keys(acceptedDraft.roles).map((role) => `roles.${role}`)]) {
    const expected = name === "playerCount" ? acceptedDraft.playerCount : acceptedDraft.roles[name.slice("roles.".length)];
    assert.equal(await control(name).inputValue(), String(expected), `late preset SSE cannot replace saved ${name}`);
  }
  await page.evaluate(() => window.setupSSEFault.releaseConfigurations());
  await until(async () => (await page.locator("#sim-pressed").textContent()) === "нет", "diagnostic marker released");

  // Validation belongs to the submitted snapshot, not its later correction.
  const validRoles = (await view()).config.roles.civilian;
  await changeNumber("roles.civilian", validRoles + 1);
  expectedValidationError = true;
  const rejectedSaveResponse = await holdNextConfigResponse();
  await page.locator("#save-config").click();
  await waitForConfigResponse(rejectedSaveResponse);
  await changeNumber("roles.civilian", validRoles);
  await releaseConfigResponse(rejectedSaveResponse);
  assert.match(await page.locator("#config-status").innerText(), /несохранённые изменения/i, "stale validation does not replace the current draft status");
  assert.equal(await page.locator(".field.invalid").count(), 0, "stale validation does not mark corrected fields");
  expectedValidationError = false;
  await save();

  // A save stays pending until its current server revision is read. Input made
  // during that read belongs to a newer draft, just like input during the POST.
  const beforeSaveRead = (await view()).config;
  await changeNumber("timers.daySpeechSec", 56);
  const saveReadResponse = await holdNextConfigResponse("view");
  await page.locator("#save-config").click();
  await waitForConfigResponse(saveReadResponse);
  await control("timers.daySpeechSec").fill("57");
  const newerMaxDays = beforeSaveRead.maxDays === 25 ? 24 : 25;
  await control("maxDays").fill(String(newerMaxDays));
  await releaseConfigResponse(saveReadResponse);
  assert.equal(await control("timers.daySpeechSec").inputValue(), "57", "save revision read preserves a newer edit to the same field");
  assert.equal(await control("maxDays").inputValue(), String(newerMaxDays), "save revision read preserves another focused edit");
  assert.match(await page.locator("#config-status").textContent(), /несохранённые изменения/i);
  assert.equal((await view()).config.timers.daySpeechSec, 56, "revision read does not submit later edits");
  assert.equal((await view()).config.maxDays, beforeSaveRead.maxDays);
  await save();
  assert.equal((await view()).config.timers.daySpeechSec, 57);
  assert.equal((await view()).config.maxDays, newerMaxDays);

  for (const newerInput of [false, true]) {
    await changeNumber("timers.daySpeechSec", 58);
    const failedRead = await holdNextConfigResponse("view", true);
    await page.locator("#save-config").click();
    await waitForConfigResponse(failedRead);
    if (newerInput) await control("timers.daySpeechSec").fill("59");
    await releaseConfigResponse(failedRead);
    const status = await page.locator("#config-status").textContent();
    if (newerInput) assert.match(status, /несохранённые изменения/i, "an old read failure does not replace newer draft status");
    else assert.match(status, /Настройки записаны, но не удалось подтвердить актуальную версию/, "read failure acknowledges the successful write");
    assert.equal(await control("timers.daySpeechSec").inputValue(), newerInput ? "59" : "58");
    assert.equal((await view()).config.timers.daySpeechSec, 58, "POST committed before the revision read failed");
    assert.equal(await page.locator(".field.invalid").count(), 0, "read failure is not a validation error");
    await save();
    assert.equal((await view()).config.timers.daySpeechSec, newerInput ? 59 : 58, "draft remains saveable after read failure");
  }

  await loadPreset("Домашняя, 5");
  await changeNumber("maxDays", 23);
  await control("day.speechesEnabled").check();
  await control("start.firstPhase").selectOption("night");
  await changeNumber("doctor.selfHealLimit", "");
  await changeNumber("timers.daySpeechSec", 42);
  const order = field("night.roleOrder").locator("select");
  await order.nth(0).selectOption("doctor");
  await order.nth(1).selectOption("mafia");
  await save();
  let saved = (await view()).config;
  assert.equal(saved.maxDays, 23);
  assert.equal(saved.day.speechesEnabled, true);
  assert.equal(saved.start.firstPhase, "night");
  assert.equal(saved.doctor.selfHealLimit, null);
  assert.equal(saved.timers.daySpeechSec, 42);
  assert.deepEqual(saved.night.roleOrder.slice(0, 2), ["doctor", "mafia"]);
  await page.reload();
  await page.locator("#lab-start").waitFor({ state: "visible" });
  await tab("rules");
  assert.equal(await control("maxDays").inputValue(), "23");
  assert(await control("day.speechesEnabled").isChecked());
  assert.equal(await control("start.firstPhase").inputValue(), "night");
  assert.equal(await control("doctor.selfHealLimit").inputValue(), "");
  assert.equal(await control("timers.daySpeechSec").inputValue(), "42");
  assert.deepEqual(await order.evaluateAll((nodes) => nodes.map((node) => node.value)), saved.night.roleOrder);

  await changeNumber("roles.civilian", saved.roles.civilian + 1);
  expectedValidationError = true;
  const rejected = page.waitForResponse((response) => response.url().endsWith("/api/commands") && response.status() === 422);
  await page.locator("#save-config").click();
  const issue = await (await rejected).json();
  assert(issue.issues.some((item) => item.path === "roles"));
  await until(async () => (await page.locator("#config-status").innerText()).includes("сумма ролей"), "invalid role sum explained");
  await wait(100);
  expectedValidationError = false;
  assert.deepEqual((await view()).config, saved, "invalid draft must not replace saved settings");
  await changeNumber("roles.civilian", saved.roles.civilian);
  await save();

  const presetName = "Проверка интерфейса";
  await page.locator("#preset-name").fill(presetName);
  await page.locator("#save-preset").click();
  await until(async () => !!(await view()).presets[presetName], "custom preset saved");
  await until(async () => (await page.locator("#presets option").allTextContents()).includes(presetName), "custom preset listed");
  await loadPreset("Домашняя, 7");
  assert.equal((await view()).config.playerCount, 7);
  await loadPreset(presetName);
  assert.deepEqual((await view()).config, saved);

  const downloading = page.waitForEvent("download");
  await page.locator("#export-config").click();
  const download = await downloading;
  assert.equal(download.suggestedFilename(), "mafia-host-config.json");
  const exportPath = path.join(work, "export.json");
  await download.saveAs(exportPath);
  assert.deepEqual(JSON.parse(await readFile(exportPath, "utf8")), saved, "export contains current rules only");
  const imported = structuredClone(saved);
  imported.maxDays = 24;
  const importPath = path.join(work, "import.json");
  await writeFile(importPath, JSON.stringify(imported));
  await page.locator("#import-config").setInputFiles(importPath);
  await until(async () => (await view()).config.maxDays === 24, "JSON file imported");
  assert.equal(await control("maxDays").inputValue(), "24");
  assert.deepEqual((await view()).config, imported);

  for (const [width, height] of [[1440, 1000], [1672, 941], [1920, 1080], [1366, 768], [390, 844]]) {
    await page.setViewportSize({ width, height });
    await tab("devices");
    const deviceCards = page.locator("#device-list > *");
    const sourceText = await deviceCards.allTextContents();
    await page.locator("#device-layout").selectOption("list");
    assert.equal(await deviceCards.count(), 15, "list view retains every source");
    assert.deepEqual(await deviceCards.allTextContents(), sourceText, "list view retains device information");
    await noHorizontalOverflow(`devices-list-${width}x${height}`);
    if (width === 1440 || width === 390) await screenshot(`devices-list-${width}x${height}`);
    await page.locator("#device-layout").selectOption("grid");
    assert.equal(await deviceCards.count(), 15, "grid view retains every source");
    assert.deepEqual(await deviceCards.allTextContents(), sourceText, "grid view retains device information");
    await page.mouse.move(0, 0);
    await wait(200);
    await screenshot(`devices-${width}x${height}`);
    const background = await backdrop();
    const primaryPaint = await controlPaint("#cal-start");
    const selectPaint = await controlPaint("#cal-device");
    const scrolledScreenshot = width === 1440 || width === 390;
    await checkBackdrop(background, `devices-${width}x${height}`, { scrolledScreenshot });
    await tab("rules");
    await screenshot(`rules-${width}x${height}`);
    assert.deepEqual(await controlPaint("#save-config"), primaryPaint, `shared primary button palette: rules ${width}x${height}`);
    assert.deepEqual(await controlPaint("#presets"), selectPaint, `shared select palette: rules ${width}x${height}`);
    await checkBackdrop(background, `rules-${width}x${height}`, { scrolledScreenshot });
    await tab("lab");
    await screenshot(`lab-${width}x${height}`);
    assert.deepEqual(await controlPaint("#lab-start"), primaryPaint, `shared primary button palette: lab ${width}x${height}`);
    assert.deepEqual(await controlPaint("#lab-sim-device"), selectPaint, `shared select palette: lab ${width}x${height}`);
    await checkBackdrop(background, `lab-${width}x${height}`, { scrolledScreenshot });
    await tab("devices");
    assert.deepEqual(await backdrop(), background, `returning to devices preserves backdrop: ${width}x${height}`);
  }

  await page.setViewportSize({ width: 1440, height: 1000 });
  await tab("lab");
  await page.locator("#lab-start").click();
  await until(async () => (await view()).lab.active, "test game created");
  await tab("rules");
  await page.locator("#rules-lock").waitFor({ state: "visible" });
  for (const selector of ["#save-config", "#load-preset", "#reset-config", "#import-config"]) {
    assert(await page.locator(selector).isDisabled(), `active game locks ${selector}`);
  }
  assert(await page.locator("#form-sections input, #form-sections select").evaluateAll((nodes) => nodes.every((node) => node.disabled)), "active game locks every rule control");
  await screenshot("rules-locked");
  await tab("devices");
  assert(await page.locator("#cal-start").isDisabled(), "active game locks calibration");
  await tab("lab");
  await page.locator("#lab-abort").click();
  await until(async () => (await view()).lab.phase === "GAME_OVER", "test game aborted");
  await tab("rules");
  await until(async () => !(await page.locator("#save-config").isDisabled()), "settings unlocked after game");

  assert.deepEqual(externalRequests, [], "runtime contacted external resources");
  assert.deepEqual(errors, [], "browser errors");
  assert.deepEqual(httpFailures.map((failure) => failure.status), [422, 422], "only intentional validation requests should fail");
  console.log(`PASS: bootstrap exchange, anchor/clean URL reload, guest rejection, 15 independent simulated devices, grid/list views, raw input, keyboard release on focus/device/visibility/SSE loss, repeat suppression and delayed press ordering, complete/cancel calibration, keyboard tabs, ${state.fields.length} settings, typed edits/save/reload, delayed and queued saves preserve newer edits, ordered save/preset/reset, delayed preset refresh, late SSE preserves confirmed configuration and updates diagnostics, edits and transport failures during save revision reads, stale validation, role-sum validation, presets, JSON export/import, active-game locks, three tabs sharing a stable backdrop and control palette while switching/scrolling, five viewport sizes, no overflow or external requests; ${out}`);
} catch (error) {
  if (page) await page.screenshot({ path: path.join(out, "failure.png"), fullPage: true }).catch(() => {});
  console.error("Browser diagnostics:", JSON.stringify({ errors, httpFailures, externalRequests }, null, 2));
  throw error;
} finally {
  if (page) {
    await page.evaluate(() => fetch("/api/shutdown", {
      method: "POST",
      headers: { "X-Mafia-Tab": sessionStorage.getItem("mafia-tab-token") },
      signal: AbortSignal.timeout(1500),
    })).catch(() => {});
  }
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
