const $ = (selector) => document.querySelector(selector);

// Timer amendments belong to one paused game context, independently of the
// pre-game settings draft. A live projection must not overwrite an edit.
export class TimerEditor {
  constructor({ send, refresh, onEdit }) {
    this.send = send;
    this.refresh = refresh;
    this.onEdit = onEdit;
    this.fields = [];
    this.session = null;
    $("#timer-amendment-form").addEventListener("submit", (event) => {
      event.preventDefault();
      this.save();
    });
    $("#timer-amendment-discard").addEventListener("click", () => {
      if (!this.session || this.session.pending) return;
      this.adopt(this.lab);
      this.status("Черновик сброшен. Показаны сохранённые длительности.");
    });
  }

  status(message) {
    $("#timer-amendment-status").textContent = message;
  }

  build(fields) {
    this.fields = fields.filter((field) => field.path.startsWith("timers."));
    const grid = $("#timer-amendment-fields");
    grid.replaceChildren();
    for (const field of this.fields) {
      const key = field.path.slice("timers.".length);
      const label = document.createElement("label");
      label.className = "field";
      const caption = document.createElement("span");
      caption.textContent = field.label;
      const input = document.createElement("input");
      input.type = "number";
      input.required = true;
      input.min = field.min;
      input.max = field.max;
      input.step = "1";
      input.dataset.timer = key;
      input.addEventListener("input", () => {
        const session = this.session;
        if (!session || session.pending) return;
        session.draft[key] = input.value === "" ? null : Number(input.value);
        session.dirty = this.fields.some(({ path }) => {
          const name = path.slice("timers.".length);
          return session.draft[name] !== session.effective[name];
        });
        this.onEdit();
        this.status(session.dirty
          ? "Есть несохранённые поправки. Сохраните или сбросьте черновик перед продолжением."
          : "Длительности совпадают с сохранёнными.");
        this.controls();
      });
      const range = document.createElement("small");
      range.textContent = `${field.min}–${field.max} с`;
      label.append(caption, input, range);
      grid.append(label);
    }
  }

  adopt(lab) {
    this.session = {
      gameId: lab.gameId,
      context: lab.context,
      windowId: lab.window?.id || 0,
      revision: lab.timerSettings.revision,
      effective: structuredClone(lab.timerSettings.effective),
      draft: structuredClone(lab.timerSettings.effective),
      dirty: false,
      pending: false,
    };
    for (const input of $("#timer-amendment-fields").querySelectorAll("input"))
      input.value = this.session.draft[input.dataset.timer];
    this.controls();
  }

  controls() {
    const session = this.session;
    for (const input of $("#timer-amendment-fields").querySelectorAll("input"))
      input.disabled = !session || session.pending;
    $("#timer-amendment-save").disabled = !session || session.pending || !session.dirty;
    $("#timer-amendment-discard").disabled = !session || session.pending ||
      (!session.dirty && session.revision === this.lab?.timerSettings.revision);
  }

  render(lab, fields = []) {
    this.lab = lab;
    const visible = lab?.active && lab.execution === "PAUSED" &&
      lab.phase !== "GAME_OVER" && !!lab.timerSettings;
    $("#timer-amendments").hidden = !visible;
    if (!visible) {
      this.session = null;
      this.status("");
      return;
    }
    if (!this.fields.length) this.build(fields);
    const session = this.session;
    if (!session || session.gameId !== lab.gameId || session.context !== lab.context ||
        (!session.dirty && !session.pending && session.revision !== lab.timerSettings.revision)) {
      this.adopt(lab);
      this.status("");
    } else if (!session.pending && session.revision !== lab.timerSettings.revision) {
      this.status("Сохранённые поправки изменились. Сбросьте черновик и внесите изменения заново.");
    }
    $("#timer-amendment-application").textContent = lab.timerSettings.application;
    const summary = $("#timer-amendment-summary");
    summary.replaceChildren();
    for (const field of this.fields) {
      const key = field.path.slice("timers.".length);
      const { base, effective } = lab.timerSettings;
      if (base[key] === effective[key]) continue;
      const item = document.createElement("li");
      item.textContent = `${field.label.replace(/, с$/, "")}: ${base[key]} → ${effective[key]} с`;
      summary.append(item);
    }
    $("#timer-amendment-empty").hidden = summary.children.length > 0;
    this.controls();
  }

  canResume() {
    if (!this.session?.pending && !this.session?.dirty) return true;
    this.status(this.session.pending
      ? "Дождитесь сохранения поправок перед продолжением."
      : "Сохраните или сбросьте черновик перед продолжением.");
    $("#timer-amendments").scrollIntoView({ block: "nearest" });
    return false;
  }

  async save() {
    const session = this.session;
    if (!session || session.pending || !session.dirty ||
        !$("#timer-amendment-form").reportValidity()) return;
    session.pending = true;
    this.controls();
    this.status("Сохраняем поправки…");
    try {
      await this.send("testAdjustTimers", {
        gameId: session.gameId,
        context: session.context,
        windowId: session.windowId,
        expectedRevision: session.revision,
        timers: structuredClone(session.draft),
      });
      await this.refresh();
      if (this.session !== session) return;
      this.adopt(this.lab);
      this.status("Поправки сохранены. Покажите их всем перед продолжением.");
    } catch (error) {
      if (this.session !== session) return;
      this.status(`Поправки не подтверждены: ${error.message}`);
    } finally {
      session.pending = false;
      if (this.session === session) this.controls();
    }
  }
}
