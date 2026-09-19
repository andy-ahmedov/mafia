export class AudioPlayer {
  constructor({onFinished, onError, makeAudio = url => new Audio(url), watchdogExtraMs = 5000}) {
    this.onFinished = onFinished;
    this.onError = onError;
    this.makeAudio = makeAudio;
    this.watchdogExtraMs = watchdogExtraMs;
    this.active = null;
    this.lastFinished = '';
    this.generation = 0;
    this.cancelClip = null;
  }

  sync(cue) {
    if (!cue) {
      if (this.active && !this.active.preview) this.stop();
      return;
    }
    if (this.active?.id === cue.id || this.lastFinished === cue.id) return;
    this.begin({...cue, preview: false});
  }

  preview(clip, purpose = 'sound-check') {
    this.begin({id: `${purpose}-${Date.now()}`, clips: [clip], preview: true, purpose});
  }

  stop() {
    this.generation++;
    this.active = null;
    if (this.cancelClip) {
      const cancel = this.cancelClip;
      this.cancelClip = null;
      cancel();
    }
  }

  begin(cue) {
    this.stop();
    this.active = cue;
    const generation = this.generation;
    this.run(cue, generation).then(() => {
      if (generation !== this.generation) return;
      this.active = null;
      if (!cue.preview) this.lastFinished = cue.id;
      this.onFinished(cue);
    }).catch(error => {
      if (generation !== this.generation) return;
      this.active = null;
      this.onError(error, cue);
    });
  }

  async run(cue, generation) {
    if (!Array.isArray(cue.clips) || cue.clips.length === 0) throw new Error('Пустая очередь озвучки');
    for (const clip of cue.clips) {
      if (generation !== this.generation) return;
      await this.playClip(clip);
    }
  }

  playClip(clip) {
    return new Promise((resolve, reject) => {
      const audio = this.makeAudio(clip.url);
      let settled = false;
      let watchdog;
      const finish = error => {
        if (settled) return;
        settled = true;
        clearTimeout(watchdog);
        audio.removeEventListener('ended', ended);
        audio.removeEventListener('error', failed);
        audio.pause();
        this.cancelClip = null;
        if (error) reject(error); else resolve();
      };
      const ended = () => finish(null);
      const failed = () => finish(new Error(`Не удалось воспроизвести ${clip.id}`));
      this.cancelClip = () => finish(new Error('Озвучка отменена'));
      audio.addEventListener('ended', ended, {once: true});
      audio.addEventListener('error', failed, {once: true});
      watchdog = setTimeout(() => finish(new Error(`Превышено время реплики ${clip.id}`)), clip.durationMs + this.watchdogExtraMs);
      try {
        Promise.resolve(audio.play()).catch(error => finish(error));
      } catch (error) {
        finish(error);
      }
    });
  }
}
