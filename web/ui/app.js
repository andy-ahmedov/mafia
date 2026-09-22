import { AudioPlayer } from "./audio.mjs";
import { GameUI } from "./game-ui.mjs";
import { TimerEditor } from "./timer-editor.mjs";

const $ = (selector) => document.querySelector(selector);
let currentView;
let draft;
let dirty = false;
let draftVersion = 0;
let configCommandQueue = Promise.resolve();
let lastConfigRevision = -1;
let tabToken = sessionStorage.getItem("mafia-tab-token") || "";
let bootstrapToken = "";
let sessionBlocked = false;
let heartbeatTimer;
let streamController;
let lastLabContext = "";
let eventStreamID = 0;
let eventStreamConnected = false;
let lastEventActivity = 0;
let connectionNotice = "";
let resumeAddress;
const simulatedKeys = new Map();
let simulatedInputQueue = Promise.resolve();
const controlCommands = new Set([
  "testName",
  "testSkip",
  "testPause",
  "testResume",
  "testAbort",
  "testAdjustTimers",
]);
function controlAddress() {
  const lab = currentView?.lab;
  return {
    gameId: lab?.gameId || "",
    context: lab?.context || "",
    windowId: lab?.window?.id || 0,
  };
}
async function api(path, options = {}) {
  if (sessionBlocked) throw new Error("Эта вкладка не управляет приложением.");
  const response = await fetch(path, {
    ...options,
    headers: { ...options.headers, "X-Mafia-Tab": tabToken },
  });
  if (response.status === 401) requireSessionRecovery();
  if (sessionBlocked) throw new Error("Эта вкладка не управляет приложением.");
  return response;
}

function requireSessionRecovery() {
  if (sessionBlocked) return;
  const wasOwner = !!currentView;
  sessionBlocked = true;
  clearInterval(heartbeatTimer);
  streamController?.abort();
  eventStreamConnected = false;
  eventStreamID = 0;
  lastEventActivity = 0;
  tabToken = "";
  sessionStorage.removeItem("mafia-tab-token");
  voice.stop();
  simulatedKeys.clear();
  currentView = undefined;
  draft = undefined;
  dirty = false;
  draftVersion++;
  resumeAddress = undefined;
  lastLabContext = "";
  gameUI.render(null, null);
  timerEditor.render(null);
  gameUI.cache.clear();
  for (const id of ["lab", "device-list", "edge-list"]) $("#" + id).replaceChildren();
  for (const panel of document.querySelectorAll("main > .panel")) {
    panel.hidden = true;
    panel.inert = true;
  }
  for (const control of document.querySelectorAll("[data-tab], #shutdown")) control.disabled = true;
  $("#session-recovery").hidden = false;
  document.body.dataset.page = "recovery";
  $("#notice").textContent = wasOwner
    ? "Управление передано другой вкладке. Игровые данные здесь очищены."
    : "Нет управляющей сессии в этой вкладке.";
  $("#session-recovery-title").focus();
}

async function recoverSession() {
  if (!confirm("Передать управление этой вкладке? Текущая партия будет поставлена на паузу, а прежняя вкладка потеряет доступ.")) return;
  const button = $("#recover-control");
  button.disabled = true;
  $("#session-recovery-status").textContent = "Передаём управление…";
  try {
    const response = await fetch("/api/session/recover", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(bootstrapToken ? { token: bootstrapToken } : {}),
    });
    if (!response.ok) throw new Error((await response.text()).trim());
    tabToken = (await response.json()).tabToken;
    sessionStorage.setItem("mafia-tab-token", tabToken);
    bootstrapToken = "";
    history.replaceState(null, "", location.pathname + location.search);
    // Start once in a fresh document; do not duplicate controls or timers.
    location.reload();
  } catch (error) {
    $("#session-recovery-status").textContent = `Передача не выполнена: ${error.message}. Если приложение было перезапущено, откройте новую ссылку запуска.`;
    button.disabled = false;
  }
}

function heartbeat(
  screenReady = eventStreamConnected &&
    !document.hidden &&
    Date.now() - lastEventActivity <= 3000,
) {
  return api("/api/heartbeat", {
    method: "POST",
    keepalive: true,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ streamId: eventStreamID, screenReady }),
  });
}

function screenUnavailable() {
  if (sessionBlocked) return;
  releaseSimulatedKeys();
  voice.stop();
  gameUI.connection(true);
  if (eventStreamConnected) {
    eventStreamConnected = false;
    heartbeat(false).catch(() => {});
  }
}

