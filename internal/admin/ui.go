package admin

const pageHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>FeverBridge Admin</title>
<style>
:root{font-family:system-ui,-apple-system,sans-serif;color:#171717;background:#fafafa}body{max-width:1180px;margin:32px auto;padding:0 18px}h1{margin-bottom:4px}.muted{color:#666}.card{background:#fff;border:1px solid #ddd;border-radius:12px;padding:18px;margin:18px 0}label{display:block;font-size:13px;font-weight:600;margin:10px 0 4px}input,select,button{font:inherit}input[type=text],input[type=url],select{box-sizing:border-box;width:100%;padding:9px;border:1px solid #bbb;border-radius:7px}.row{display:grid;grid-template-columns:1fr 1fr;gap:12px}.checks{display:flex;gap:20px;margin:14px 0}.checks label{font-weight:500;margin:0}button{padding:8px 12px;border-radius:7px;border:1px solid #aaa;background:#f5f5f5;cursor:pointer}.primary{background:#111;color:#fff;border-color:#111}.danger{color:#a00}.actions{display:flex;gap:8px;align-items:center;margin-top:14px}table{width:100%;border-collapse:collapse}th,td{text-align:left;padding:10px 8px;border-bottom:1px solid #eee;vertical-align:top}code{font-size:12px}#status{white-space:pre-wrap;background:#f4f4f4;border-radius:8px;padding:10px;min-height:20px}.pill{display:inline-block;padding:2px 7px;border-radius:999px;background:#eee;font-size:12px}.notice{padding:10px 12px;background:#fff8d8;border:1px solid #eadb88;border-radius:8px;margin-top:12px}.state-ready{background:#e6f6ea}.state-processing{background:#fff3c4}.state-failed{background:#fde8e8}.state-idle{background:#eee}@media(max-width:760px){.row{grid-template-columns:1fr}table{font-size:13px}.hide-small{display:none}}
</style>
</head>
<body>
<h1>FeverBridge</h1>
<p class="muted">Private RSS / Fever bridge. PostgreSQL 模式下配置和轻量状态直接持久化，无需重新部署；近期正文、译文和加工进度保存在 PostgreSQL（自动清理）。</p>
<section class="card">
<h2>添加 / 编辑消息源</h2>
<form id="source-form">
<div class="row"><div><label for="id">ID</label><input id="id" name="id" type="text" placeholder="my-feed" required></div><div><label for="title">标题</label><input id="title" name="title" type="text" placeholder="My Feed" required></div></div>
<label for="url">网站或 Feed URL</label><div class="actions"><input id="url" name="url" type="url" placeholder="https://example.com/feed.xml" required><button type="button" id="probe">Probe</button></div>
<div class="row"><div><label for="group">分组</label><input id="group" name="group" type="text" value="Subscriptions"></div><div><label for="plugin">专用 Source 插件</label><select id="plugin" name="plugin"><option value="">通用 RSS/Atom</option></select></div></div>
<div class="row"><div><label for="fulltext_plugin">全文解析插件</label><select id="fulltext_plugin" name="fulltext_plugin"><option value="morss-lite">morss-lite</option></select></div><div><label for="selector">正文 Selector（可选）</label><input id="selector" name="selector" type="text" placeholder="例如 article、.article-body"></div></div>
<div class="checks"><label><input id="full_text" type="checkbox"> 使用全文插件抓取原文全文</label><label><input id="bilingual" type="checkbox"> 英文自动翻译（中英对照）</label></div>
<p class="muted">普通 RSS/Atom 勾选全文后：读取 Feed → 打开每篇文章链接 → 使用所选全文插件（默认 morss-lite）提取正文 → Fever / 私有 RSS 客户端直接读取全文。</p>
<div id="translation-note" class="notice" hidden>中英对照已开启，但当前没有配置 Gemini / Cloudflare / Azure 翻译服务。</div>
<div class="actions"><button class="primary" type="submit">保存</button><button type="button" id="reset-button">清空</button><span id="mode" class="pill">新增</span></div>
</form>
</section>
<section class="card"><h2>状态</h2><button type="button" id="refresh-status">刷新状态</button><div id="status">Loading…</div><p id="runtime-stats" class="muted"></p></section>
<section class="card">
<h2>已配置消息源</h2>
<table><thead><tr><th>ID / 标题</th><th>加工状态</th><th class="hide-small">分组</th><th>类型</th><th class="hide-small">URL</th><th>操作</th></tr></thead><tbody id="sources"></tbody></table>
</section>
<script src="/admin/app.js?v=4" defer></script>
</body></html>`

const appJS = `
const $ = s => document.querySelector(s);
let sources = [];
let sourceStates = {};
let progress = {};
let editing = null;
let translationConfigured = false;
let backend = 'memory';
let defaultFulltextPlugin = 'morss-lite';
function esc(v){return String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));}
function setStatus(v){$('#status').textContent=typeof v==='string'?v:JSON.stringify(v,null,2);}
async function api(url,opts={}){const r=await fetch(url,opts);const text=await r.text();let data;try{data=JSON.parse(text)}catch{data=text}if(!r.ok)throw new Error(typeof data==='string'?data:(data.error||JSON.stringify(data)));return data;}
function pluginLabel(id){if(id==='reuters-radar')return 'Reuters Radar（免费：GDELT + Google News）';if(id==='reuters-china')return 'Reuters China（授权源）';return id;}
function fulltextLabel(id){if(id==='morss-lite')return 'morss-lite（推荐）';return id;}
function stateCell(id){const s=sourceStates[id];if(!s)return '<span class="pill state-idle">memory</span>';const st=s.state||'idle';let detail='';if(s.last_success_at)detail='<br><small>成功 '+esc(new Date(s.last_success_at).toLocaleString())+'</small>';if(st==='failed'&&s.last_error)detail='<br><small title="'+esc(s.last_error)+'">'+esc(String(s.last_error).slice(0,70))+'</small>';const p=progress[id];if(p){detail+='<br><small>已完成 '+esc(p.ready)+' · 待处理 '+esc(p.pending)+'</small>';}else if(s.item_count)detail+='<br><small>'+esc(s.item_count)+' items</small>';return '<span class="pill state-'+esc(st)+'">'+esc(st)+'</span>'+detail;}
function render(){
  let html='';
  for(const s of sources){
    const type=s.Plugin?'<span class="pill">'+esc(s.Plugin)+'</span>':'RSS/Atom';
    const bilingual=s.Bilingual?' <span class="pill">中英</span>':'';
    const engine=s.FullTextPlugin||defaultFulltextPlugin;
    const full=s.FullText?' <span class="pill">全文 · '+esc(engine)+'</span>':'';
    html+='<tr><td><strong>'+esc(s.ID)+'</strong><br>'+esc(s.Title)+'</td><td>'+stateCell(s.ID)+'</td><td class="hide-small">'+esc(s.Group)+'</td><td>'+type+full+bilingual+'</td><td class="hide-small"><a href="'+esc(s.URL)+'" rel="noreferrer">'+esc(s.URL)+'</a></td><td><button data-edit="'+esc(s.ID)+'">编辑</button> <button class="danger" data-del="'+esc(s.ID)+'">删除</button></td></tr>';
  }
  $('#sources').innerHTML=html;
  document.querySelectorAll('[data-edit]').forEach(b=>b.onclick=()=>edit(b.dataset.edit));
  document.querySelectorAll('[data-del]').forEach(b=>b.onclick=()=>removeSource(b.dataset.del));
}
async function loadPlugins(){try{const d=await api('/admin/api/plugins');translationConfigured=!!d.translation_configured;defaultFulltextPlugin=d.default_fulltext_plugin||'morss-lite';const p=$('#plugin');const current=p.value;let options='<option value="">通用 RSS/Atom</option>';for(const id of (d.plugins||[])){options+='<option value="'+esc(id)+'">'+esc(pluginLabel(id))+'</option>';}p.innerHTML=options;p.value=current;const fp=$('#fulltext_plugin');const fcurrent=fp.value||defaultFulltextPlugin;let foptions='';for(const id of (d.fulltext_plugins||[])){foptions+='<option value="'+esc(id)+'">'+esc(fulltextLabel(id))+'</option>';}if(!foptions)foptions='<option value="morss-lite">morss-lite</option>';fp.innerHTML=foptions;fp.value=[...fp.options].some(o=>o.value===fcurrent)?fcurrent:defaultFulltextPlugin;updateFulltextControls();updateTranslationNote();}catch(e){setStatus(e.message)}}
async function loadRuntime(){try{const r=await api('/admin/api/status');const s=r.database;$('#runtime-stats').textContent=s?('数据库：'+(r.database_ok?'正常':'异常')+'；容量 '+(s.database_bytes/1048576).toFixed(2)+' MiB；已就绪 '+s.ready_articles+' 篇，待处理 '+s.pending_articles+' 篇，翻译分块 '+s.translation_chunks+' 个。'):(r.status==='degraded'?'数据库统计暂不可用。':'');}catch(e){$('#runtime-stats').textContent='运行统计暂不可用。';}}
async function load(){void loadRuntime();try{const d=await api('/admin/api/sources');sources=d.sources||[];sourceStates=d.states||{};progress=d.progress||{};backend=d.backend||'memory';render();if(backend==='postgresql')setStatus('持久化：PostgreSQL。已加载 '+sources.length+' 个订阅源，保存立即生效；数据库保存近期加工进度、正文和完整译文；失败条目自动重试。');else if(backend==='github')setStatus('持久化：GitHub fallback。设置 DATABASE_URL 后会切换到 PostgreSQL。');else setStatus('只读/内存模式：请配置 DATABASE_URL 或 GitHub persistence。');}catch(e){setStatus(e.message)}}
function edit(id){const s=sources.find(x=>x.ID===id);if(!s)return;editing=id;$('#id').value=s.ID;$('#id').disabled=true;$('#title').value=s.Title;$('#url').value=s.URL;$('#group').value=s.Group||'Subscriptions';$('#selector').value=s.Selector||'';$('#plugin').value=s.Plugin||'';$('#full_text').checked=!!s.FullText;$('#fulltext_plugin').value=s.FullTextPlugin||defaultFulltextPlugin;$('#bilingual').checked=!!s.Bilingual;$('#mode').textContent='编辑 '+id;updateFulltextControls();updateTranslationNote();window.scrollTo({top:0,behavior:'smooth'});}
function resetForm(){editing=null;HTMLFormElement.prototype.reset.call($('#source-form'));$('#group').value='Subscriptions';$('#full_text').checked=false;$('#bilingual').checked=false;$('#fulltext_plugin').value=defaultFulltextPlugin;$('#id').disabled=false;$('#mode').textContent='新增';updateFulltextControls();updateTranslationNote();}
function payload(){const sourcePlugin=$('#plugin').value;const fullText=$('#full_text').checked;return {ID:$('#id').value.trim(),Title:$('#title').value.trim(),URL:$('#url').value.trim(),Group:$('#group').value.trim()||'Subscriptions',FullText:fullText,FullTextPlugin:(fullText&&!sourcePlugin)?($('#fulltext_plugin').value||defaultFulltextPlugin):'',Selector:$('#selector').value.trim(),Plugin:sourcePlugin,Bilingual:$('#bilingual').checked};}
function updateTranslationNote(){$('#translation-note').hidden=!($('#bilingual').checked&&!translationConfigured);}
function updateFulltextControls(){const generic=!$('#plugin').value;$('#fulltext_plugin').disabled=!$('#full_text').checked||!generic;}
$('#bilingual').onchange=updateTranslationNote;
$('#full_text').onchange=updateFulltextControls;
$('#plugin').onchange=updateFulltextControls;
$('#source-form').onsubmit=async ev=>{ev.preventDefault();try{const p=payload();const target=editing?'/admin/api/sources/'+encodeURIComponent(editing):'/admin/api/sources';const method=editing?'PUT':'POST';const d=await api(target,{method,headers:{'content-type':'application/json'},body:JSON.stringify(p)});setStatus(d);resetForm();await load();}catch(e){setStatus(e.message)}};
$('#reset-button').onclick=resetForm;
$('#refresh-status').onclick=load;
$('#probe').onclick=async()=>{const u=$('#url').value.trim();if(!u)return;try{setStatus('Probing…');const d=await api('/admin/api/probe',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({url:u})});setStatus(d);if(d.plugin_suggestion){$('#plugin').value=d.plugin_suggestion;if(d.plugin_suggestion==='reuters-radar'){$('#id').value=$('#id').value||'reuters-china';$('#title').value=$('#title').value||'Reuters China / 路透中国';$('#group').value='News';$('#full_text').checked=false;$('#bilingual').checked=true;updateFulltextControls();updateTranslationNote();}}else if(d.discovered_feed){$('#url').value=d.discovered_feed;}}catch(e){setStatus(e.message)}};
async function removeSource(id){if(!confirm('删除 '+id+'？'))return;try{const d=await api('/admin/api/sources/'+encodeURIComponent(id),{method:'DELETE'});setStatus(d);await load();}catch(e){setStatus(e.message)}}
try { resetForm(); } catch (e) { setStatus('表单初始化失败：'+e.message); }
Promise.all([loadPlugins(),load()]);
`
