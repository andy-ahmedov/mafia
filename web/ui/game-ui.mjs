import { roles, roleCard } from "./roles.mjs";
const $ = (s) => document.querySelector(s);
export const phases = {
  DEAL: "Раздача ролей",
  READY: "Готовность",
  GAME_START: "Игра начинается",
  INTRO_MORNING: "Ознакомительная ночь завершена",
  INTRO_NIGHT: "Знакомство мафии",
  DAY_SPEECHES: "Индивидуальные речи",
  DAY_DISCUSSION: "Общее обсуждение",
  DAY_NOMINATIONS: "Выдвижение",
  DAY_DEFENSE: "Оправдательные речи",
  DAY_VOTE: "Голосование",
  VOTE_FEEDBACK: "Принятые голоса и пропуски",
  NOMINATION_FEEDBACK: "Итог выдвижения",
  DAY_RUNOFF_DISCUSSION: "Обсуждение ничьей",
  DAY_RESULT: "Итог голосования",
  NIGHT_SLEEP: "Город засыпает",
  NIGHT_ROLE_ACTION: "Ночное действие",
  NIGHT_ROLE_RESULT: "Результат проверки",
  NIGHT_ROLE_SLEEP: "Роль засыпает",
  MORNING_RESULT: "Город просыпается",
  KAMIKAZE_ACTION: "Ответ камикадзе",
  FAREWELL: "Последнее слово",
  OUTCOME_ANNOUNCEMENT: "Итог этапа",
  GAME_OVER: "Игра окончена",
};
const results = {
  mafia: "Мафия",
  not_mafia: "Не мафия",
  city: "Город",
  maniac: "Маньяк",
  detective: "Комиссар",
  not_detective: "Не комиссар",
  not_performed: "Проверка не выполнена",
};
const outcomes = {
  city: "Победа города",
  mafia: "Победа мафии",
  maniac: "Победа маньяка",
  draw_all_dead: "Ничья: все выбыли",
  draw_max_days: "Ничья: предел дней",
  aborted: "Тест прерван",
};
const help = {
  GAME_START: [
    "Приготовьтесь к игре",
    "После объявления начала игры — пауза 7 секунд. Дальнейший порядок зависит от правил старта.",
  ],
  INTRO_MORNING: [
    "Город просыпается",
    "Знакомство мафии завершено. Откройте глаза и слушайте объявление следующего этапа.",
  ],
  DEAL: [
    "Всё начинается с роли",
    "Введите имя, посмотрите доставшуюся карту и подтвердите ознакомление. Затем очередь перейдёт следующему игроку.",
  ],
  READY: [
    "Город почти готов",
    "Каждый участник подтверждает готовность своим пультом. Когда все готовы, партия продолжится автоматически.",
  ],
  DAY_SPEECHES: [
    "Время высказаться",
    "Живые игроки по очереди получают время для своей речи. После круга начнётся общее обсуждение, если оно включено.",
  ],
  DAY_DISCUSSION: [
    "Слушайте внимательнее",
    "Общее время для разговора: обсуждайте подозрения и наблюдения. Здесь не нужно выбирать цель на пульте.",
  ],
  DAY_NOMINATIONS: [
    "Кого вы подозреваете?",
    "Выдвиньте игрока в кандидаты. Это ещё не голосование: выбирайте номер и отдельно подтверждайте решение.",
  ],
  DAY_VOTE: [
    "Каждый голос имеет вес",
    "Выберите допустимого кандидата и подтвердите решение. Пропуск доступен только тогда, когда его разрешают правила.",
  ],
  INTRO_NIGHT: [
    "Знакомство команды",
    "Мафия знакомится. Дождитесь окончания этапа. Выбор цели сейчас не требуется.",
  ],
  DAY_DEFENSE: [
    "Право на ответ",
    "Сейчас говорит кандидат. Остальные слушают; голосование начнётся после предусмотренных правилом речей.",
  ],
  GAME_OVER: [
    "История завершена",
    "Роли раскрыты. Можно изменить правила и создать следующую тестовую партию.",
  ],
};
function node(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = text;
  return n;
}
function text(id, value) {
  const n = $(id);
  if (n.textContent !== value) n.textContent = value;
}
export function decisionLabel(p) {
  if (p.decision) {
    return (
      {
        confirmed: "Подтвердил",
        pass: "Пропустил",
        timeout_no_vote: "Время истекло",
        no_legal_target: "Нет допустимой цели",
      }[p.decision.reason] || "Решение принято"
    );
  }
  if (p.draft !== undefined)
    return p.draft === 0
      ? "Выбран пропуск · не подтверждён"
      : "Цель выбрана · подтвердите";
  return p.active ? "Ещё не выбрал" : "Сейчас не участвует";
}
export function clockText(ms) {
  const sec = Math.max(0, Math.ceil(ms / 1000));
  return `${Math.floor(sec / 60)
    .toString()
    .padStart(2, "0")}:${(sec % 60).toString().padStart(2, "0")}`;
}
export class GameUI {
  constructor({ send, changed, notice }) {
    this.send = send;
    this.changed = changed;
    this.notice = notice;
    this.lab = null;
    this.selected = 0;
    this.pending = false;
    this.stale = false;
    this.cache = new Map();
    $("#lab-sim-device").addEventListener("change", (e) => {
      this.selected = Number(e.target.value);
      this.renderRemote();
    });
    const controls = {
      "remote-confirm": "confirm",
      "remote-pass": "pass",
      "remote-clear": "clear",
      "remote-ready": "ready",
      "remote-finish": "finish",
      "deal-confirm": "confirm",
      "deal-reveal": "reveal",
    };
    for (const [id, action] of Object.entries(controls))
      $("#" + id).addEventListener("click", () =>
        this.act(
          action,
          0,
          id.startsWith("deal-") ? this.lab?.dealSeat : this.selected,
        ),
      );
    setInterval(() => this.renderClock(), 200);
  }
  cached(key, value, render) {
    const v = JSON.stringify(value);
    if (this.cache.get(key) !== v) {
      this.cache.set(key, v);
      render();
    }
  }
  async act(action, target = 0, seat = this.selected) {
    if (this.pending || this.stale || !this.lab || document.hidden) return;
    const context = this.lab.context;
    this.pending = true;
    this.renderRemote();
    this.renderDeal();
    try {
      await this.send("testInput", {
        connectionId: `sim-${String(seat).padStart(2, "0")}`,
        context,
        action,
        target,
      });
      await this.changed();
    } catch (e) {
      this.notice(e.message);
    } finally {
      this.pending = false;
      this.renderRemote();
      this.renderDeal();
    }
  }
  connection(stale) {
    this.stale = stale;
    $("#lab-connection").hidden = !stale;
    if (stale) {
      for (const id of ["lab-start", "lab-pause", "lab-resume", "lab-abort", "lab-skip"])
        $("#" + id).disabled = true;
      this.renderRemote();
      this.renderDeal();
    }
    this.renderClock();
  }
  render(lab, config) {
    this.lab = lab;
    this.config = config;
    this.receivedAt = performance.now();
    this.stale = false;
    $("#lab-connection").hidden = true;
    if (!lab) return;
    const running = lab.execution === "RUNNING";
    const w = lab.window;
    const title = !lab.active
      ? "Город ждёт"
      : lab.phase === "GAME_OVER"
        ? outcomes[lab.outcome] || "Игра окончена"
        : phases[lab.phase] || "Следующий этап";
    text("#lab-title", title);
    text(
      "#lab-day",
      lab.active ? `День ${lab.day} · Ночь ${lab.night}` : "Новая история",
    );
    text(
      "#lab-eyebrow",
      !lab.active
        ? "НАЧНИТЕ С ПРАВИЛ"
        : lab.phase === "DEAL"
          ? `КАРТОЧКА ${lab.dealSeat} / ${lab.players.length}`
          : lab.phase === "READY"
            ? `ГОТОВЫ ${lab.players.filter((p) => p.ready).length} / ${lab.players.length}`
            : "ТЕКУЩИЙ ЭТАП",
    );
    const actor =
      lab.phase === "DEAL"
        ? lab.players.find((p) => p.seat === lab.dealSeat)
        : lab.players.find((p) => p.seat === w?.actor);
    text(
      "#lab-actor",
      actor
        ? `Игрок №${actor.seat}${actor.name ? " — " + actor.name : ""}`
        : w?.role
          ? roles[w.role]?.name || "Ночной этап"
          : lab.phase === "READY"
            ? "Подтвердите готовность каждого участника"
            : lab.active
              ? "Внимание всему городу"
              : "У каждого будет своя роль",
    );
    const [heading, description] =
      help[lab.phase] ||
      (w?.role
        ? [
            roles[w.role]?.name || "Ночь",
            roles[w.role]?.text || "Следуйте объявлению ведущего.",
          ]
        : [
            "Следуйте объявлению",
            "Программа ведёт этап по сохранённым правилам. Дождитесь инструкции или окончания таймера.",
          ]);
    text("#lab-help-title", lab.active ? heading : "Всё начинается с роли");
    text(
      "#lab-help",
      lab.active
        ? description
        : "Настройте состав и правила, проверьте звук и создайте партию. Здесь вы можете сыграть за каждого участника и проверить весь сценарий.",
    );
    text(
      "#lab-instruction",
      !lab.active
        ? "Проверьте правила и звук, затем создайте тестовую партию."
        : !running
          ? "Партия остановлена. Для продолжения используйте кнопку «Продолжить»."
          : w?.status === "announcing"
            ? "Слушайте объявление. Управление откроется после окончания реплики."
            : lab.phase === "DEAL"
              ? "Посмотрите свою карту и подтвердите ознакомление."
              : lab.phase === "READY"
                ? "Выбирайте участников в пульте и нажимайте «Готов»."
                : w?.candidates?.length
                  ? "Выберите номер игрока и подтвердите решение на пульте."
                  : "Сейчас достаточно дождаться окончания этапа.",
    );
    const state = !lab.active
      ? "Ожидание партии"
      : lab.phase === "GAME_OVER"
        ? "Партия завершена"
        : !running
          ? lab.execution === "PAUSED"
            ? "Ⅱ На паузе"
            : "Безопасная остановка"
          : w?.status === "announcing"
            ? "♫ Идёт объявление"
            : lab.phase === "DEAL"
              ? "Ознакомление с ролью"
              : lab.phase === "READY"
                ? "Ожидается готовность"
                : lab.players.some((p) => p.controls.actions.includes("select"))
                  ? "● Принимается выбор"
                  : "● Идёт этап";
    text("#lab-state", state);
    $("#lab-state").className = "status-pill " + (running ? "positive" : "");
    text(
      "#lab-audio-signal",
      w?.status === "announcing" && running
        ? "Таймер ждёт окончания реплики"
        : lab.phase === "DEAL"
          ? "Карточка скрывается автоматически"
          : running
            ? "Следуйте инструкции этапа"
            : "",
    );
    text(
      "#lab-status",
      `Режим: симуляция\nМатч: ${lab.gameId || "—"}\nРевизия: ${lab.revision}\nСостояние: ${lab.execution || "—"}\nОкно: ${w?.id || "—"}`,
    );
    $("#lab-start").disabled = lab.active && lab.phase !== "GAME_OVER";
    $("#lab-pause").disabled =
      !lab.active || !running || lab.phase === "GAME_OVER";
    $("#lab-resume").disabled = lab.execution !== "PAUSED";
    $("#lab-skip").disabled = !running || w?.status !== "active";
    $("#lab-abort").disabled =
      !lab.active ||
      lab.phase === "GAME_OVER" ||
      lab.execution === "SAFETY_STOP";
    $("#lab-sound-check").disabled =
      lab.active && running && lab.phase !== "GAME_OVER";
    $("#lab-clock-controls").hidden = !running || w?.status !== "active";
    const fault =
      lab.fault ||
      (lab.execution === "SAFETY_STOP"
        ? "Безопасная остановка. Действия недоступны. Перезапустите приложение с тем же каталогом данных для загрузки сохранённой партии."
        : "");
    $("#lab-fault").hidden = !fault;
    text("#lab-fault", fault);
    const key = `${lab.gameId}/${lab.phase}/${lab.dealSeat}/${w?.id || ""}`;
    if (key !== this.context) {
      this.context = key;
      this.selected =
        actor?.seat ||
        (lab.phase === "READY"
          ? lab.players.find((p) => !p.ready)?.seat
          : null) ||
        w?.actors?.find((seat) => !w.decisions?.[seat]) ||
        this.selected ||
        1;
    }
    if (
      lab.phase === "READY" &&
      lab.players.find((p) => p.seat === this.selected)?.ready
    )
      this.selected = lab.players.find((p) => !p.ready)?.seat || this.selected;
    this.renderPlayers();
    this.renderDeal();
    this.renderRemote();
    this.renderClock();
    this.renderCatalog();
  }
  renderClock() {
    const l = this.lab;
    if (!l) return;
    const deal = l.phase === "DEAL" && l.cardVisible;
    const active = l.execution === "RUNNING" && !this.stale && !document.hidden;
    const counting = active && (deal || l.window?.status === "active");
    let ms = deal ? l.cardRemainingMs : l.window?.remainingMs;
    const duration = deal ? l.cardDurationMs : l.window?.durationMs;
    if (counting) ms = Math.max(0, ms - (performance.now() - this.receivedAt));
    text("#lab-time", ms === undefined || ms === null ? "—" : clockText(ms));
    text(
      "#lab-time-label",
      this.stale
        ? "Нет связи"
        : l.execution === "PAUSED"
          ? "На паузе"
          : deal
            ? "До скрытия"
            : l.window?.status === "announcing"
              ? "После объявления"
              : counting
                ? "Осталось"
                : "Ожидание",
    );
    $("#timer-progress").setAttribute(
      "stroke-dasharray",
      `${duration ? Math.min(100, Math.max(0, (ms / duration) * 100)) : 0} 100`,
    );
  }
  renderPlayers() {
    const l = this.lab;
    $("#players-section").hidden = l.phase === "DEAL";
    text(
      "#lab-player-count",
      `(${l.players.length || this.config?.playerCount || 0})`,
    );
    this.cached(
      "players",
      [l.players, l.phase, this.config?.playerCount],
      () => {
        const list = $("#lab-players");
        list.replaceChildren();
        if (!l.players.length) {
          const empty = node("div", "empty-table");
          empty.append(
            node("span", "empty-symbol", "◇"),
            node("h3", "", "Места ещё свободны"),
            node(
              "p",
              "muted",
              `Создайте партию на ${this.config?.playerCount || 5} игроков — здесь появятся их роли и решения.`,
            ),
          );
          list.append(empty);
          return;
        }
        for (const p of l.players) {
          const item = node(
            "article",
            `player-tile surface${p.active ? " active" : ""}${!p.alive ? " eliminated" : ""}`,
          );
          item.dataset.seat = p.seat;
          const top = node("div", "player-top");
          top.append(roleCard(p.role));
          const info = node("div", "player-info");
          info.append(
            node("h3", "", `№${p.seat} — ${p.name || "Без имени"}`),
            node(
              "span",
              `role-badge ${roles[p.role]?.color || ""}`,
              roles[p.role]?.name || "Роль скрыта",
            ),
            node("p", "life", p.alive ? "● Жив" : "○ Выбыл"),
          );
          top.append(info);
          item.append(top);
          const label =
            l.phase === "READY"
              ? p.ready
                ? "Готов"
                : "Ждём готовности"
              : l.phase === "GAME_OVER"
                ? "Партия завершена"
                : decisionLabel(p);
          item.append(
            node(
              "div",
              `decision ${p.decision?.reason === "confirmed" || (p.ready && l.phase === "READY") ? "accepted" : p.decision ? "resolved" : p.active ? "choosing" : ""}`,
              label,
            ),
          );
          const target = p.decision?.target || p.draft;
          const targetPlayer = l.players.find((x) => x.seat === target);
          item.append(
            node(
              "p",
              "target",
              target
                ? `Цель: №${target} — ${targetPlayer?.name || "Игрок"}`
                : p.decision?.reason === "pass"
                  ? "Пропуск зафиксирован"
                  : p.decision?.reason === "timeout_no_vote"
                    ? "Подтверждение не получено"
                    : "— Цель не выбрана",
            ),
          );
          if (p.result)
            item.append(
              node(
                "p",
                "check-result",
                `Проверка: ${results[p.result] || p.result}`,
              ),
            );
          list.append(item);
        }
      },
    );
  }
  renderDeal() {
    const l = this.lab;
    if (!l) return;
    const showing = l.phase === "DEAL";
    $("#lab-deal").hidden = !showing;
    if (!showing) return;
    const p = l.players.find((p) => p.seat === l.dealSeat);
    if (!p) return;
    const visible =
      l.cardVisible &&
      l.execution === "RUNNING" &&
      !this.stale &&
      !document.hidden;
    this.cached("card", visible ? l.cardRole : "back", () =>
      $("#lab-card").replaceChildren(
        roleCard(visible ? l.cardRole : null, "large"),
      ),
    );
    text(
      "#lab-deal-title",
      visible
        ? roles[l.cardRole]?.name || "Ваша роль"
        : p.name
          ? "Карточка скрыта"
          : "Представьтесь городу",
    );
    text(
      "#lab-role-description",
      visible
        ? roles[l.cardRole]?.text || ""
        : p.name
          ? "Имя и роль сохранены. Откройте карту снова, чтобы подтвердить ознакомление."
          : "Каждому участнику достанется своя роль. Сначала запишите имя текущего игрока.",
    );
    text(
      "#lab-deal-help",
      `Игрок ${l.dealSeat} из ${l.players.length}${p.name ? " · " + p.name : ""}`,
    );
    $("#lab-name-form").hidden = !!p.name || l.execution !== "RUNNING";
    $("#lab-name-form").querySelectorAll("input, button").forEach((node) => {
      node.disabled = this.stale;
    });
    text("#lab-name-label", `Имя игрока №${p.seat}`);
    $("#deal-confirm").hidden = !p.name;
    $("#deal-reveal").hidden = !p.name;
    $("#deal-confirm").disabled =
      this.pending ||
      this.stale ||
      !p.controls.actions.includes("confirm") ||
      !visible;
    $("#deal-reveal").disabled =
      this.pending ||
      this.stale ||
      !p.controls.actions.includes("reveal") ||
      document.hidden;
    this.cached("deal-queue", [l.players, l.cardVisible], () => {
      const list = $("#lab-deal-players");
      list.replaceChildren();
      for (const player of l.players) {
        const row = node(
          "div",
          `queue-player surface${player.active ? " active" : ""}`,
        );
        row.append(roleCard(player.role));
        const info = node("div");
        info.append(
          node(
            "strong",
            "",
            `№${player.seat} — ${player.name || "Имя не записано"}`,
          ),
          node(
            "p",
            player.cardConfirmed ? "positive" : "muted",
            player.cardConfirmed
              ? "✓ Роль подтверждена"
              : player.active
                ? l.cardVisible
                  ? "Просматривает роль"
                  : "Текущий игрок"
                : "Ожидает очереди",
          ),
        );
        row.append(info);
        list.append(row);
      }
    });
  }
  renderRemote() {
    const l = this.lab;
    if (!l) return;
    const show = l.active && !["DEAL", "GAME_OVER"].includes(l.phase);
    $("#lab-sim-panel").hidden = !show;
    if (!show) return;
    this.cached(
      "remote-options",
      l.players.map((p) => [p.seat, p.name]),
      () => {
        const select = $("#lab-sim-device");
        select.replaceChildren();
        for (const p of l.players) {
          const opt = node("option", "", `№${p.seat} — ${p.name}`);
          opt.value = p.seat;
          select.append(opt);
        }
      },
    );
    $("#lab-sim-device").value = String(this.selected);
    const p = l.players.find((p) => p.seat === this.selected);
    if (!p) return;
    text(
      "#remote-player",
      `Пульт игрока №${p.seat} — ${p.name} · ${roles[p.role]?.name || "Роль скрыта"}`,
    );
    const blocked = this.pending || this.stale || document.hidden;
    const actions = p.controls.actions;
    this.cached(
      "numbers",
      l.players.map((p) => p.seat),
      () => {
        const list = $("#lab-sim-buttons");
        list.replaceChildren();
        for (const player of l.players) {
          const b = node("button", "number-button", String(player.seat));
          b.type = "button";
          b.dataset.target = player.seat;
          b.addEventListener("click", () => this.act("select", player.seat));
          list.append(b);
        }
      },
    );
    $("#lab-sim-buttons").dataset.remainder = l.players.length % 4;
    for (const b of $("#lab-sim-buttons").children) {
      const target = Number(b.dataset.target);
      const allowed =
        actions.includes("select") && p.controls.targets.includes(target);
      b.disabled = blocked || !allowed;
      b.setAttribute("aria-pressed", String(p.draft === target));
      b.classList.toggle("selected", p.draft === target);
      b.setAttribute(
        "aria-label",
        `Выбрать игрока №${target} — ${l.players[target - 1]?.name || ""}`,
      );
      b.title = allowed ? `Выбрать №${target}` : "Цель сейчас недоступна";
    }
    const choice = p.draft ? l.players.find((x) => x.seat === p.draft) : null;
    text(
      "#remote-choice",
      p.decision
        ? decisionLabel(p)
        : choice
          ? `Выбрано: №${choice.seat} — ${choice.name}. Подтвердите решение.`
          : "Номер выбирает цель. Подтверждение — отдельное действие.",
    );
    for (const [id, action] of [
      ["confirm", "confirm"],
      ["pass", "pass"],
      ["clear", "clear"],
      ["ready", "ready"],
      ["finish", "finish"],
    ]) {
      const b = $("#remote-" + id);
      b.disabled = blocked || !actions.includes(action);
      b.hidden =
        id === "ready"
          ? l.phase !== "READY"
          : id === "finish"
            ? !["DAY_SPEECHES", "DAY_DEFENSE", "FAREWELL"].includes(l.phase)
            : l.phase === "READY" ||
              ["DAY_SPEECHES", "DAY_DEFENSE", "FAREWELL"].includes(l.phase);
    }
    $(".number-panel").hidden =
      l.phase === "READY" ||
      ["DAY_SPEECHES", "DAY_DEFENSE", "FAREWELL"].includes(l.phase);
    text(
      "#remote-help",
      this.stale
        ? "Дождитесь восстановления связи."
        : this.pending
          ? "Сохраняем действие…"
          : l.execution !== "RUNNING"
            ? "Партия на паузе. Решения сохранены."
            : l.window?.status === "announcing"
              ? "Сначала дождитесь окончания объявления."
              : p.decision
                ? "Решение принято и больше не меняется."
                : !actions.length
                  ? "От этого участника сейчас не требуется действие."
                  : "Служебные действия отделены от номеров игроков.",
    );
  }
  renderCatalog() {
    const l = this.lab;
    $("#role-catalog").hidden =
      l.active && l.phase !== "DEAL" && l.phase !== "GAME_OVER";
    const counts = l.active ? l.roleCounts : this.config?.roles;
    this.cached("catalog", counts, () => {
      const list = $("#role-gallery");
      list.replaceChildren();
      for (const [key, r] of Object.entries(roles)) {
        const item = node("div", "catalog-item");
        item.append(
          roleCard(key, "catalog"),
          node(
            "span",
            counts?.[key] ? "gold" : "muted",
            counts?.[key] ? `В составе: ${counts[key]}` : "Не участвует",
          ),
        );
        list.append(item);
      }
    });
  }
}