function notice(message) {
  if (sessionBlocked) return;
  $("#notice").textContent = message;
}
const voice = new AudioPlayer({
  onFinished: async (cue) => {
    if (sessionBlocked) return;
    $("#lab-audio-status").classList.remove("error");
    if (cue.preview) {
      if (cue.purpose === "resume") {
        if (document.hidden || currentView?.lab?.execution !== "PAUSED") return;
        if (!timerEditor.canResume()) return;
        $("#lab-audio-status").textContent = "Продолжаем партию…";
        try {
          await command("testResume", resumeAddress);
        } catch (error) {
          notice(error.message);
        }
      } else if (cue.purpose === "pause") {
        $("#lab-audio-status").textContent = "Техническая пауза.";
      } else {
        $("#lab-audio-status").textContent =
          "Файл воспроизведён. Проверьте, что его слышно из колонок.";
      }
      return;
    }
    if (document.hidden) return;
    $("#lab-audio-status").textContent = "Голосовая реплика завершена.";
    try {
      await command("testCue", { windowId: cue.windowId, cueId: cue.id });
    } catch (error) {
      if (currentView?.lab?.cue?.id === cue.id) {
        notice(`Не удалось завершить озвучку: ${error.message}`);
        command("testPause").catch(() => {});
      }
    }
  },
  onError: (error, cue) => {
    if (sessionBlocked) return;
    $("#lab-audio-status").classList.add("error");
    $("#lab-audio-status").textContent =
      `Ошибка звука: ${error.message}. Партия не продолжится до успешного воспроизведения.`;
    if (!cue.preview && currentView?.lab?.cue?.id === cue.id)
      command("testPause").catch(() => {});
  },
});
function pathGet(object, path) {
  return path.split(".").reduce((value, key) => value?.[key], object);
}
function pathSet(object, path, value) {
  const parts = path.split(".");
  const last = parts.pop();
  const parent = parts.reduce((value, key) => value[key], object);
  parent[last] = value;
}
function option(value, label) {
  const node = document.createElement("option");
  node.value = value;
  node.textContent = label;
  return node;
}
const roleNames = {
  mafia: "Мафия",
  doctor: "Доктор",
  detective: "Комиссар",
  maniac: "Маньяк",
  don: "Дон",
};
const actionNames = { PREV: "◀", NEXT: "▶", CANCEL: "Назад", CONFIRM: "OK" };
function markDirty(label) {
  dirty = true;
  draftVersion++;
  $("#config-status").textContent = "Есть несохранённые изменения.";
  label.classList.remove("invalid");
  label.querySelector(".error")?.remove();
  updateDependencies();
}
function command(type, detail = {}, options = {}) {
  return api("/api/commands", {
    ...options,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      type,
      commandId: crypto.randomUUID(),
      ...(controlCommands.has(type) ? controlAddress() : {}),
      ...detail,
    }),
  }).then(async (response) => {
    if (!response.ok) {
      const body = await response.text();
      let detail;
      try {
        detail = JSON.parse(body);
      } catch {}
      const error = new Error(detail?.error || body.trim());
      error.issues = detail?.issues;
      throw error;
    }
    const result = await response.json();
    if (sessionBlocked) throw new Error("Эта вкладка не управляет приложением.");
    return result;
  });
}
function bind(id, event, callback) {
  $(id).addEventListener(event, callback);
}

function simulateButton(press, down) {
  // A release must follow its press even if the press response is delayed.
  const request = simulatedInputQueue.then(() =>
    command("simulate", { ...press, down }, { keepalive: !down }),
  );
  simulatedInputQueue = request.catch(() => {});
  return request;
}
function releaseSimulatedKey(key) {
  const press = simulatedKeys.get(key);
  if (!press) return;
  simulatedKeys.delete(key);
  simulateButton(press, false).catch((error) => notice(error.message));
}
function releaseSimulatedKeys() {
  for (const key of simulatedKeys.keys()) releaseSimulatedKey(key);
}

