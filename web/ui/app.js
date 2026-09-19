import {AudioPlayer} from './audio.mjs';

const $ = (selector) => document.querySelector(selector);
let currentView;
let draft;
let dirty = false;
let lastConfigRevision = -1;
let tabToken = sessionStorage.getItem('mafia-tab-token') || '';
let lastLabContext = '';
let lastLabUpdate = 0;
function api(path, options = {}) { return fetch(path,{...options,headers:{...options.headers,'X-Mafia-Tab':tabToken}}); }

function notice(message) { $('#notice').textContent = message; }
const voice = new AudioPlayer({
  onFinished: async cue => {
    if (cue.preview) {
      if (cue.purpose === 'resume') {
        if (document.hidden || currentView?.lab?.execution !== 'PAUSED') return;
        $('#lab-audio-status').textContent = 'Продолжаем партию…';
        try {await command('testResume');} catch (error) {notice(error.message);}
      } else if (cue.purpose === 'pause') {
        $('#lab-audio-status').textContent = 'Техническая пауза.';
      } else {
        $('#lab-audio-status').textContent = 'Файл воспроизведён. Проверьте, что его слышно из колонок.';
      }
      return;
    }
    if (document.hidden) return;
    $('#lab-audio-status').textContent = 'Голосовая реплика завершена.';
    try {
      await command('testCue', {windowId: cue.windowId, cueId: cue.id});
    } catch (error) {
      if (currentView?.lab?.cue?.id === cue.id) {
        notice(`Не удалось завершить озвучку: ${error.message}`);
        command('testPause').catch(() => {});
      }
    }
  },
  onError: (error, cue) => {
    $('#lab-audio-status').textContent = `Ошибка звука: ${error.message}`;
    if (!cue.preview && currentView?.lab?.cue?.id === cue.id) command('testPause').catch(() => {});
  },
});
function pathGet(object, path) { return path.split('.').reduce((value, key) => value?.[key], object); }
function pathSet(object, path, value) { const parts = path.split('.'); const last = parts.pop(); const parent = parts.reduce((value, key) => value[key], object); parent[last] = value; }
function option(value, label) { const node = document.createElement('option'); node.value = value; node.textContent = label; return node; }
const roleNames={mafia:'Мафия',doctor:'Доктор',detective:'Комиссар',maniac:'Маньяк',don:'Дон'};
const actionNames={PREV:'◀',NEXT:'▶',CANCEL:'Назад',CONFIRM:'OK'};
function markDirty(label) {dirty=true;$('#config-status').textContent='Есть несохранённые изменения.';label.classList.remove('invalid');label.querySelector('.error')?.remove();updateDependencies();}
function command(type, detail = {}) {
  return api('/api/commands', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({type, commandId:crypto.randomUUID(), ...detail})}).then(async response => {
    if (!response.ok) { const body = await response.text();let detail;try { detail=JSON.parse(body); }catch {} const error=new Error(detail?.error || body.trim());error.issues=detail?.issues;throw error; }
    return response.json();
  });
}
function bind(id, event, callback) { $(id).addEventListener(event, callback); }

