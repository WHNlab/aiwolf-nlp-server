import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile, readdir } from 'node:fs/promises';
import { todo, seatStatus, receipt } from '../static/lobby.js';
import { quickPayload, showPresets } from '../static/home.js';
import { remaining, museHtml, museGuide } from '../static/muse.js';
import { soundEngine, cues, eventCue } from '../static/sound.js';
import { outcome, newerCount, replayFrame, scenes } from '../static/replay.js';
import { rightPanelHtml } from '../static/owner.js';
import { escapeHtml } from '../static/common.js';
import { notice, resultHtml } from '../static/effects.js';

test('全モジュールをDOMなしで読み込め、相対参照の版は共通', async () => {
  const root = new URL('../static/', import.meta.url);
  const files = await readdir(root);
  for (const file of files.filter(f => f.endsWith('.js'))) {
    const url = new URL(file,root);
    const source = await readFile(url,'utf8');
    for (const [,path] of source.matchAll(/(?:from\s*|import\s*\(?\s*)['"](\.[^'"]+)['"]/g)) {
      assert.match(path,/^\.\/[^?]+\.js\?v=__ASSET_VERSION__$/);
      assert.ok(files.includes(path.slice(2).split('?')[0]));
    }
    await import(url.href + '?v=__ASSET_VERSION__');
  }
});

test('やることは失敗・本人の接続・空席・他人・開始の順', () => {
  const mine = {is_mine:true,rental_state:'failed'};
  const room = {seats:[mine,{}],viewer:{},open_seats:1};
  assert.match(todo(room),/再試行/);
  mine.rental_state = 'preparing';
  assert.match(todo(room),/自分/);
  mine.connected = true;
  assert.match(todo(room),/招待/);
  room.open_seats = 0;
  assert.match(todo(room),/ほか/);
  room.seats[1].connected = true;
  assert.match(todo(room),/部屋主/);
  room.viewer = {is_host:true,can_start:true};
  assert.match(todo(room),/開始しましょう/);
  assert.equal(new Set([{}, {user_name:'a'}, {connected:true}, mine, {rental_state:'failed'}].map(seatStatus)).size,5);
});

test('受付順で通信への同梱を判定し、期限は秒単位で切り上げる', () => {
  const a = {sent:2,delivered:1};
  assert.equal(receipt(1,a),'AIへの通信に同梱済み');
  assert.equal(receipt(2,a),'受付済み');
  assert.equal(receipt(3,a),'受付状況を確認中');
  assert.deepEqual([0,999,1000,1001].map(t => remaining(1000,t)),[1,1,0,0]);
});

test('クイック参加は人数不問、作成の既定はサーバ指定の人数', () => {
  assert.deepEqual(quickPayload(' あ '), {name:'あ',agent_source:'external',rental_name:'',rental_skill:'',agent_count:0});
  assert.equal(quickPayload('あ','rental').agent_source,'rental');
  const cards = {};
  showPresets([{agent_count:5},{agent_count:7,is_default:true,roles:{SEER:1}}],{cards,retry:{},submit:{}});
  assert.match(cards.innerHTML,/value="7" checked/);
  assert.match(cards.innerHTML,/占い師1/);
});

test('音は操作後のみ。設定保存・非表示・非対応・保存拒否', () => {
  let plays = 0;
  const host = {document:{},localStorage:{getItem(){return this.value},setItem(k,v){this.value=v}},
    AudioContext:class {
      state = 'running';
      currentTime = 0;
      createOscillator(){return {frequency:{},connect(){},start(){plays++},stop(){}}}
      createGain(){return {gain:{setValueAtTime(){},exponentialRampToValueAtTime(){}},connect(){}}}
    }};
  const audio = soundEngine(host);
  audio.play('seat');
  audio.unlock();
  audio.play('seat');
  audio.toggle();
  audio.play('seat');
  assert.equal(soundEngine(host).muted,true);
  audio.toggle();
  host.document.hidden = true;
  audio.play('seat');
  assert.equal(plays,1);
  const blocked = soundEngine({get localStorage(){throw Error()}});
  blocked.toggle();
  blocked.unlock();
  blocked.play('finish');
});

test('新着だけ鳴らし、初回・追いつき・発言・既読は無音', () => {
  const events = ['talk','execute','attack'].map((type,i)=>({type,seq:i+1}));
  const before = {status:'running'}, after = {status:'finished'};
  assert.deepEqual(cues(null,after,false),[]);
  assert.deepEqual(cues(before,after,true),[]);
  assert.deepEqual(cues(before,after,false),['finish']);
  assert.deepEqual(cues(after,after,false),[]);
  assert.deepEqual(events.map(e => eventCue(e)).filter(Boolean),['execute','attack']);
  assert.deepEqual(events.map(e => eventCue(e,2)).filter(Boolean),['attack']);
});

const room = {status:'finished',win_side:'WEREWOLF',viewer:{view_mode:'omniscient'},day:1,
  seats:[{agent_idx:1,is_mine:true,role:'VILLAGER',alive:false}],
  private_agent:{role:'VILLAGER',alive:false,knowledge:{},god_roles:[{name:'<狼>',role:'WEREWOLF'}]}};

test('推理中の限定情報は非表示。朝刊・ジャンプ先も護衛対象を伏せる', () => {
  const events = ['day','talk','whisper','vote','execute','divine_result','medium_result','guard','attack_vote','attack','owner_note','game_end']
    .map((type,i)=>({seq:i+1,day:1,type,to_idx:1,guarded:type==='attack',text:'非公開情報'}));
  const frame = replayFrame(room,events,11,false);
  assert.deepEqual(frame.events.map(e=>e.type),['day','talk','execute','attack']);
  assert.equal(frame.events.at(-1).to_idx,undefined);
  assert.doesNotMatch(notice(events[9],()=> '対象'),/対象|護衛/);
  assert.equal(frame.room.private_agent,null);
  assert.equal(frame.room.seats[0].role,'');
  assert.equal(frame.room.win_side,undefined);
  assert.equal(replayFrame(room,events,0,true).room.seats[0].role,'VILLAGER');
  assert.equal(replayFrame(room,events,0,true).room.seats[0].alive,true);
  assert.equal(replayFrame(room,events,3,true).events.length,3);
  assert.equal(replayFrame(room,events,12,false).room,room);
  assert.deepEqual(scenes(events),[['1日目 · 朝',1],['1日目 · 夜',3],['1日目 · 投票・追放',4],['決着',12]]);
  assert.equal(newerCount([...events,{type:'talk',seq:13}],events[1]),1);
});

test('死亡した村人に仲間を表示せず、全役職と仲間を区別しHTMLをエスケープ', () => {
  const panel = rightPanelHtml(room);
  assert.doesNotMatch(panel,/人狼の仲間|<狼>/);
  assert.match(panel,/神視点・全役職.*&lt;狼&gt;/);
  assert.match(rightPanelHtml({...room,private_agent:{role:'WEREWOLF',knowledge:{allies:['相棒']}}}),/人狼の仲間: 相棒/);
  assert.equal(escapeHtml(`<>&"'`),'&lt;&gt;&amp;&quot;&#39;');
});

test('狂人の勝敗と中断を区別', () => {
  assert.equal(outcome(room,'POSSESSED'),'勝利');
  assert.equal(outcome(room,'VILLAGER'),'敗北');
  assert.match(resultHtml(room),/人狼陣営の勝利.*|村人 · 敗北/);
  assert.doesNotMatch(resultHtml({...room,status:'aborted'}),/勝利|敗北/);
});

test('紙・選択カード・補足・警告の文字のコントラスト', async () => {
  const css = await readFile(new URL('../static/style.css',import.meta.url),'utf8');
  const colors = Object.fromEntries([...css.matchAll(/--([\w-]+):\s*#([\da-f]{6})/g)].map(([,key,v])=>[key,v]));
  const match = await readFile(new URL('../static/match.css', import.meta.url),'utf8');
  colors.matchMuted = match.match(/--ink-muted: #([\da-f]{6})/)[1];
  const luminance = key => colors[key].match(/../g).map(c=>parseInt(c,16)/255)
    .map(v=>v<=.04045?v/12.92:((v+.055)/1.055)**2.4).reduce((sum,x,i)=>sum+x*[.2126,.7152,.0722][i],0);
  for (const bg of ['mint','paper','canvas','paper-inset','purple','yellow','pink','blue']) {
    for (const fg of ['ink','ink-muted','matchMuted','mint-ink',...(bg==='pink'?['danger-ink']:[])]) {
      assert.ok((luminance(bg)+.05)/(luminance(fg)+.05)>=4.5,fg+' / '+bg);
    }
  }
});

test('Muse用の案内は全APIの絶対URLを示し、試合中に復帰できない席では発行しない', () => {
  const guide = museGuide({base_url:'https://game.example.org',viewer_url:'https://game.example.org/#/rooms/ROOM',code:'ABCDE-FGHIJ'});
  for (const path of ['join','wait?after=N&wait=30','act','state']) {
    assert.ok(guide.includes('https://game.example.org/agent/v1/' + path));
  }
  assert.ok(guide.includes('https://game.example.org/mcp'));
  assert.ok(guide.includes('https://game.example.org/#/rooms/ROOM'));
  assert.equal(guide.split('ABCDE-FGHIJ').length, 2);
  const data = {viewer:{can_invite_agent:true},seats:[{is_mine:true,source:'external',connected:true}]};
  assert.match(museHtml(data),/btn-muse/);
  data.viewer.can_invite_agent = false;
  assert.equal(museHtml(data),'');
  data.viewer.can_invite_agent = true;
  data.seats[0].source = 'rental';
  assert.equal(museHtml(data),'');
});

test('顔は6つの表情とルーム内の画像だけを表示し、外部URLや任意の属性は受け付けない', async () => {
  const { avatarHtml, expressions, avatarControls } = await import('../static/avatar.js');
  const images = Object.keys(expressions).map(expression=>avatarHtml({expression}));
  assert.equal(new Set(images).size,6);
  const seat = {is_mine:true,avatar_url:'/api/v1/rooms/ABCDE/avatars/s123/0123abc',expression:'think'};
  assert.match(avatarHtml(seat),/<img src="\/api\/v1\/rooms/);
  assert.match(avatarHtml(seat),/考え中/);
  assert.match(avatarControls({status:'running',seats:[seat]}),/写真を取り下げる/);
  assert.equal(avatarControls({status:'waiting',seats:[{}]}),'');
  for (const avatar_url of ['https://invalid.example','data:image/svg+xml;base64,AA','/api/v1/rooms/A/avatars/b/aa" onerror="do()']) {
    assert.doesNotMatch(avatarHtml({avatar_url,expression:'__proto__'}),/img src|onerror|__proto__/);
  }
});

test('リプレイは最終表情を先に見せず、公開発言に合わせてその時点の表情を復元する', () => {
  const timeline = [{type:'game_start'},{type:'talk',from_idx:1,expression:'smile'},{type:'whisper',from_idx:1,expression:'doubt'},{type:'game_end'}];
  const source = {...room,seats:[{...room.seats[0],expression:'surprise'}]};
  assert.equal(replayFrame(source,timeline,1,false).room.seats[0].expression,'');
  assert.equal(replayFrame(source,timeline,3,false).room.seats[0].expression,'smile');
  assert.equal(source.seats[0].expression,'surprise');
});

import { statsGuide, statsLabel } from '../static/profile.js';

test('勝率は0試合と全敗を区別し、Museに渡す案内ではキーをURLに含めない', () => {
  assert.match(statsLabel({games:0,win_rate:null}), /まだ/);
  assert.equal(statsLabel({games:2,wins:0,losses:2,win_rate:0}), '0勝 2敗 · 勝率 0%');
  const text = statsGuide('stats_secret','https://game.example');
  assert.match(text, /get_stats/);
  assert.match(text, /GET https:\/\/game\.example\/agent\/v1\/stats /);
  assert.match(text, /Authorization: Bearer/);
  assert.equal(text.match(/stats_secret/g).length,1);
  assert.doesNotMatch(text, /https:\/\/\S*stats_secret/);
});

test('対戦中の代打への交代は生存中の自席だけで操作でき、交代後は案内と再接続を隠す', () => {
  const seat = {is_mine:true,source:'external',alive:true,game_name:'ミナ'};
  const room = {status:'running',viewer:{},seats:[seat]};
  assert.match(rightPanelHtml(room), /id="handoff"/);
  assert.doesNotMatch(rightPanelHtml({...room,replaying:true}), /id="handoff"/);
  seat.alive = false;
  assert.doesNotMatch(rightPanelHtml(room), /id="handoff"/);
  seat.alive = true;
  seat.substitute = 'local';
  assert.match(rightPanelHtml(room), /自動代打に交代/);
  assert.doesNotMatch(rightPanelHtml(room), /id="handoff"|id="btn-muse"|id="consult-form"/);
  assert.match(resultHtml({...room,status:'finished'}), /途中から代打 · ミナ/);
});

import { replayTimeline, carryPosition } from '../static/replay.js';

test('推理再生中は囁きや役職行動を再生位置・効果音・場面ジャンプに数えず、最後に全記録を開く', () => {
  const events = ['day','talk','whisper','divine_result','attack_vote','guard','owner_note','execute','result','game_end']
    .map((type,i)=>({seq:i+1,type,day:1}));
  const visible = replayTimeline(events,false);
  assert.deepEqual(visible.map(e=>e.type),['day','talk','execute','game_end']);
  assert.deepEqual(scenes(visible),[['1日目 · 朝',1],['1日目 · 投票・追放',3],['決着',4]]);
  assert.equal(carryPosition(events,6,visible),2);
  assert.equal(carryPosition(visible,3,events),8);
  assert.deepEqual(replayTimeline(events,true), events);
  assert.deepEqual(replayFrame(room,visible,3,false,events).events,visible.slice(0,3));
  assert.deepEqual(replayFrame(room,visible,4,false,events).events,events);
});

test('レンタルの選択は最新の利用可否、残り枠、人数と対戦方式に従う', async () => {
  const {rentalLimit} = await import('../static/common.js');
  const caps = {available:true, total_slots:3, available_slots:2, supported_counts:[5], supported_modes:['turn']};
  assert.equal(rentalLimit(caps), 2);
  assert.equal(rentalLimit({...caps,available_slots:4}), 3);
  assert.equal(rentalLimit({...caps,available_slots:0}), 0);
  assert.equal(rentalLimit({...caps,available:false}), 0);
  assert.equal(rentalLimit(caps,7), 0);
  assert.equal(rentalLimit(caps,5,'freeform'), 0);
  assert.equal(rentalLimit({}), 0);
});