function renderFields(fields) {
  const container = $("#form-sections");
  container.replaceChildren();
  const links = $("#rule-links");
  links.replaceChildren();
  const sections = {
    "Основное": { kind: "basic", icon: "settings", description: "Базовые параметры вашей партии" },
    "Роли": { kind: "roles", icon: "players", description: "Укажите количество каждой роли в городе" },
    "Речи и голосование": { kind: "voting", icon: "microphone", description: "Порядок выступлений, право голоса и решение города" },
    "Дополнительные правила": { kind: "advanced", icon: "file", description: "Ночные действия, способности ролей и условия победы" },
    "Таймеры": { kind: "timers", icon: "clock", description: "Ритм вашей игры · все длительности в секундах" },
  };
  let sectionIndex = 0;
  for (const section of [...new Set(fields.map((field) => field.section))]) {
    const card = document.createElement("section");
    const metadata = sections[section] || { kind: "other", icon: "file", description: "Дополнительные параметры партии" };
    card.className = "card rule-section";
    card.dataset.ruleSection = metadata.kind;
    card.id = `rule-section-${sectionIndex++}`;
    const link = document.createElement("a");
    link.href = "#" + card.id;
    link.textContent = section;
    links.append(link);
    const heading = document.createElement("div");
    heading.className = "rule-section-heading";
    const icon = document.createElement("span");
    icon.className = `rule-icon rule-icon-${metadata.icon}`;
    icon.setAttribute("aria-hidden", "true");
    const title = document.createElement("h3");
    title.textContent = section;
    const description = document.createElement("p");
    description.textContent = metadata.description;
    heading.append(icon, title, description);
    card.append(heading);
    const grid = document.createElement("div");
    grid.className = "field-grid";
    for (const field of fields.filter((item) => item.section === section)) {
      const label = document.createElement(
        field.kind === "order" ? "div" : "label",
      );
      label.className = "field" + (field.kind === "bool" ? " check" : "");
      label.dataset.path = field.path;
      if (field.kind === "order") label.classList.add("field-order");
      if (field.kind === "nullableInt") label.classList.add("field-nullable");
      const caption = document.createElement("span");
      caption.textContent = field.label;
      caption.className = "field-caption";
      if (field.kind === "order") {
        const controls = document.createElement("div");
        controls.className = "order-controls";
        for (let i = 0; i < 5; i++) {
          const select = document.createElement("select");
          select.dataset.orderIndex = String(i);
          select.setAttribute("aria-label", `Ночная роль №${i + 1}`);
          for (const [key, name] of Object.entries(roleNames))
            select.append(option(key, name));
          select.addEventListener("change", () => {
            pathSet(
              draft,
              field.path,
              [...controls.querySelectorAll("select")].map(
                (node) => node.value,
              ),
            );
            markDirty(label);
          });
          controls.append(select);
        }
        label.append(caption, controls);
        const help = document.createElement("small");
        help.textContent = field.help;
        label.append(help);
        const dependency = document.createElement("small");
        dependency.className = "dependency";
        label.append(dependency);
        grid.append(label);
        continue;
      }
      let control;
      if (field.kind === "enum") {
        control = document.createElement("select");
        for (const choice of field.choices)
          control.append(option(choice.value, choice.label));
      } else if (field.kind === "bool") {
        control = document.createElement("input");
        control.type = "checkbox";
      } else {
        control = document.createElement("input");
        control.type = "number";
        if (field.kind === "nullableInt") control.placeholder = "Без лимита";
        if (field.kind === "int" || field.kind === "nullableInt") {
          control.min = field.min;
          control.max = field.max;
          control.step = "1";
        }
      }
      control.dataset.path = field.path;
      control.addEventListener(control.type === "number" ? "input" : "change", () => {
        let value =
          control.type === "checkbox" ? control.checked : control.value;
        if (field.kind === "int")
          value = control.value === "" ? null : Number(control.value);
        if (field.kind === "nullableInt")
          value = control.value === "" ? null : Number(control.value);
        pathSet(draft, field.path, value);
        markDirty(label);
      });
      label.append(caption, control);
      if (field.help || field.path === "day.speechesEnabled") {
        const help = document.createElement("small");
        help.textContent =
          field.path === "day.speechesEnabled"
            ? "В начале дня живые игроки по очереди высказывают своё мнение. Время — в таймерах."
            : field.help;
        label.append(help);
      }
      const dependency = document.createElement("small");
      dependency.className = "dependency";
      label.append(dependency);
      grid.append(label);
    }
    card.append(grid);
    container.append(card);
  }
  fillFields();
}
function fillFields() {
  for (const control of document.querySelectorAll(
    "#form-sections [data-path]",
  )) {
    if (!("value" in control)) continue;
    const value = pathGet(draft, control.dataset.path);
    if (control.type === "checkbox") control.checked = Boolean(value);
    else if (Array.isArray(value)) control.value = value.join(", ");
    else control.value = value ?? "";
  }
  for (const control of document.querySelectorAll("[data-order-index]"))
    control.value =
      draft.night.roleOrder[Number(control.dataset.orderIndex)] || "";
  updateDependencies();
}
function updateDependencies() {
  const total = Object.values(draft.roles).reduce(
    (sum, n) => sum + Number(n || 0),
    0,
  );
  const summary = $("#rules-summary");
  const metrics = [
    ["players", "Игроков", draft.playerCount],
    ["roles", "Ролей", `${total} из ${draft.playerCount}`],
    ["list", "Голосование", draft.voting.inputMode === "sequential" ? "по очереди" : "одновременно"],
    ["microphone", "Инд. речи", draft.day.speechesEnabled ? "вкл." : "выкл."],
  ];
  summary.replaceChildren();
  for (const [iconName, label, value] of metrics) {
    const metric = document.createElement("span");
    metric.className = "rules-metric";
    const icon = document.createElement("span");
    icon.className = `rule-icon rule-icon-${iconName}`;
    icon.setAttribute("aria-hidden", "true");
    const text = document.createElement("span");
    text.textContent = `${label}: `;
    const number = document.createElement("strong");
    number.textContent = value;
    text.append(number);
    metric.append(icon, text);
    if (iconName === "roles" && total !== draft.playerCount) {
      metric.classList.add("rules-metric-warning");
      metric.title = "Сумма ролей должна совпадать с числом игроков";
    }
    summary.append(metric);
  }

  for (const field of document.querySelectorAll(".field[data-path]")) {
    const path = field.dataset.path;
    let message = "";
    const role = path.split(".")[0];
    if (
      ["doctor", "detective", "kamikaze", "maniac", "don", "immortal"].includes(
        role,
      ) &&
      draft.roles[role] === 0
    )
      message = "Сейчас не применяется: роль не включена.";
    if (path === "mafia.donBreaksTie" && draft.roles.don === 0)
      message = "Сейчас не применяется: дон не включён.";
    if (
      path.startsWith("defense.") &&
      path !== "defense.enabled" &&
      !draft.defense.enabled
    )
      message = "Сейчас не применяется: оправдания выключены.";
    if (
      path.startsWith("farewell.") &&
      path !== "farewell.enabled" &&
      !draft.farewell.enabled
    )
      message = "Сейчас не применяется: последнее слово выключено.";
    if (
      path === "voting.minNominations" &&
      draft.voting.candidateSource !== "nominations"
    )
      message = "Сейчас не применяется: выдвижение выключено.";
    const timerConditions = {
      mafiaIntroductionSec: draft.start.mafiaIntroduction,
      daySpeechSec: draft.day.speechesEnabled,
      discussionSec: draft.day.discussionEnabled,
      nominationSec: draft.voting.candidateSource === "nominations",
      defenseSec: draft.defense.enabled && draft.defense.beforeInitialVote,
      runoffDefenseSec: draft.defense.enabled && draft.defense.beforeRunoff,
      runoffDiscussionSec: draft.voting.runoffDiscussionEnabled,
      farewellSec: draft.farewell.enabled,
      donActionSec: draft.don.checkEnabled && draft.roles.don > 0,
      donResultSec: draft.don.checkEnabled && draft.roles.don > 0,
    };
    if (path.startsWith("timers.")) {
      const key = path.slice(7);
      if (key in timerConditions && !timerConditions[key])
        message = "Сейчас не применяется: этап выключен.";
    }
    const node = field.querySelector(".dependency");
    if (node) {
      node.textContent = message;
      node.hidden = !message;
    }
  }
}
function renderPresets(presets) {
  const select = $("#presets");
  const previous = select.value;
  select.replaceChildren();
  for (const name of Object.keys(presets).sort((a, b) =>
    a.localeCompare(b, "ru"),
  ))
    select.append(option(name, name));
  if (presets[previous]) select.value = previous;
  else {
    const matching = Object.keys(presets).find(
      (name) => JSON.stringify(presets[name]) === JSON.stringify(draft),
    );
    if (matching) select.value = matching;
  }
}
function setupIcon(name) {
  const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  icon.classList.add("ui-icon");
  icon.setAttribute("aria-hidden", "true");
  const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
  use.setAttribute("href", `/ui/assets/setup-icons.svg#${name}`);
  icon.append(use);
  return icon;
}
function renderRawChannels(data) {
  const id = `sim-${String($("#sim-device").value).padStart(2, "0")}`;
  const pressed = data.devices.find((device) => device.connectionId === id)?.lastRaw || [];
  $("#sim-pressed").textContent = pressed.length ? pressed.join(", ") : "нет";
  for (const button of $("#sim-buttons").children)
    button.classList.toggle("is-pressed", pressed.includes(button.textContent));
}
function renderDiagnostics(data) {
  const supported = data.devices.filter((device) => device.supported);
  const configured = supported.filter((device) => device.profileId);
  const profiles = [...new Set(configured.map((device) => device.profileId))];
  $("#device-count").textContent = `(${data.devices.length})`;
  $("#device-total").textContent = String(data.devices.length);
  $("#device-supported").textContent = `Поддерживаются: ${supported.length}`;
  $("#device-profile").textContent = profiles.length === 1 ? profiles[0] : profiles.length ? `${profiles.length} разных` : "Не назначены";
  const status = $("#device-calibration");
  const calibrated = supported.length > 0 && configured.length === supported.length;
  status.textContent = data.fault ? "Ошибка ввода" : data.calibration ? "Назначение" : calibrated ? "Назначена" : "Не назначена";
  status.dataset.state = data.fault ? "warning" : data.calibration ? "active" : calibrated ? "ready" : "warning";
  $("#device-calibration-detail").textContent = data.fault ? "Проверьте подключение" : data.calibration ? `${data.calibration.done} из ${data.calibration.total} кнопок` : `С профилем: ${configured.length} из ${supported.length}`;
  $("#device-list-title").textContent = currentView.mode === "simulated" ? "Виртуальные пульты" : "Подключённые пульты";
  $("#device-health").textContent = data.fault ? "Ошибка источника ввода" : data.devices.length ? `${data.devices.length} подключено · ${supported.length} поддерживается` : "Ожидание устройств";
  $("#device-health").classList.toggle("warn", !!data.fault || !supported.length || supported.length !== data.devices.length);
  $("#fault").hidden = !data.fault;
  $("#fault").textContent = data.fault || "";
  $("#device-empty").hidden = data.devices.length > 0;
  const list = $("#device-list");
  list.replaceChildren();
  for (const d of data.devices) {
    const card = document.createElement("article");
    card.className = "device" + (d.lastRaw.length ? " is-active" : "");
    const emblem = document.createElement("span");
    emblem.className = "device-icon";
    emblem.append(setupIcon("remote"));
    const info = document.createElement("div");
    info.className = "device-info";
    const title = document.createElement("h3");
    title.textContent = d.label;
    const badge = document.createElement("span");
    badge.className = "badge" + (d.supported ? "" : " warn");
    badge.textContent = d.supported ? "Подключён · HID" : "Не поддерживается";
    const profile = document.createElement("p");
    profile.textContent = "Профиль: ";
    const profileName = document.createElement("span");
    profileName.className = "device-profile";
    profileName.textContent = d.profileId || "не назначен";
    profile.append(profileName);
    const raw = document.createElement("p");
    raw.className = "meta";
    raw.textContent = `Нажаты: ${d.lastRaw.length ? d.lastRaw.join(", ") : "ничего"}`;
    const meta = document.createElement("p");
    meta.className = "meta device-identity";
    meta.textContent = `${d.connectionId} · VID ${d.vendorId.toString(16).padStart(4, "0")} / PID ${d.productId.toString(16).padStart(4, "0")}`;
    info.append(title, badge, profile, raw, meta);
    if (d.reason) {
      const reason = document.createElement("p");
      reason.textContent = d.reason;
      info.append(reason);
    }
    card.append(emblem, info);
    list.append(card);
  }
  const calDevice = $("#cal-device");
  const old = calDevice.value;
  calDevice.replaceChildren();
  for (const d of supported)
    calDevice.append(option(d.connectionId, `${d.label} (${d.connectionId})`));
  if (supported.some((device) => device.connectionId === old))
    calDevice.value = old;
  $("#cal-progress").textContent = data.calibration
    ? `Нажмите ${actionNames[data.calibration.nextAction] || data.calibration.nextAction.replace("SEAT_", "№")} на ${data.calibration.connectionId}. Готово ${data.calibration.done} из ${data.calibration.total}. Перед следующей кнопкой отпустите предыдущую. ${data.calibration.message || ""}`
    : supported.length ? "Выберите источник и начните калибровку, чтобы изменить назначение кнопок." : "Подключите поддерживаемый пульт, чтобы назначить кнопки.";
  $("#cal-cancel").disabled = !data.calibration;
  const steps = $("#cal-steps");
  steps.hidden = !data.calibration;
  steps.replaceChildren();
  if (data.calibration) {
    const calibration = data.calibration;
    const actions = calibration.mode === "four" ? ["◀", "▶", "Назад", "OK"] : [...Array.from({ length: calibration.total - 2 }, (_, i) => String(i + 1)), "Назад", "OK"];
    actions.forEach((action, index) => {
      const step = document.createElement("span");
      step.className = "cal-step" + (index < calibration.done ? " done" : index === calibration.done ? " current" : "");
      step.textContent = `${index < calibration.done ? "✓ " : ""}${action}`;
      if (index === calibration.done) step.setAttribute("aria-current", "step");
      steps.append(step);
    });
  }
  const edges = $("#edge-list");
  edges.replaceChildren();
  if (!data.edges.length) {
    const empty = document.createElement("p");
    empty.className = "edge-empty";
    empty.textContent = "Пока тихо. Нажмите кнопку на пульте — здесь появится её сигнал.";
    edges.append(empty);
  }
  for (const e of [...data.edges].reverse()) {
    const row = document.createElement("div");
    row.className = "edge-row";
    const dot = document.createElement("span");
    dot.className = "edge-dot";
    dot.setAttribute("aria-hidden", "true");
    const source = document.createElement("span");
    source.className = "edge-source";
    source.textContent = e.connectionId;
    const channel = document.createElement("span");
    channel.className = "edge-channel";
    channel.textContent = `${e.channel}${e.action ? " → " + (actionNames[e.action] || e.action) : ""}`;
    const sequence = document.createElement("span");
    sequence.className = "edge-sequence";
    sequence.textContent = `#${e.sequence}`;
    row.append(dot, source, channel, sequence);
    edges.append(row);
  }
  renderRawChannels(data);
}
const gameUI = new GameUI({
  send: command,
  changed: async () => {
    const response = await api("/api/view");
    if (!response.ok) throw new Error("Не удалось обновить партию.");
    receive(await response.json());
  },
  notice,
});
const timerEditor = new TimerEditor({
  send: command,
  refresh: async () => {
    const response = await api("/api/view");
    if (!response.ok) throw new Error("Не удалось обновить поправки таймеров.");
    receive(await response.json());
  },
  onEdit: () => {
    if (voice.active?.preview && voice.active.purpose === "resume") {
      voice.stop();
      $("#lab-audio-status").textContent = "Таймеры изменены. Сохраните поправки и нажмите «Продолжить» снова.";
    }
  },
});
function renderLab(lab) {
  $("#lab-tab").hidden = !lab;
  timerEditor.render(lab, currentView.fields);
  if (!lab) {
    voice.stop();
    return;
  }
  voice.sync(document.hidden ? null : lab.cue);
  gameUI.render(lab, currentView.config);
}

