import assert from 'node:assert/strict';
import {test} from 'node:test';
import {AudioPlayer} from './audio.mjs';

class FakeAudio {
  constructor(url) {this.url = url;this.events = new Map();this.paused = false;}
  addEventListener(name, callback) {this.events.set(name, callback);}
  removeEventListener(name) {this.events.delete(name);}
  play() {return Promise.resolve();}
  pause() {this.paused = true;}
  emit(name) {this.events.get(name)?.();}
}

const flush = () => new Promise(resolve => setImmediate(resolve));

test('the game cue finishes only after every recording ends', async () => {
  const audios = [];
  const finished = [];
  const errors = [];
  const player = new AudioPlayer({makeAudio: url => {const audio = new FakeAudio(url);audios.push(audio);return audio;},onFinished: cue => finished.push(cue.id),onError: error => errors.push(error)});
  const cue = {id: 'game:1', clips: [{id: 'intro', url: '/intro.wav', durationMs: 100}, {id: 'number', url: '/number.wav', durationMs: 100}]};
  player.sync(cue);
  await flush();
  assert.equal(audios.length, 1);
  assert.deepEqual(finished, []);
  player.sync(cue);
  assert.equal(audios.length, 1);
  audios[0].emit('ended');
  await flush();
  assert.equal(audios.length, 2);
  assert.deepEqual(finished, []);
  audios[1].emit('ended');
  await flush();
  assert.deepEqual(finished, ['game:1']);
  assert.deepEqual(errors, []);
  player.sync(cue);
  assert.equal(audios.length, 2);
});

test('a stale recording cannot finish a replacement cue', async () => {
  const audios = [];
  const finished = [];
  const player = new AudioPlayer({makeAudio: url => {const audio = new FakeAudio(url);audios.push(audio);return audio;},onFinished: cue => finished.push(cue.id),onError: () => assert.fail('cancelled cue reported error')});
  player.sync({id: 'game:1', clips: [{id: 'old', url: '/old.wav', durationMs: 100}]});
  const old = audios[0];
  player.sync({id: 'game:2', clips: [{id: 'new', url: '/new.wav', durationMs: 100}]});
  old.emit('ended');
  await flush();
  assert.equal(old.paused, true);
  assert.deepEqual(finished, []);
  audios[1].emit('ended');
  await flush();
  assert.deepEqual(finished, ['game:2']);
});

test('playback failure is reported without finishing the game cue', async () => {
  const errors = [];
  const player = new AudioPlayer({makeAudio: url => ({url, addEventListener() {}, removeEventListener() {}, pause() {}, play() {return Promise.reject(new Error('autoplay blocked'));}}),onFinished: () => assert.fail('failed cue finished'),onError: error => errors.push(error.message)});
  player.sync({id: 'game:1', clips: [{id: 'clip', url: '/clip.wav', durationMs: 100}]});
  await flush();
  assert.deepEqual(errors, ['autoplay blocked']);
});

test('a stalled recording trips the watchdog', async () => {
  const errors = [];
  const player = new AudioPlayer({makeAudio: url => new FakeAudio(url),watchdogExtraMs: 5,onFinished: () => assert.fail('stalled cue finished'),onError: error => errors.push(error.message)});
  player.sync({id: 'game:1', clips: [{id: 'stalled', url: '/stalled.wav', durationMs: 1}]});
  await new Promise(resolve => setTimeout(resolve, 25));
  assert.deepEqual(errors, ['Превышено время реплики stalled']);
});