function renderFields(fields) {
  const container = $('#form-sections'); container.replaceChildren();
  for (const section of [...new Set(fields.map(field => field.section))]) {
    const card = document.createElement('section'); card.className = 'card';
    const title = document.createElement('h3'); title.textContent = section; card.append(title);
    const grid = document.createElement('div'); grid.className = 'field-grid';
    for (const field of fields.filter(item => item.section === section)) {
      const label = document.createElement(field.kind === 'order' ? 'div' : 'label'); label.className = 'field' + (field.kind === 'bool' ? ' check' : ''); label.dataset.path = field.path;
      const caption = document.createElement('span'); caption.textContent = field.label;
      if (field.kind === 'order') {
        const controls=document.createElement('div');controls.className='order-controls';
        for(let i=0;i<5;i++){const select=document.createElement('select');select.dataset.orderIndex=String(i);select.setAttribute('aria-label',`Ночная роль №${i+1}`);for(const [key,name] of Object.entries(roleNames))select.append(option(key,name));select.addEventListener('change',()=>{pathSet(draft,field.path,[...controls.querySelectorAll('select')].map(node=>node.value));markDirty(label);});controls.append(select);}
        label.append(caption,controls);const help=document.createElement('small');help.textContent=field.help;label.append(help);
        const dependency=document.createElement('small');dependency.className='dependency';label.append(dependency);grid.append(label);continue;
      }
      let control;
      if (field.kind === 'enum') { control = document.createElement('select'); for (const choice of field.choices) control.append(option(choice.value, choice.label)); }
      else if (field.kind === 'bool') { control = document.createElement('input'); control.type = 'checkbox'; }
      else { control = document.createElement('input'); control.type = field.kind === 'order' ? 'text' : 'number'; if (field.kind === 'int' || field.kind === 'nullableInt') { control.min = field.min; control.max = field.max; control.step = '1'; } }
      control.dataset.path = field.path;
      control.addEventListener('change', () => {
        let value = control.type === 'checkbox' ? control.checked : control.value;
        if (field.kind === 'int') value = control.value === '' ? null : Number(control.value);
        if (field.kind === 'nullableInt') value = control.value === '' ? null : Number(control.value);
        if (field.kind === 'order') value = control.value.split(',').map(part => part.trim()).filter(Boolean);
        pathSet(draft, field.path, value); markDirty(label);
      });
      label.append(caption, control);
      if (field.help) { const help = document.createElement('small'); help.textContent = field.help; label.append(help); }
      const dependency=document.createElement('small');dependency.className='dependency';label.append(dependency);
      grid.append(label);
    }
    card.append(grid); container.append(card);
  }
  fillFields();
}
function fillFields() {
  for (const control of document.querySelectorAll('#form-sections [data-path]')) {
    if (!('value' in control)) continue;
    const value = pathGet(draft, control.dataset.path);
    if (control.type === 'checkbox') control.checked = Boolean(value);
    else if (Array.isArray(value)) control.value = value.join(', ');
    else control.value = value ?? '';
  }
  for(const control of document.querySelectorAll('[data-order-index]'))control.value=draft.night.roleOrder[Number(control.dataset.orderIndex)] || '';
  updateDependencies();
}
function updateDependencies(){
  for(const field of document.querySelectorAll('.field[data-path]')){
    const path=field.dataset.path;let message='';
    const role=path.split('.')[0];if(['doctor','detective','kamikaze','maniac','don','immortal'].includes(role)&&draft.roles[role]===0)message='Сейчас не применяется: роль не включена.';
    if(path==='mafia.donBreaksTie'&&draft.roles.don===0)message='Сейчас не применяется: дон не включён.';
    if(path.startsWith('defense.')&&path!=='defense.enabled'&&!draft.defense.enabled)message='Сейчас не применяется: оправдания выключены.';
    if(path.startsWith('farewell.')&&path!=='farewell.enabled'&&!draft.farewell.enabled)message='Сейчас не применяется: последнее слово выключено.';
    if(path==='voting.minNominations'&&draft.voting.candidateSource!=='nominations')message='Сейчас не применяется: выдвижение выключено.';
    const timerConditions={mafiaIntroductionSec:draft.start.mafiaIntroduction,daySpeechSec:draft.day.speechesEnabled,discussionSec:draft.day.discussionEnabled,nominationSec:draft.voting.candidateSource==='nominations',defenseSec:draft.defense.enabled&&draft.defense.beforeInitialVote,runoffDefenseSec:draft.defense.enabled&&draft.defense.beforeRunoff,runoffDiscussionSec:draft.voting.runoffDiscussionEnabled,farewellSec:draft.farewell.enabled,donActionSec:draft.don.checkEnabled&&draft.roles.don>0,donResultSec:draft.don.checkEnabled&&draft.roles.don>0};
    if(path.startsWith('timers.')){const key=path.slice(7);if(key in timerConditions&&!timerConditions[key])message='Сейчас не применяется: этап выключен.';}
    const node=field.querySelector('.dependency');if(node){node.textContent=message;node.hidden=!message;}
  }
}
function renderPresets(presets) {
  const select = $('#presets'); const previous = select.value; select.replaceChildren();
  for (const name of Object.keys(presets).sort((a,b) => a.localeCompare(b,'ru'))) select.append(option(name,name));
  if (presets[previous]) select.value = previous;
}
function renderDiagnostics(data) {
  $('#device-count').textContent = `${data.devices.length} источников`;
  $('#fault').hidden = !data.fault; $('#fault').textContent = data.fault || '';
  const list = $('#device-list'); list.replaceChildren();
  for (const d of data.devices) {
    const card = document.createElement('article'); card.className = 'device';
    const title = document.createElement('h3'); title.textContent = d.label;
    const badge = document.createElement('span'); badge.className = 'badge' + (d.supported ? '' : ' warn'); badge.textContent = d.supported ? 'HID-кнопки обнаружены' : 'Не поддерживается';
    const meta = document.createElement('p'); meta.className = 'meta'; meta.textContent = `${d.connectionId} · VID ${d.vendorId.toString(16).padStart(4,'0')} · PID ${d.productId.toString(16).padStart(4,'0')}`;
    const profile = document.createElement('p'); profile.textContent = d.profileId ? `Профиль: ${d.profileId}` : 'Профиль не назначен';
    const raw = document.createElement('p'); raw.className = 'meta'; raw.textContent = `Сейчас нажаты: ${d.lastRaw.length ? d.lastRaw.join(', ') : 'ничего'}`;
    card.append(title,badge,meta,profile,raw);
    if (d.reason) { const reason = document.createElement('p'); reason.textContent = d.reason; card.append(reason); }
    list.append(card);
  }
  const calDevice = $('#cal-device'); const old = calDevice.value; calDevice.replaceChildren();
  for (const d of data.devices.filter(device => device.supported)) calDevice.append(option(d.connectionId, `${d.label} (${d.connectionId})`));
  if (data.devices.some(device => device.connectionId === old)) calDevice.value = old;
  $('#cal-progress').textContent = data.calibration ? `Нажмите ${actionNames[data.calibration.nextAction] || data.calibration.nextAction.replace('SEAT_','№')} на ${data.calibration.connectionId}. Готово ${data.calibration.done} из ${data.calibration.total}. Перед следующей кнопкой отпустите предыдущую. ${data.calibration.message || ''}` : 'Калибровка не выполняется.';
  const edges = $('#edge-list'); edges.replaceChildren();
  for (const e of [...data.edges].reverse()) { const row = document.createElement('div'); row.textContent = `${e.connectionId} · ${e.channel}${e.action ? ' → ' + e.action : ''} · #${e.sequence}`; edges.append(row); }
}
const gameRoles={civilian:'Мирный',mafia:'Мафиози',doctor:'Доктор',detective:'Комиссар',kamikaze:'Камикадзе',maniac:'Маньяк',don:'Дон',immortal:'Бессмертный'};
const phaseNames={DEAL:'Тайная раздача',READY:'Готовность',INTRO_NIGHT:'Знакомство мафии',DAY_SPEECHES:'Дневные речи',DAY_DISCUSSION:'Обсуждение',DAY_NOMINATIONS:'Выдвижение',DAY_DEFENSE:'Оправдание',DAY_VOTE:'Дневное голосование',DAY_RUNOFF_DISCUSSION:'Обсуждение перед переголосованием',DAY_RESULT:'Итог дня',NIGHT_SLEEP:'Все засыпают',NIGHT_ROLE_ACTION:'Ночное действие',NIGHT_ROLE_RESULT:'Приватный результат проверки',NIGHT_ROLE_SLEEP:'Роль засыпает',MORNING_RESULT:'Утро',KAMIKAZE_ACTION:'Ответ камикадзе',FAREWELL:'Последнее слово',OUTCOME_ANNOUNCEMENT:'Итог этапа',GAME_OVER:'Конец партии'};
const resultNames={mafia:'МАФИЯ',not_mafia:'НЕ МАФИЯ',city:'ГОРОД',maniac:'МАНЬЯК',detective:'КОМИССАР',not_detective:'НЕ КОМИССАР',not_performed:'Проверка не выполнена'};
function renderLab(lab) {
  $('#lab-tab').hidden = !lab;
  if (!lab) {voice.stop();return;}
  lastLabUpdate=Date.now();
  voice.sync(document.hidden ? null : lab.cue);
  $('#lab-sound-check').disabled=lab.active && lab.execution==='RUNNING' && lab.phase!=='GAME_OVER';
  $('#lab-start').disabled=lab.active && lab.phase!=='GAME_OVER';
  $('#lab-pause').disabled=!lab.active || lab.execution!=='RUNNING' || lab.phase==='GAME_OVER';
  $('#lab-resume').disabled=!lab.active || lab.execution!=='PAUSED';
  $('#lab-abort').disabled=!lab.active || lab.phase==='GAME_OVER';
  $('#lab-fault').hidden=!lab.fault;$('#lab-fault').textContent=lab.fault || '';
  const status=lab.active ? `${phaseNames[lab.phase] || lab.phase} · ${lab.execution==='RUNNING'?'идёт':lab.execution==='PAUSED'?'пауза':'безопасная остановка'} · День ${lab.day}, ночь ${lab.night} · ревизия ${lab.revision}` : 'Тестовая партия не создана. Сохраните настройки и создайте её.';
  $('#lab-status').textContent=status;
  const dealPlayer=lab.players.find(player=>player.seat===lab.dealSeat);
  const dealHelp=$('#lab-deal-help');
  dealHelp.hidden=lab.phase!=='DEAL' || lab.execution!=='RUNNING' || document.hidden;
  const dealRemote=`P${String(lab.dealSeat).padStart(2,'0')}`;
  dealHelp.textContent=dealHelp.hidden?'':!dealPlayer?.name
    ? `Игрок ${lab.dealSeat} из ${lab.players.length}: введите имя ниже и нажмите «Записать имя». Затем появится роль.`
    : lab.cardVisible
      ? `Игрок ${lab.dealSeat} из ${lab.players.length}: запомните роль и подтвердите её кнопкой OK на ${dealRemote}. В стандартном профиле это B4. После подтверждения появится ввод имени следующего игрока.`
      : `Карточка игрока №${lab.dealSeat} скрыта. Имя сохранено, но роль ещё не подтверждена. Выберите ${dealRemote} в панели ниже: нажмите Назад, чтобы снова открыть роль, затем OK, пока карточка видна. В стандартном профиле: B3 → B4. После этого можно записать следующего игрока.`;

  $('#lab-name-form').hidden=lab.phase!=='DEAL' || lab.execution!=='RUNNING' || Boolean(dealPlayer?.name);
  $('#lab-name-form label').firstChild.textContent=`Имя игрока №${lab.dealSeat}`;
  const card=$('#lab-card');card.hidden=document.hidden || !lab.cardVisible || !lab.cardRole || lab.execution!=='RUNNING';
  card.textContent=card.hidden?'':`Только для места №${lab.dealSeat}: ${gameRoles[lab.cardRole] || lab.cardRole}. Нажмите OK на P${String(lab.dealSeat).padStart(2,'0')}, когда запомнили роль. Если карточка скрылась — нажмите Назад.`;
  const privateBox=$('#lab-private');privateBox.hidden=document.hidden || lab.execution!=='RUNNING' || (!lab.window && card.hidden);
  const windowBox=$('#lab-window');windowBox.replaceChildren();
  const w=!document.hidden && lab.execution==='RUNNING'?lab.window:null;
  if(w){
    const title=document.createElement('h3');title.textContent=`${phaseNames[lab.phase] || w.kind}${w.role?' · '+(gameRoles[w.role] || w.role):''}${w.actor?' · место №'+w.actor:''}`;windowBox.append(title);
    const info=document.createElement('p');info.textContent=`${w.status==='announcing'?'Идёт голосовое объявление':'Окно ввода открыто'} · осталось ${Math.ceil(w.remainingMs/1000)} с`;windowBox.append(info);
    if(w.actors?.length){const actor=document.createElement('p');actor.textContent=`Тестовые активные пульты: ${w.actors.map(seat=>'P'+String(seat).padStart(2,'0')).join(', ')}`;windowBox.append(actor);}
    if(w.candidates?.length){const options=document.createElement('p');options.textContent=`Допустимые места для проверки: ${w.candidates.join(', ')}. Выбор: B2/B1 или номерная кнопка, затем B4.`;windowBox.append(options);}
    if(w.result){const result=document.createElement('p');result.textContent=`Приватный результат (тест): ${resultNames[w.result] || w.result}`;windowBox.append(result);}
    if(w.actors?.length){const rows=document.createElement('div');rows.className='lab-decisions';for(const seat of w.actors){const row=document.createElement('p');const decision=w.decisions?.[seat];const draft=w.drafts?.[seat];row.textContent=`P${String(seat).padStart(2,'0')}: ${decision?`принято — ${decision.reason}${decision.target?' №'+decision.target:''}`:draft===undefined?'не выбрано':draft===0?'выбран пропуск':'выбрано №'+draft}`;rows.append(row);}windowBox.append(rows);}
  }
  $('#lab-clock-controls').hidden=!w;
  $('#lab-skip').disabled=!w || w.status!=='active';
  const players=$('#lab-players');players.replaceChildren();
  for(const p of lab.players){const item=document.createElement('div');item.className='device';const heading=document.createElement('h3');heading.textContent=`№${p.seat} · P${String(p.seat).padStart(2,'0')} · ${p.name || 'имя не записано'}`;const line=document.createElement('p');line.textContent=`${p.alive?'Жив':'Выбыл'} · ${p.ready?'готов':'не готов'}${lab.finalRoles?.[p.seat]?' · '+(gameRoles[lab.finalRoles[p.seat]] || lab.finalRoles[p.seat]):''}`;item.append(heading,line);players.append(item);}
  const context=`${lab.gameId}/${lab.phase}/${lab.dealSeat}/${w?.id || 0}/${lab.players.filter(p=>p.ready).length}`;
  if(context!==lastLabContext){lastLabContext=context;const recommended=lab.phase==='DEAL'?lab.dealSeat:lab.phase==='READY'?lab.players.find(p=>!p.ready)?.seat:w?.actor || w?.actors?.find(seat=>!w.decisions?.[seat]);if(recommended)$('#lab-sim-device').value=String(recommended);}
}
function receive(view) {
  currentView = view;
  $('#stage').textContent = view.stage;
  $('#mode').textContent = view.mode === 'simulated' ? 'СИМУЛЯЦИЯ ВВОДА' : 'WINDOWS RAW INPUT';
  $('#sim-panel').hidden = view.mode !== 'simulated';
  if (!draft || (view.configRevision !== lastConfigRevision && !dirty)) {
    draft = structuredClone(view.config); renderFields(view.fields); renderPresets(view.presets); lastConfigRevision = view.configRevision;
  } else if (view.configRevision !== lastConfigRevision) { renderPresets(view.presets); lastConfigRevision = view.configRevision; }
  renderDiagnostics(view.diagnostics);
  renderLab(view.lab);
}
async function saveConfig(value = draft) {
  try {
    await command('saveConfig',{config:value}); dirty = false; draft = structuredClone(value); fillFields();
    $('#config-status').textContent = 'Настройки сохранены.';
    document.querySelectorAll('.field.invalid').forEach(node => { node.classList.remove('invalid'); node.querySelector('.error')?.remove(); });
    return true;
  } catch (error) {
    document.querySelectorAll('.field.invalid').forEach(node => { node.classList.remove('invalid'); node.querySelector('.error')?.remove(); });
    for (const issue of error.issues || []) { const node=[...document.querySelectorAll('.field')].find(field=>field.dataset.path===issue.path);if(node){node.classList.add('invalid');const message=document.createElement('small');message.className='error';message.textContent=issue.message;node.append(message);} }
    $('#config-status').textContent = `Ошибка сохранения: ${error.issues?.map(issue=>`${issue.path}: ${issue.message}`).join('; ') || error.message}`;
    return false;
  }
}
async function refresh() { const response=await api('/api/view');if(!response.ok)throw new Error('Не удалось обновить экран.');draft=null;receive(await response.json()); }
function downloadConfig() {
  const blob = new Blob([JSON.stringify(draft,null,2)],{type:'application/json'});
  const url = URL.createObjectURL(blob); const link = document.createElement('a'); link.href = url; link.download = 'mafia-host-config.json'; link.click(); setTimeout(() => URL.revokeObjectURL(url),1000);
}
function initControls() {
  bind('#shutdown','click',async()=>{if(!confirm('Завершить Mafia Host?'))return;try{const response=await api('/api/shutdown',{method:'POST'});if(!response.ok)throw new Error('Не удалось завершить приложение.');notice('Приложение завершает работу.');}catch(error){notice(error.message);}});
  document.querySelectorAll('[data-tab]').forEach(button => button.addEventListener('click', () => {
    for (const tab of document.querySelectorAll('[data-tab]')) tab.classList.toggle('selected',tab === button);
    for (const panel of ['devices','rules','lab']) $('#'+panel).hidden = panel !== button.dataset.tab;
  }));
  for(let i=5;i<=15;i++)$('#cal-count').append(option(String(i),String(i)));$('#cal-count').value='15';
  bind('#cal-mode','change',()=>{$('#cal-count-wrap').hidden=$('#cal-mode').value!=='numbers';});
  bind('#cal-start','click',async () => { try { await command('startCalibration',{connectionId:$('#cal-device').value,mode:$('#cal-mode').value,count:Number($('#cal-count').value)});notice('Калибровка начата.'); } catch(e) { notice(e.message); } });
  bind('#cal-cancel','click',async () => { try { await command('cancelCalibration');notice('Калибровка отменена.'); } catch(e) { notice(e.message); } });
  bind('#save-config','click',() => saveConfig());
  bind('#load-preset','click',async () => { if (dirty && !confirm('Несохранённые изменения будут потеряны. Загрузить пресет?')) return;try { await command('loadPreset',{name:$('#presets').value});dirty=false;await refresh();notice('Пресет загружен.'); } catch(e) { notice(e.message); } });
  bind('#save-preset','click',async () => { if (dirty) { notice('Сначала сохраните настройки.');return; }try { await command('savePreset',{name:$('#preset-name').value});notice('Пресет сохранён.'); } catch(e) { notice(e.message); } });
  bind('#export-config','click',async()=>{if(dirty&&!await saveConfig())return;downloadConfig();});
  bind('#import-config','change',async event => { const file=event.target.files?.[0];if (!file)return;try { const imported=JSON.parse(await file.text());await saveConfig(imported); } catch(e) { notice(`Импорт: ${e.message}`); }event.target.value=''; });
  bind('#reset-config','click',async () => { if (!confirm('Восстановить значения по умолчанию?'))return;try { await command('loadPreset',{name:'Домашняя, 7'});dirty=false;await refresh();notice('Значения по умолчанию восстановлены.'); } catch(e) { notice(e.message); } });
  const simSelect=$('#sim-device');for(let i=1;i<=15;i++)simSelect.append(option(String(i),`P${String(i).padStart(2,'0')}`));
  const buttons=$('#sim-buttons');for(let i=1;i<=17;i++) { const button=document.createElement('button');button.type='button';button.textContent=`B${i}`;button.addEventListener('click',async () => { await tap(`B${i}`); });buttons.append(button); }
  const labSelect=$('#lab-sim-device');for(let i=1;i<=15;i++)labSelect.append(option(String(i),`P${String(i).padStart(2,'0')}`));
  const labButtons=$('#lab-sim-buttons');for(let i=1;i<=17;i++){const button=document.createElement('button');button.type='button';button.textContent=`B${i}`;button.addEventListener('click',async()=>{button.disabled=true;try{await tap(`B${i}`,Number(labSelect.value),140);}finally{button.disabled=false;}});labButtons.append(button);}
  const labCommand=async(type,detail={})=>{try{await command(type,detail);return true;}catch(error){notice(error.message);return false;}};
  bind('#lab-start','click',()=>labCommand('startTestGame'));
  bind('#lab-pause','click',async()=>{voice.stop();if(await labCommand('testPause')){if(!document.hidden && currentView?.lab?.pauseClip)voice.preview(currentView.lab.pauseClip,'pause');}else{refresh().catch(error=>notice(error.message));}});
  bind('#lab-resume','click',()=>{if(currentView?.lab?.resumeClip){$('#lab-audio-status').textContent='Звучит объявление о продолжении…';voice.preview(currentView.lab.resumeClip,'resume');}});
  bind('#lab-abort','click',()=>{if(confirm('Прервать текущую тестовую партию?'))labCommand('testAbort');});
  bind('#lab-sound-check','click',()=>{if(currentView?.lab?.soundCheck){$('#lab-audio-status').textContent='Воспроизводится проверочная фраза…';voice.preview(currentView.lab.soundCheck);}});
  bind('#lab-skip','click',()=>labCommand('testSkip'));
  bind('#lab-name-form','submit',event=>{event.preventDefault();const name=$('#lab-name').value;labCommand('testName',{name}).then(ok=>{if(ok)$('#lab-name').value='';});});
  const keys={ArrowLeft:'B1',ArrowRight:'B2',Backspace:'B3',Enter:'B4'};
  $('#sim-panel').tabIndex=0;
  $('#sim-panel').addEventListener('keydown',event => { if (['INPUT','SELECT','BUTTON'].includes(event.target.tagName)) return;const channel=keys[event.key];if(channel&&!event.repeat){event.preventDefault();command('simulate',{index:Number(simSelect.value),channel,down:true}).catch(e=>notice(e.message));} });
  $('#sim-panel').addEventListener('keyup',event => {const channel=keys[event.key];if(channel){event.preventDefault();command('simulate',{index:Number(simSelect.value),channel,down:false}).catch(e=>notice(e.message));} });
  $('#lab-sim-panel').tabIndex=0;
  $('#lab-sim-panel').addEventListener('keydown',event=>{if(['INPUT','SELECT','BUTTON'].includes(event.target.tagName))return;const channel=keys[event.key];if(channel&&!event.repeat){event.preventDefault();command('simulate',{index:Number(labSelect.value),channel,down:true}).catch(e=>notice(e.message));}});
  $('#lab-sim-panel').addEventListener('keyup',event=>{const channel=keys[event.key];if(channel){event.preventDefault();command('simulate',{index:Number(labSelect.value),channel,down:false}).catch(e=>notice(e.message));}});
}
async function tap(channel,index=Number($('#sim-device').value),prepareMs=0) { try {if(prepareMs)await new Promise(resolve=>setTimeout(resolve,prepareMs));await command('simulate',{index,channel,down:true});await new Promise(resolve=>setTimeout(resolve,80));await command('simulate',{index,channel,down:false}); } catch(e) { notice(e.message); } }
async function start() {
  initControls();
  const bootstrap=location.hash.slice(1);
  if (bootstrap) {
    const response=await fetch('/api/session',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token:bootstrap})});
    history.replaceState(null,'',location.pathname);
    if (!response.ok) throw new Error((await response.text()).trim());
    tabToken=(await response.json()).tabToken;sessionStorage.setItem('mafia-tab-token',tabToken);
  }
  const response=await api('/api/view');if(!response.ok)throw new Error('Нет управляющей сессии. Запустите приложение снова.');
  receive(await response.json());
  streamEvents();
  setInterval(()=>api('/api/heartbeat',{method:'POST'}).catch(()=>{}),1000);
  document.addEventListener('visibilitychange',()=>{if(!document.hidden)return;voice.stop();$('#lab-private').hidden=true;$('#lab-card').textContent='';$('#lab-window').replaceChildren();if(currentView?.lab?.active && currentView.lab.execution==='RUNNING')command('testPause').catch(()=>{});});
  setInterval(()=>{if(currentView?.lab?.active && Date.now()-lastLabUpdate>3500)$('#lab-private').hidden=true;},1000);
}
async function streamEvents() {
  for (;;) {
    try {
      const response=await api('/api/events');if(!response.ok)throw new Error(`SSE: ${response.status}`);
      const reader=response.body.getReader();const decoder=new TextDecoder();let buffer='';
      for (;;) {
        const {value,done}=await reader.read();if(done)break;
        buffer+=decoder.decode(value,{stream:true});
        let cut;while((cut=buffer.indexOf('\n\n'))>=0) {const chunk=buffer.slice(0,cut);buffer=buffer.slice(cut+2);const line=chunk.split('\n').find(part=>part.startsWith('data: '));if(line)receive(JSON.parse(line.slice(6)));}
      }
      notice('Соединение с приложением прервано. Переподключение…');
    } catch (error) { notice(`Соединение: ${error.message}. Повтор…`); }
    await new Promise(resolve=>setTimeout(resolve,1000));
  }
}
start().catch(error=>notice(error.message));
