import assert from "node:assert/strict";

// This is acceptance for the simulated developer screen, not the public game UI.
// Use the real HTTP fixture, persistence, SSE and audio; delay only transport.
export async function checkTimerAmendments({ page, view, command, until, screenshot, errors, abortTestGame }) {
  const editor = page.locator("#timer-amendments");
  const input = (key) => page.locator(`[data-timer="${key}"]`);
  const address = (lab) => ({ gameId: lab.gameId, context: lab.context, windowId: lab.window?.id || 0 });
  const requests = [];
  const observe = (request) => {
    if (new URL(request.url()).pathname !== "/api/commands") return;
    const body = request.postDataJSON();
    if (["testAdjustTimers", "testResume"].includes(body?.type)) requests.push(body);
  };
  const count = (type) => requests.filter((request) => request.type === type).length;
  const renderedRevision = async (revision, label) => until(async () =>
    Number((await page.locator("#lab-status").textContent()).match(/Ревизия: (\d+)/)?.[1]) >= revision, label);
  const openEditor = async () => {
    await editor.waitFor({ state: "visible" });
    if (!(await editor.locator("details").evaluate((element) => element.open)))
      await editor.locator("summary").click();
  };
  const watchAudio = async () => page.evaluate(() => {
    const originalPlay = HTMLMediaElement.prototype.play;
    window.__timerResumeAudio = 0;
    HTMLMediaElement.prototype.play = function (...args) {
      if ((this.currentSrc || this.src).includes("technical_resume")) {
        window.__timerResumeAudio++;
        window.__timerResumeRecording = this;
      }
      return originalPlay.apply(this, args);
    };
    window.__restoreTimerAudio = () => { HTMLMediaElement.prototype.play = originalPlay; };
  });
  const blockedResume = async (label) => {
    const before = count("testResume");
    const audio = await page.evaluate(() => window.__timerResumeAudio);
    await page.locator("#lab-resume").click();
    assert.match(await page.locator("#timer-amendment-status").textContent(), /сохран|сброс|дождитесь/i, label);
    assert.equal(count("testResume"), before, `${label}: no resume command`);
    assert.equal(await page.evaluate(() => window.__timerResumeAudio), audio, `${label}: no resume audio`);
    assert.equal((await view()).lab.execution, "PAUSED", label);
  };
  let releaseOutbound;
  let delayedRoute;
  page.on("request", observe);
  try {
    const originalConfig = (await view()).config;
    assert(await editor.isHidden(), "editor hidden before a game");
    await page.locator("#lab-start").click();
    await until(async () => (await view()).lab.phase === "DEAL", "timer test deal started");
    await renderedRevision((await view()).lab.revision, "new timer test game rendered");
    assert(await editor.isHidden(), "editor hidden while running");
    await page.locator("#lab-pause").click();
    await openEditor();
    await watchAudio();
    const initial = await view();
    const fields = initial.fields.filter((field) => field.path.startsWith("timers."));
    const settings = initial.lab.timerSettings;
    assert(fields.length > 0, "timer metadata available");
    assert.equal(await editor.locator("input[data-timer]").count(), fields.length);
    assert.deepEqual(settings.base, originalConfig.timers);
    assert.deepEqual(settings.effective, settings.base);
    assert.equal(settings.revision, initial.lab.revision);
    assert.equal(await page.locator("#timer-amendment-status").getAttribute("role"), "status");
    assert(settings.application.length > 0);
    assert.equal(await page.locator("#timer-amendment-application").textContent(), settings.application);
    for (const field of fields) {
      const key = field.path.slice("timers.".length);
      assert.equal(await input(key).getAttribute("type"), "number", key);
      assert.equal(await input(key).getAttribute("min"), String(field.min), key);
      assert.equal(await input(key).getAttribute("max"), String(field.max), key);
      assert.equal(await input(key).getAttribute("step"), "1", key);
      assert.equal(await input(key).inputValue(), String(settings.effective[key]), key);
    }
    const key = "roleCardAutoHideSec";
    const duration = settings.base[key] === 60 ? 61 : 60;
    const expected = { ...settings.effective, [key]: duration };
    await input(key).fill(String(duration));
    // An unmapped channel changes diagnostics and publishes an actual SSE view.
    // It cannot introduce a game action while testing draft preservation.
    await command("simulate", { index: 1, channel: "B17", down: true });
    await until(async () => (await page.locator("#sim-pressed").textContent()).includes("B17"), "SSE rendered during timer edit");
    assert.equal(await input(key).inputValue(), String(duration), "SSE preserves timer draft");
    await command("simulate", { index: 1, channel: "B17", down: false });
    await blockedResume("unsaved timer draft");
    await page.locator("#timer-amendment-discard").click();
    assert.equal(await input(key).inputValue(), String(settings.effective[key]));
    assert.deepEqual((await view()).lab.timerSettings.effective, settings.effective);

    const beforeInvalid = count("testAdjustTimers");
    await input(key).fill("4");
    await page.locator("#timer-amendment-save").click();
    assert(await input(key).evaluate((element) => element.validity.rangeUnderflow));
    assert.equal(count("testAdjustTimers"), beforeInvalid, "invalid form stays local");
    await input(key).fill(String(duration));

    // The server commits normally and SSE can arrive, but the command response
    // remains pending in the page until the user-facing controls are inspected.
    await page.evaluate(() => {
      const nativeFetch = window.fetch;
      let release;
      const gate = new Promise((resolve) => { release = resolve; });
      window.__timerSaveGate = { held: false, release };
      window.fetch = async (url, options = {}) => {
        const body = typeof options.body === "string" ? JSON.parse(options.body) : null;
        if (body?.type !== "testAdjustTimers") return nativeFetch(url, options);
        window.fetch = nativeFetch;
        const response = await nativeFetch(url, options);
        window.__timerSaveGate.held = true;
        await gate;
        return response;
      };
    });
    await page.locator("#timer-amendment-save").click();
    await page.waitForFunction(() => window.__timerSaveGate.held);
    assert.equal(await editor.locator("input[data-timer]:disabled").count(), fields.length);
    assert(await page.locator("#timer-amendment-save").isDisabled());
    assert(await page.locator("#timer-amendment-discard").isDisabled());
    await blockedResume("pending timer save");
    await page.locator("#timer-amendment-form").evaluate((form) => form.requestSubmit());
    assert.equal(count("testAdjustTimers"), beforeInvalid + 1, "pending save cannot be submitted twice");
    const sent = requests.find((request) => request.type === "testAdjustTimers");
    assert.deepEqual(sent.timers, expected, "send the complete effective timer object");
    assert.equal(sent.expectedRevision, settings.revision);
    for (const [name, value] of Object.entries(address(initial.lab))) assert.equal(sent[name], value, name);
    await page.evaluate(() => window.__timerSaveGate.release());
    await until(async () => /Поправки сохранены/.test(await page.locator("#timer-amendment-status").textContent()), "timer save acknowledged");
    assert.deepEqual((await view()).config, originalConfig, "match amendments do not edit next-game settings");
    assert.deepEqual((await view()).lab.timerSettings.base, settings.base, "base match timers are immutable");
    assert.deepEqual((await view()).lab.timerSettings.effective, expected);
    assert.match(await page.locator("#timer-amendment-summary").textContent(), new RegExp(`${settings.base[key]}\\s*→\\s*${duration}`));

    await page.reload();
    await page.locator('[data-tab="lab"]').click();
    await openEditor();
    await watchAudio();
    assert.equal(await input(key).inputValue(), String(duration), "saved timer survives reload");
    assert.deepEqual((await view()).lab.timerSettings.effective, expected);
    assert.deepEqual((await view()).lab.timerSettings.base, settings.base);
    assert.match(await page.locator("#timer-amendment-summary").textContent(), new RegExp(`${settings.base[key]}\\s*→\\s*${duration}`));
    await screenshot("timer-amendments-desktop");
    const beforePreview = count("testResume");
    await page.locator("#lab-resume").click();
    await page.waitForFunction(() => window.__timerResumeAudio > 0);
    assert(await page.evaluate(() => window.__timerResumeRecording.currentTime < window.__timerResumeRecording.duration));
    await input(key).fill(String(duration + 1));
    assert.match(await page.locator("#lab-audio-status").textContent(), /Таймеры изменены/);
    assert(await page.evaluate(() => window.__timerResumeRecording.paused && !window.__timerResumeRecording.getAttribute("src")), "editing cancels and releases the real resume recording");
    assert.equal(count("testResume"), beforePreview, "cancelled preview cannot resume");
    assert.equal((await view()).lab.execution, "PAUSED");
    await page.locator("#timer-amendment-discard").click();
    await page.locator("#lab-resume").click();
    await until(async () => (await view()).lab.execution === "RUNNING", "resume after saved timer change");
    await until(() => editor.isHidden(), "timer editor hidden after resume");
    await page.locator("#lab-name").fill("Поправки");
    await page.locator("#lab-name-form button").click();
    await until(async () => (await view()).lab.cardVisible, "open future card with saved duration");
    const card = (await view()).lab;
    assert.equal(card.cardDurationMs, duration * 1000);
    assert(card.cardRemainingMs > (duration - 5) * 1000 && card.cardRemainingMs <= duration * 1000);
    await renderedRevision(card.revision, "future card rendered before pause");
    await page.locator("#lab-pause").click();
    await openEditor();

    // Hold an outbound amendment while real commands replace its paused context.
    // The old draft must not apply to the new context even with a valid cookie.
    const oldPause = (await view()).lab;
    let captured;
    const outboundGate = new Promise((resolve) => { releaseOutbound = resolve; });
    delayedRoute = async (route) => {
      const body = route.request().postDataJSON();
      if (body?.type !== "testAdjustTimers" || captured) return route.continue();
      captured = body;
      await outboundGate;
      await route.continue().catch(() => {});
    };
    await page.route("**/api/commands", delayedRoute);
    await input(key).fill(String(duration + 5));
    await page.locator("#timer-amendment-save").click();
    await until(() => !!captured, "outbound timer amendment held");
    await command("testResume", address(oldPause));
    await command("testPause", address((await view()).lab));
    const nextPause = (await view()).lab;
    assert.notEqual(nextPause.context, oldPause.context);
    await renderedRevision(nextPause.revision, "new pause rendered before late amendment");
    await input(key).fill(String(duration + 10));
    const errorStart = errors.length;
    const lateResponse = page.waitForResponse((response) => response.url().endsWith("/api/commands") && response.request().postDataJSON()?.commandId === captured.commandId);
    releaseOutbound();
    const rejected = await lateResponse;
    assert.equal(rejected.status(), 400);
    assert.match(await rejected.text(), /партия или этап изменились/);
    await page.waitForTimeout(100);
    const expectedErrors = errors.splice(errorStart);
    assert(expectedErrors.length <= 1 && expectedErrors.every((message) => /^Failed to load resource:.*status of 400/.test(message)), JSON.stringify(expectedErrors));
    assert.equal((await view()).lab.context, nextPause.context);
    assert.equal((await view()).lab.execution, "PAUSED");
    assert.deepEqual((await view()).lab.timerSettings.effective, expected, "stale amendment did not apply");
    assert.equal(await input(key).inputValue(), String(duration + 10), "late response does not overwrite the new pause draft");
    assert.doesNotMatch(await page.locator("#timer-amendment-status").textContent(), /Поправки не подтверждены/, "late failure does not overwrite the new pause status");
    assert.equal(count("testAdjustTimers"), 2, "only the saved amendment and intentional stale attempt reached HTTP");
    await page.unroute("**/api/commands", delayedRoute);
    delayedRoute = null;
    await openEditor();
    if (await page.locator("#timer-amendment-discard").isEnabled())
      await page.locator("#timer-amendment-discard").click();
    const viewport = page.viewportSize();
    await page.setViewportSize({ width: 390, height: 844 });
    await screenshot("timer-amendments-mobile");
    await page.setViewportSize(viewport);
    await abortTestGame("timer acceptance game aborted");
    await until(() => editor.isHidden(), "timer editor hidden after game over");
    assert.deepEqual((await view()).config, originalConfig, "timer fixture leaves configuration unchanged");
    console.log(`Timer amendments: PASS (${fields.length} fields, dirty/pending guards, persistence, future card, stale context, mobile)`);
  } finally {
    releaseOutbound?.();
    if (delayedRoute) await page.unroute("**/api/commands", delayedRoute).catch(() => {});
    await page.evaluate(() => {
      window.__timerSaveGate?.release();
      window.__restoreTimerAudio?.();
    }).catch(() => {});
    page.off("request", observe);
  }
}