function receive(view) {
  if (sessionBlocked) return;
  // SSE and explicit refresh requests may finish out of order. An older
  // snapshot must never interrupt narration or resurrect an earlier phase.
  if (
    view.lab?.gameId &&
    view.lab.gameId === currentView?.lab?.gameId &&
    view.lab.revision < currentView.lab.revision
  )
    return;
  // Settings and game/input state have independent revisions. Keep the latest
  // settings when an older config arrives with otherwise useful live data.
  if (currentView && view.configRevision < currentView.configRevision) {
    view = {
      ...view,
      config: currentView.config,
      presets: currentView.presets,
      configRevision: currentView.configRevision,
    };
  }
  currentView = view;
  $("#stage").textContent = view.stage;
  $("#mode").textContent =
    view.mode === "simulated" ? "СИМУЛЯЦИЯ ВВОДА" : "WINDOWS RAW INPUT";
  $("#sim-panel").hidden = view.mode !== "simulated";
  if (!draft || (view.configRevision !== lastConfigRevision && !dirty)) {
    draft = structuredClone(view.config);
    draftVersion++;
    renderFields(view.fields);
    renderPresets(view.presets);
    lastConfigRevision = view.configRevision;
  } else if (view.configRevision !== lastConfigRevision) {
    renderPresets(view.presets);
    lastConfigRevision = view.configRevision;
  }
  if (receive.inputRevision !== view.diagnostics.revision) {
    renderDiagnostics(view.diagnostics);
    receive.inputRevision = view.diagnostics.revision;
  }
  const locked = !!view.lab?.active && view.lab.phase !== "GAME_OVER";
  $("#rules-lock").hidden = !locked;
  for (const control of document.querySelectorAll(
    "#form-sections input,#form-sections select,#save-config,#load-preset,#reset-config,#import-config,#cal-start",
  ))
    control.disabled = locked;
  $("#cal-start").disabled = locked || !view.diagnostics.devices.some((device) => device.supported) || !!view.diagnostics.calibration;
  renderLab(view.lab);
}
function configCommand(type, detail) {
  // Keep saves, imports, presets and reset in the user's submission order.
  const request = configCommandQueue.then(() => command(type, detail));
  configCommandQueue = request.catch(() => {});
  return request;
}
async function saveConfig(value = draft) {
  const snapshot = structuredClone(value);
  const version = ++draftVersion;
  dirty = true;
  $("#config-status").textContent = "Сохраняем настройки…";
  let committed = false;
  try {
    await configCommand("saveConfig", { config: snapshot });
    committed = true;
    if (version !== draftVersion) return false;
    // The acknowledgement has no settings revision. Keep the draft dirty
    // until a read after the commit establishes which older SSE frames to ignore.
    const response = await api("/api/view");
    if (!response.ok) throw new Error("Не удалось обновить настройки.");
    const view = await response.json();
    if (version !== draftVersion) return false;
    // Game updates can overtake this read. Establish the settings revision
    // even when receive rejects its older game snapshot below.
    if (view.configRevision >= currentView.configRevision) {
      currentView = {
        ...currentView,
        config: view.config,
        presets: view.presets,
        configRevision: view.configRevision,
      };
    }
    receive(view);
    dirty = false;
    draft = snapshot;
    fillFields();
    $("#config-status").textContent = "Настройки сохранены.";
    document.querySelectorAll(".field.invalid").forEach((node) => {
      node.classList.remove("invalid");
      node.querySelector(".error")?.remove();
    });
    return true;
  } catch (error) {
    if (version !== draftVersion) return false;
    if (committed) {
      $("#config-status").textContent =
        `Настройки записаны, но не удалось подтвердить актуальную версию: ${error.message}`;
      return false;
    }
    document.querySelectorAll(".field.invalid").forEach((node) => {
      node.classList.remove("invalid");
      node.querySelector(".error")?.remove();
    });
    for (const issue of error.issues || []) {
      const node = [...document.querySelectorAll(".field")].find(
        (field) => field.dataset.path === issue.path,
      );
      if (node) {
        node.classList.add("invalid");
        const message = document.createElement("small");
        message.className = "error";
        message.textContent = issue.message;
        node.append(message);
      }
    }
    $("#config-status").textContent =
      `Ошибка сохранения: ${error.issues?.map((issue) => `${issue.path}: ${issue.message}`).join("; ") || error.message}`;
    return false;
  }
}
async function loadConfig(name) {
  const version = ++draftVersion;
  dirty = true;
  $("#config-status").textContent = "Загружаем настройки…";
  try {
    await configCommand("loadPreset", { name });
    const response = await api("/api/view");
    if (!response.ok) throw new Error("Не удалось обновить настройки.");
    const view = await response.json();
    // Edits made while either request was pending belong to a newer draft.
    if (version !== draftVersion) return false;
    dirty = false;
    draft = null;
    receive(view);
    $("#config-status").textContent = "Настройки сохранены.";
    return true;
  } catch (error) {
    if (version !== draftVersion) return false;
    $("#config-status").textContent = `Ошибка загрузки: ${error.message}`;
    throw error;
  }
}
async function refresh() {
  const response = await api("/api/view");
  if (!response.ok) throw new Error("Не удалось обновить экран.");
  draft = null;
  receive(await response.json());
}
function downloadConfig() {
  const blob = new Blob([JSON.stringify(draft, null, 2)], {
    type: "application/json",
  });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = "mafia-host-config.json";
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
function initControls() {
  bind("#shutdown", "click", async () => {
    if (!confirm("Завершить Mafia Host?")) return;
    try {
      const response = await api("/api/shutdown", { method: "POST" });
      if (!response.ok) throw new Error("Не удалось завершить приложение.");
      notice("Приложение завершает работу.");
    } catch (error) {
      notice(error.message);
    }
  });
  document.querySelector(".tabs").setAttribute("role", "tablist");
  document.querySelectorAll("[data-tab]").forEach((button) => {
    button.setAttribute("role", "tab");
    button.setAttribute("aria-controls", button.dataset.tab);
    button.id = button.id || `tab-${button.dataset.tab}`;
    const panel = $("#" + button.dataset.tab);
    panel.setAttribute("role", "tabpanel");
    panel.setAttribute("aria-labelledby", button.id);
    button.setAttribute(
      "aria-selected",
      String(button.classList.contains("selected")),
    );
    button.tabIndex = button.classList.contains("selected") ? 0 : -1;
    button.addEventListener("keydown", (event) => {
      const tabs = [...document.querySelectorAll("[data-tab]")].filter(
        (t) => !t.hidden,
      );
      const i = tabs.indexOf(button);
      const next = {
        ArrowRight: (i + 1) % tabs.length,
        ArrowLeft: (i + tabs.length - 1) % tabs.length,
        Home: 0,
        End: tabs.length - 1,
      }[event.key];
      if (next !== undefined) {
        event.preventDefault();
        tabs[next].focus();
        tabs[next].click();
      }
    });
    button.addEventListener("click", () => {
      document.body.dataset.page = button.dataset.tab;
      for (const tab of document.querySelectorAll("[data-tab]")) {
        tab.classList.toggle("selected", tab === button);
        tab.setAttribute("aria-selected", String(tab === button));
        tab.tabIndex = tab === button ? 0 : -1;
      }
      for (const panel of ["devices", "rules", "lab"])
        $("#" + panel).hidden = panel !== button.dataset.tab;
    });
  });
  bind("#device-layout", "change", (event) => {
    $("#device-list").dataset.layout = event.target.value;
  });
  bind("#sim-device", "change", () => {
    releaseSimulatedKeys();
    if (currentView) renderRawChannels(currentView.diagnostics);
  });
  for (let i = 5; i <= 15; i++)
    $("#cal-count").append(option(String(i), String(i)));
  $("#cal-count").value = "15";
  bind("#cal-mode", "change", () => {
    $("#cal-count-wrap").hidden = $("#cal-mode").value !== "numbers";
  });
  bind("#cal-start", "click", async () => {
    try {
      await command("startCalibration", {
        connectionId: $("#cal-device").value,
        mode: $("#cal-mode").value,
        count: Number($("#cal-count").value),
      });
      notice("Калибровка начата.");
    } catch (e) {
      notice(e.message);
    }
  });
  bind("#cal-cancel", "click", async () => {
    try {
      await command("cancelCalibration");
      notice("Калибровка отменена.");
    } catch (e) {
      notice(e.message);
    }
  });
  bind("#save-config", "click", () => saveConfig());
  bind("#load-preset", "click", async () => {
    if (
      dirty &&
      !confirm("Несохранённые изменения будут потеряны. Загрузить пресет?")
    )
      return;
    try {
      if (await loadConfig($("#presets").value)) notice("Пресет загружен.");
    } catch (e) {
      notice(e.message);
    }
  });
  bind("#save-preset", "click", async () => {
    if (dirty) {
      notice("Сначала сохраните настройки.");
      return;
    }
    try {
      await command("savePreset", { name: $("#preset-name").value });
      notice("Пресет сохранён.");
    } catch (e) {
      notice(e.message);
    }
  });
  bind("#export-config", "click", async () => {
    if (dirty && !(await saveConfig())) return;
    downloadConfig();
  });
  bind("#import-config", "change", async (event) => {
    const file = event.target.files?.[0];
    if (!file) return;
    try {
      const imported = JSON.parse(await file.text());
      await saveConfig(imported);
    } catch (e) {
      notice(`Импорт: ${e.message}`);
    }
    event.target.value = "";
  });
  bind("#reset-config", "click", async () => {
    if (!confirm("Восстановить значения по умолчанию?")) return;
    try {
      if (await loadConfig("Домашняя, 7"))
        notice("Значения по умолчанию восстановлены.");
    } catch (e) {
      notice(e.message);
    }
  });
  const simSelect = $("#sim-device");
  for (let i = 1; i <= 15; i++)
    simSelect.append(option(String(i), `P${String(i).padStart(2, "0")}`));
  const buttons = $("#sim-buttons");
  for (let i = 1; i <= 17; i++) {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = `B${i}`;
    button.addEventListener("click", async () => {
      await tap(`B${i}`);
    });
    buttons.append(button);
  }
  const labCommand = async (type, detail = {}) => {
    try {
      await command(type, detail);
      return true;
    } catch (error) {
      notice(error.message);
      return false;
    }
  };
  bind("#lab-start", "click", () => labCommand("startTestGame"));
  bind("#lab-pause", "click", async () => {
    voice.stop();
    if (await labCommand("testPause")) {
      if (!document.hidden && currentView?.lab?.pauseClip)
        voice.preview(currentView.lab.pauseClip, "pause");
    } else {
      refresh().catch((error) => notice(error.message));
    }
  });
  bind("#lab-resume", "click", () => {
    if (!timerEditor.canResume()) return;
    if (currentView?.lab?.resumeClip) {
      if (voice.active?.preview && voice.active.purpose === "resume") return;
      // Keep the address selected before narration, even if the view changes
      // while the preview is playing. A late preview cannot resume a new pause.
      resumeAddress = controlAddress();
      $("#lab-audio-status").textContent = "Звучит объявление о продолжении…";
      voice.preview(currentView.lab.resumeClip, "resume");
    }
  });
  bind("#lab-abort", "click", () => {
    if (confirm("Прервать текущую тестовую партию?")) labCommand("testAbort");
  });
  bind("#lab-sound-check", "click", () => {
    if (currentView?.lab?.soundCheck) {
      $("#lab-audio-status").textContent = "Воспроизводится проверочная фраза…";
      voice.preview(currentView.lab.soundCheck);
    }
  });
  bind("#lab-skip", "click", () => labCommand("testSkip"));
  bind("#lab-name-form", "submit", (event) => {
    event.preventDefault();
    const name = $("#lab-name").value;
    labCommand("testName", { name }).then((ok) => {
      if (ok) $("#lab-name").value = "";
    });
  });
  const keys = {
    ArrowLeft: "B1",
    ArrowRight: "B2",
    Backspace: "B3",
    Enter: "B4",
  };
  const simPanel = $("#sim-panel");
  simPanel.tabIndex = 0;
  simPanel.addEventListener("keydown", (event) => {
    if (["INPUT", "SELECT", "BUTTON"].includes(event.target.tagName)) return;
    const channel = keys[event.key];
    if (!channel) return;
    event.preventDefault();
    if (event.repeat || simulatedKeys.has(event.key) || document.hidden || !eventStreamConnected) return;
    const press = { index: Number(simSelect.value), channel };
    simulatedKeys.set(event.key, press);
    simulateButton(press, true).catch((error) => notice(error.message));
  });
  document.addEventListener("keyup", (event) => {
    if (!simulatedKeys.has(event.key)) return;
    event.preventDefault();
    releaseSimulatedKey(event.key);
  });
  simPanel.addEventListener("focusout", (event) => {
    if (!simPanel.contains(event.relatedTarget)) releaseSimulatedKeys();
  });
  window.addEventListener("blur", releaseSimulatedKeys);
  window.addEventListener("pagehide", releaseSimulatedKeys);
}
async function tap(
  channel,
  index = Number($("#sim-device").value),
  prepareMs = 0,
) {
  try {
    if (prepareMs)
      await new Promise((resolve) => setTimeout(resolve, prepareMs));
    await simulateButton({ index, channel }, true);
    await new Promise((resolve) => setTimeout(resolve, 80));
    await simulateButton({ index, channel }, false);
  } catch (e) {
    notice(e.message);
  }
}
async function start() {
  bind("#recover-control", "click", recoverSession);
  initControls();
  const bootstrap = location.hash.slice(1);
  // The server issues 32 random bytes as lowercase hex; navigation anchors
  // are not credentials and must reuse the existing tab session.
  if (/^[0-9a-f]{64}$/.test(bootstrap)) {
    bootstrapToken = bootstrap;
    const response = await fetch("/api/session", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ token: bootstrap }),
    });
    if (response.status === 409) {
      requireSessionRecovery();
      return;
    }
    history.replaceState(null, "", location.pathname);
    if (!response.ok) throw new Error((await response.text()).trim());
    tabToken = (await response.json()).tabToken;
    sessionStorage.setItem("mafia-tab-token", tabToken);
    bootstrapToken = "";
  }
  const response = await api("/api/view");
  if (!response.ok)
    throw new Error("Нет управляющей сессии. Запустите приложение снова.");
  receive(await response.json());
  const anchor = document.getElementById(location.hash.slice(1));
  const panel = anchor?.closest(".panel");
  const anchorTab = panel && document.querySelector(`[data-tab="${panel.id}"]`);
  if (anchorTab && !anchorTab.hidden) {
    anchorTab.click();
    anchor.scrollIntoView();
  } else if (currentView.lab) {
    $("#lab-tab").click();
  }
  streamEvents();
  heartbeatTimer = setInterval(() => {
    if (eventStreamConnected && Date.now() - lastEventActivity > 3000)
      screenUnavailable();
    heartbeat().catch(() => {});
  }, 1000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) return;
    screenUnavailable();
    heartbeat(false).catch(() => {});
  });
}
async function streamEvents() {
  while (!sessionBlocked) {
    try {
      streamController = new AbortController();
      const response = await api("/api/events", { signal: streamController.signal });
      if (!response.ok) throw new Error(`SSE: ${response.status}`);
      eventStreamID = Number(response.headers.get("X-Mafia-Stream"));
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      while (!sessionBlocked) {
        const { value, done } = await reader.read();
        if (sessionBlocked) return;
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let cut;
        while ((cut = buffer.indexOf("\n\n")) >= 0) {
          const chunk = buffer.slice(0, cut);
          buffer = buffer.slice(cut + 2);
          lastEventActivity = Date.now();
          eventStreamConnected = true;
          if (connectionNotice) {
            if ($("#notice").textContent === connectionNotice) notice("");
            connectionNotice = "";
          }
          const line = chunk
            .split("\n")
            .find((part) => part.startsWith("data: "));
          if (line) receive(JSON.parse(line.slice(6)));
        }
      }
      if (sessionBlocked) return;
      screenUnavailable();
      connectionNotice = "Соединение с приложением прервано. Переподключение…";
      notice(connectionNotice);
    } catch (error) {
      if (sessionBlocked) return;
      screenUnavailable();
      connectionNotice = `Соединение: ${error.message}. Повтор…`;
      notice(connectionNotice);
    }
    await new Promise((resolve) => setTimeout(resolve, 1000));
  }
}
start().catch((error) => notice(error.message));
