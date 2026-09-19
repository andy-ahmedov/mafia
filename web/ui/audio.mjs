// One cue owns the audio output. State refreshes and repeated button clicks
// cannot restart it; only a new cue identity or explicit stop can replace it.
export class AudioPlayer {
  constructor({
    onFinished,
    onError,
    makeAudio = (url) => new Audio(url),
    watchdogExtraMs = 5000,
    loadTimeoutMs = 15000,
  }) {
    Object.assign(this, {
      onFinished,
      onError,
      makeAudio,
      watchdogExtraMs,
      loadTimeoutMs,
    });
    this.active = null;
    this.lastFinished = "";
    this.failedID = "";
    this.generation = 0;
    this.cancelClip = null;
    this.recordings = [];
  }

  sync(cue) {
    if (!cue) {
      if (this.active && !this.active.preview) this.stop();
      return;
    }
    if (this.active?.preview) return;
    if (
      this.active?.id === cue.id ||
      this.lastFinished === cue.id ||
      this.failedID === cue.id
    )
      return;
    this.begin({ ...cue, preview: false });
  }

  preview(clip, purpose = "sound-check") {
    if (this.active?.preview && this.active.purpose === purpose) return;
    this.begin({
      id: `${purpose}-${Date.now()}`,
      clips: [clip],
      preview: true,
      purpose,
    });
  }

  releaseRecordings() {
    for (const audio of this.recordings) {
      audio.pause();
      audio.removeAttribute?.("src");
      audio.load?.();
    }
    this.recordings = [];
  }

  stop() {
    this.generation++;
    this.active = null;
    this.cancelClip?.();
    this.cancelClip = null;
    this.releaseRecordings();
  }

  begin(cue) {
    this.stop();
    this.active = cue;
    const generation = this.generation;
    this.run(cue, generation)
      .then(() => {
        if (generation !== this.generation) return;
        this.active = null;
        this.releaseRecordings();
        if (!cue.preview) this.lastFinished = cue.id;
        this.onFinished(cue);
      })
      .catch((error) => {
        if (generation !== this.generation) return;
        this.active = null;
        this.releaseRecordings();
        if (!cue.preview) this.failedID = cue.id;
        this.onError(error, cue);
      });
  }

  async run(cue, generation) {
    if (!Array.isArray(cue.clips) || cue.clips.length === 0)
      throw new Error("Пустая очередь озвучки");
    // Fetch subsequent short recordings while the first is playing. Waiting for
    // canplaythrough keeps network/decoder startup out of the speech watchdog.
    this.recordings = cue.clips.map((clip) => {
      const audio = this.makeAudio(clip.url);
      audio.preload = "auto";
      audio.load?.();
      return audio;
    });
    for (let i = 0; i < cue.clips.length; i++) {
      if (generation !== this.generation) return;
      await this.playClip(cue.clips[i], this.recordings[i]);
    }
  }

  playClip(clip, audio) {
    return new Promise((resolve, reject) => {
      let settled = false;
      let started = false;
      let watchdog;
      let position = 0;
      const finish = (error) => {
        if (settled) return;
        settled = true;
        clearTimeout(watchdog);
        for (const [event, fn] of listeners)
          audio.removeEventListener(event, fn);
        audio.pause();
        this.cancelClip = null;
        if (error) {
          error.message += ` [${clip.id}; позиция ${Number(audio.currentTime || 0).toFixed(1)} с; готовность ${audio.readyState ?? "—"}; сеть ${audio.networkState ?? "—"}]`;
          reject(error);
        } else resolve();
      };
      const stalled = () =>
        finish(new Error(`Превышено время реплики ${clip.id}`));
      const armWatchdog = () => {
        clearTimeout(watchdog);
        watchdog = setTimeout(stalled, this.watchdogExtraMs);
      };
      const progress = () => {
        if (started && audio.currentTime > position) {
          position = audio.currentTime;
          armWatchdog();
        }
      };
      const ended = () => finish(null);
      const failed = () =>
        finish(new Error(`Не удалось воспроизвести ${clip.id}`));
      const ready = () => {
        if (started || settled) return;
        started = true;
        try {
          Promise.resolve(audio.play())
            .then(() => {
              if (!settled) armWatchdog();
            })
            .catch(finish);
        } catch (error) {
          finish(error);
        }
      };
      const listeners = [
        ["ended", ended],
        ["error", failed],
        ["canplaythrough", ready],
        ["timeupdate", progress],
      ];
      this.cancelClip = () => finish(new Error("Озвучка отменена"));
      for (const [event, fn] of listeners) audio.addEventListener(event, fn);
      watchdog = setTimeout(
        () =>
          finish(
            new Error(
              `Не удалось запустить реплику ${clip.id} за отведённое время`,
            ),
          ),
        this.loadTimeoutMs,
      );
      if (audio.error) failed();
      else if (audio.readyState >= 4) ready();
    });
  }
}
