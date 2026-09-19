import assert from "node:assert/strict";
import { test } from "node:test";
import { AudioPlayer } from "./audio.mjs";

class FakeAudio {
  constructor(url) {
    this.url = url;
    this.events = new Map();
    this.paused = false;
    this.readyState = 4;
    this.currentTime = 0;
    this.plays = 0;
  }
  addEventListener(name, callback) {
    this.events.set(name, callback);
  }
  removeEventListener(name) {
    this.events.delete(name);
  }
  play() {
    this.plays++;
    return Promise.resolve();
  }
  pause() {
    this.paused = true;
  }
  emit(name) {
    this.events.get(name)?.();
  }
}

const flush = () => new Promise((resolve) => setImmediate(resolve));

test("the game cue finishes only after every recording ends", async () => {
  const audios = [];
  const finished = [];
  const errors = [];
  const player = new AudioPlayer({
    makeAudio: (url) => {
      const audio = new FakeAudio(url);
      audios.push(audio);
      return audio;
    },
    onFinished: (cue) => finished.push(cue.id),
    onError: (error) => errors.push(error),
  });
  const cue = {
    id: "game:1",
    clips: [
      { id: "intro", url: "/intro.wav", durationMs: 100 },
      { id: "number", url: "/number.wav", durationMs: 100 },
    ],
  };
  player.sync(cue);
  await flush();
  assert.equal(audios.length, 2);
  assert.equal(audios[1].plays, 0);
  assert.deepEqual(finished, []);
  player.sync(cue);
  assert.equal(audios.length, 2);
  assert.equal(audios[1].plays, 0);
  audios[0].emit("ended");
  await flush();
  assert.equal(audios.length, 2);
  assert.deepEqual(finished, []);
  audios[1].emit("ended");
  await flush();
  assert.deepEqual(finished, ["game:1"]);
  assert.deepEqual(errors, []);
  player.sync(cue);
  assert.equal(audios.length, 2);
});

test("a stale recording cannot finish a replacement cue", async () => {
  const audios = [];
  const finished = [];
  const player = new AudioPlayer({
    makeAudio: (url) => {
      const audio = new FakeAudio(url);
      audios.push(audio);
      return audio;
    },
    onFinished: (cue) => finished.push(cue.id),
    onError: () => assert.fail("cancelled cue reported error"),
  });
  player.sync({
    id: "game:1",
    clips: [{ id: "old", url: "/old.wav", durationMs: 100 }],
  });
  const old = audios[0];
  player.sync({
    id: "game:2",
    clips: [{ id: "new", url: "/new.wav", durationMs: 100 }],
  });
  old.emit("ended");
  await flush();
  assert.equal(old.paused, true);
  assert.deepEqual(finished, []);
  audios[1].emit("ended");
  await flush();
  assert.deepEqual(finished, ["game:2"]);
});

test("playback failure is reported without finishing the game cue", async () => {
  const errors = [];
  const player = new AudioPlayer({
    makeAudio: (url) => ({
      url,
      readyState: 4,
      addEventListener() {},
      removeEventListener() {},
      pause() {},
      play() {
        return Promise.reject(new Error("autoplay blocked"));
      },
    }),
    onFinished: () => assert.fail("failed cue finished"),
    onError: (error) => errors.push(error.message),
  });
  player.sync({
    id: "game:1",
    clips: [{ id: "clip", url: "/clip.wav", durationMs: 100 }],
  });
  await flush();
  assert.match(errors[0], /autoplay blocked/);
});

test("a stalled recording trips the watchdog", async () => {
  const errors = [];
  const player = new AudioPlayer({
    makeAudio: (url) => new FakeAudio(url),
    watchdogExtraMs: 5,
    onFinished: () => assert.fail("stalled cue finished"),
    onError: (error) => errors.push(error.message),
  });
  player.sync({
    id: "game:1",
    clips: [{ id: "stalled", url: "/stalled.wav", durationMs: 1 }],
  });
  await new Promise((resolve) => setTimeout(resolve, 25));
  assert.match(errors[0], /Превышено время реплики stalled/);
});

test("repeated resume clicks do not interrupt the same announcement", async () => {
  const audios = [];
  const player = new AudioPlayer({
    makeAudio: (url) => {
      const a = new FakeAudio(url);
      audios.push(a);
      return a;
    },
    onFinished: () => {},
    onError: () => {},
  });
  const clip = { id: "technical_resume", url: "/resume.wav", durationMs: 100 };
  player.preview(clip, "resume");
  player.preview(clip, "resume");
  assert.equal(audios.length, 1);
  assert.equal(audios[0].paused, false);
  player.stop();
});

test("a failed cue is not replayed by subsequent state updates", async () => {
  let count = 0;
  const player = new AudioPlayer({
    makeAudio: (url) => {
      count++;
      return {
        readyState: 4,
        addEventListener() {},
        removeEventListener() {},
        pause() {},
        play() {
          return Promise.reject(new Error("device failed"));
        },
      };
    },
    onFinished: () => assert.fail("failed cue acknowledged"),
    onError: () => {},
  });
  const cue = {
    id: "game:failed",
    clips: [{ id: "broken", url: "/broken.wav", durationMs: 100 }],
  };
  player.sync(cue);
  await flush();
  player.sync(cue);
  await flush();
  assert.equal(count, 1);
});

test("slow startup does not consume the playback watchdog", async () => {
  const errors = [];
  let started;
  const a = new FakeAudio("/slow.wav");
  a.play = () =>
    new Promise((resolve) => {
      started = resolve;
    });
  const player = new AudioPlayer({
    makeAudio: () => a,
    watchdogExtraMs: 20,
    loadTimeoutMs: 200,
    onFinished: () => {},
    onError: (e) => errors.push(e.message),
  });
  player.sync({
    id: "game:slow",
    clips: [{ id: "slow", url: "/slow.wav", durationMs: 1 }],
  });
  await new Promise((r) => setTimeout(r, 35));
  assert.deepEqual(errors, []);
  started();
  await flush();
  a.emit("ended");
  await flush();
  assert.deepEqual(errors, []);
});

test("progress extends the watchdog and a real mid-clip stall still fails", async () => {
  const errors = [];
  const a = new FakeAudio("/progress.wav");
  const p = new AudioPlayer({
    makeAudio: () => a,
    watchdogExtraMs: 35,
    onFinished: () => assert.fail("stall acknowledged"),
    onError: (e) => errors.push(e.message),
  });
  p.sync({
    id: "game:progress",
    clips: [{ id: "progress", url: "/progress.wav", durationMs: 1 }],
  });
  for (let i = 1; i <= 4; i++) {
    await new Promise((r) => setTimeout(r, 15));
    a.currentTime = i / 10;
    a.emit("timeupdate");
  }
  assert.deepEqual(errors, []);
  await new Promise((r) => setTimeout(r, 55));
  assert.match(errors[0], /Превышено время реплики progress/);
});

test("preloaded audio waits for readiness and is released on cancellation", async () => {
  const a = new FakeAudio("/loading.wav");
  a.readyState = 0;
  let released = false;
  a.removeAttribute = () => {
    released = true;
  };
  const p = new AudioPlayer({
    makeAudio: () => a,
    onFinished: () => assert.fail("cancel acknowledged"),
    onError: () => assert.fail("cancel reported"),
  });
  p.sync({
    id: "game:loading",
    clips: [{ id: "loading", url: "/loading.wav", durationMs: 100 }],
  });
  assert.equal(a.plays, 0);
  a.readyState = 4;
  a.emit("canplaythrough");
  await flush();
  assert.equal(a.plays, 1);
  p.stop();
  await flush();
  assert(released);
});

test("stale game snapshots do not interrupt a technical announcement", async () => {
  const a = new FakeAudio("/resume.wav");
  let count = 0;
  const p = new AudioPlayer({
    makeAudio: () => {
      count++;
      return a;
    },
    onFinished: () => {},
    onError: () => {},
  });
  p.preview({ id: "resume", url: "/resume.wav", durationMs: 100 }, "resume");
  p.sync({
    id: "game:old",
    clips: [{ id: "old", url: "/old.wav", durationMs: 100 }],
  });
  assert.equal(count, 1);
  assert.equal(a.paused, false);
  p.stop();
});

test("unavailable buffered audio fails without opening the game window", async () => {
  const errors = [];
  const a = new FakeAudio("/unavailable.wav");
  a.readyState = 0;
  const p = new AudioPlayer({
    makeAudio: () => a,
    loadTimeoutMs: 10,
    onFinished: () => assert.fail("unloaded recording acknowledged"),
    onError: (e) => errors.push(e.message),
  });
  p.sync({
    id: "game:unavailable",
    clips: [{ id: "unavailable", url: "/unavailable.wav", durationMs: 100 }],
  });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(a.plays, 0);
  assert.match(errors[0], /Не удалось запустить реплику/);
});
