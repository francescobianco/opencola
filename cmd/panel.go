package cmd

import (
	"encoding/json"
	"fmt"
	"github.com/francescobianco/opencola/ocp"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/francescobianco/opencola/llmq"
	"github.com/francescobianco/opencola/quest"
)

// runPanel serves a small read-only web page listing the quests on this
// machine, with their progress and latest cycles.
func runPanel(args []string) error {
	listen := "127.0.0.1:9903"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--listen":
			if i+1 >= len(args) {
				return fmt.Errorf("--listen requires an address, e.g. 0.0.0.0:9903")
			}
			i++
			listen = args[i]
		case "-h", "--help":
			fmt.Println("Usage: opencola panel [--listen host:port]   (default 127.0.0.1:9903)\n\nA read-only web page showing the quests on this machine.")
			return nil
		default:
			if cwd, err := os.Getwd(); err == nil && args[i] == "." {
				quest.Register(cwd)
				continue
			}
			return fmt.Errorf("unknown argument: %s", args[i])
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, panelHTML)
	})
	mux.HandleFunc("/api/quests", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(panelData())
	})
	mux.HandleFunc("/journal", func(w http.ResponseWriter, r *http.Request) {
		ws, name := r.URL.Query().Get("ws"), r.URL.Query().Get("name")
		for _, w2 := range quest.Workspaces() { // only registered quests are served
			if w2 != ws {
				continue
			}
			q, err := quest.Load(ws, name)
			if err != nil {
				break
			}
			data, err := os.ReadFile(q.JournalPath())
			if err != nil {
				break
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	})

	fmt.Printf("opencola panel on http://%s\n", listen)
	srv := &http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

type panelQuest struct {
	Workspace string        `json:"workspace"`
	Name      string        `json:"name"`
	Objective string        `json:"objective"`
	Running   bool          `json:"running"`
	State     quest.State   `json:"state"`
	Direction string        `json:"direction"`
	Notes     string        `json:"notes"`
	Recent    []string      `json:"recent"`
	Calls     []llmq.Ticket `json:"calls"` // the quest's model calls, running or queued
}

// panelSession is a detached OCP session as the panel shows it.
type panelSession struct {
	Info  sessionInfo    `json:"info"`
	State *ocp.HubStatus `json:"state,omitempty"`
	Calls []llmq.Ticket  `json:"calls"`
}

type panelEngine struct {
	llmq.Queue
	Slots []engineSlot `json:"slots"` // live, from the engine itself
	Error string       `json:"error,omitempty"`
}

type engineSlot struct {
	ID         int  `json:"id"`
	Processing bool `json:"processing"`
	Decoded    int  `json:"decoded"`
}

func panelData() map[string]any {
	queues := llmq.Snapshot()
	engines := make([]panelEngine, 0, len(queues))
	for _, q := range queues {
		e := panelEngine{Queue: q}
		e.Slots, e.Error = liveEngineSlots(q.Meta.BaseURL)
		engines = append(engines, e)
	}
	quests := []panelQuest{}
	for _, ws := range quest.Workspaces() {
		for _, q := range quest.List(ws) {
			st := q.State()
			pq := panelQuest{
				Workspace: ws, Name: q.Name, Objective: q.Objective, Running: st.Running(),
				State: st, Direction: q.Direction(), Notes: q.Notes(), Recent: q.RecentCycles(3), Calls: []llmq.Ticket{},
			}
			for _, e := range queues {
				for _, t := range append(append([]llmq.Ticket{}, e.Running...), e.Waiting...) {
					if t.Owner == q.Name && t.Workspace == ws {
						pq.Calls = append(pq.Calls, t)
					}
				}
			}
			quests = append(quests, pq)
		}
	}
	sessions := []panelSession{}
	for _, info := range allSessions() {
		ps := panelSession{Info: info, Calls: []llmq.Ticket{}}
		if st, ok := loadSessionState(info.Name); ok {
			ps.State = &st
		}
		for _, e := range queues {
			for _, t := range append(append([]llmq.Ticket{}, e.Running...), e.Waiting...) {
				if t.Owner == info.Name && t.Workspace == info.Workspace {
					ps.Calls = append(ps.Calls, t)
				}
			}
		}
		sessions = append(sessions, ps)
	}
	return map[string]any{"now": time.Now(), "quests": quests, "sessions": sessions, "engines": engines}
}

// liveEngineSlots asks a llama.cpp engine what its slots are doing: a token
// counter that moves even when no OpenCola process reports.
func liveEngineSlots(baseURL string) ([]engineSlot, string) {
	root := strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
	if root == "" || strings.HasPrefix(root, "unix://") {
		return nil, ""
	}
	client := http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(root + "/slots")
	if err != nil {
		return nil, "engine unreachable"
	}
	defer resp.Body.Close()
	var raw []struct {
		ID           int  `json:"id"`
		IsProcessing bool `json:"is_processing"`
		NextToken    []struct {
			NDecoded int `json:"n_decoded"`
		} `json:"next_token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&raw) != nil {
		return nil, ""
	}
	out := make([]engineSlot, 0, len(raw))
	for _, s := range raw {
		es := engineSlot{ID: s.ID, Processing: s.IsProcessing}
		if len(s.NextToken) > 0 {
			es.Decoded = s.NextToken[0].NDecoded
		}
		out = append(out, es)
	}
	return out, ""
}

const panelHTML = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>OpenCola</title>
<style>
:root{color-scheme:light dark;--bg:#0f1115;--card:#171a21;--fg:#e6e8ec;--mute:#8b93a1;--line:#262b35;--ok:#3fb950;--warn:#d29922;--acc:#58a6ff;--pre:#a371f7}
@media (prefers-color-scheme:light){:root{--bg:#f6f7f9;--card:#fff;--fg:#1c2128;--mute:#5f6b7a;--line:#e1e4e8}}
*{box-sizing:border-box}body{margin:0;font:14px/1.5 ui-sans-serif,system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg)}
header{padding:16px 24px;border-bottom:1px solid var(--line);display:flex;align-items:baseline;gap:12px;flex-wrap:wrap}
h1{font-size:17px;margin:0}header span{color:var(--mute);font-size:12px;font-variant-numeric:tabular-nums}
main{padding:18px 24px;display:grid;gap:14px;max-width:1100px}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:14px 18px}
.top{display:flex;gap:10px;align-items:center;flex-wrap:wrap}.name{font-weight:600;font-size:15px}
.dot{width:9px;height:9px;border-radius:50%;background:var(--mute)}.dot.run{background:var(--ok);animation:pulse 1.6s infinite}.dot.pause{background:var(--warn)}
@keyframes pulse{0%{box-shadow:0 0 0 0 #3fb95066}70%{box-shadow:0 0 0 7px #3fb95000}100%{box-shadow:0 0 0 0 #3fb95000}}
.badge{font-size:11px;color:var(--mute);border:1px solid var(--line);border-radius:99px;padding:1px 8px}
.obj{margin:6px 0 8px}
.live{font:13px/1.6 ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--bg);border:1px solid var(--line);border-radius:6px;padding:8px 10px;margin:8px 0;font-variant-numeric:tabular-nums}
.live .k{display:inline-block;min-width:92px;font-weight:600}.gen{color:var(--ok)}.pre{color:var(--pre)}.q{color:var(--warn)}.tool{color:var(--acc)}.idle{color:var(--mute)}
.pbar{height:4px;background:var(--line);border-radius:2px;overflow:hidden;margin:4px 0}.pbar i{display:block;height:100%;background:var(--pre)}
.stats{display:flex;gap:16px;flex-wrap:wrap;color:var(--mute);font-size:12px;margin:6px 0;font-variant-numeric:tabular-nums}.stats b{color:var(--fg);font-weight:600}
.bar{height:6px;background:var(--line);border-radius:3px;overflow:hidden;margin:6px 0 10px}.bar i{display:block;height:100%;background:var(--ok)}
details{margin-top:6px}summary{cursor:pointer;color:var(--mute);font-size:12px}
pre{white-space:pre-wrap;font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--bg);border:1px solid var(--line);border-radius:6px;padding:10px;margin:6px 0;max-height:320px;overflow:auto}
.dir{font-size:13px;margin:4px 0}.dir b{color:var(--warn)}a{color:var(--acc)}.empty{color:var(--mute)}
h2{font-size:13px;margin:0 0 6px;color:var(--mute);font-weight:600;text-transform:uppercase;letter-spacing:.04em}
</style></head><body>
<header><h1>OpenCola</h1><span id="upd"></span></header>
<main><div id="engines"></div><div id="sessions" style="display:grid;gap:14px"></div><div id="list" style="display:grid;gap:14px"><p class="empty">loading…</p></div></main>
<script>
const esc=s=>String(s??"").replace(/[&<>"]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]));
let skew=0;const now=()=>Date.now()+skew;
const zero=t=>!t||t.startsWith("0001");
const secs=t=>zero(t)?0:Math.max(0,(now()-new Date(t))/1000);
const dur=s=>s<60?s.toFixed(0)+"s":s<3600?Math.floor(s/60)+"m"+String(Math.floor(s%60)).padStart(2,"0")+"s":Math.floor(s/3600)+"h"+String(Math.floor(s%3600/60)).padStart(2,"0")+"m";
const ago=t=>zero(t)?"—":dur(secs(t))+" ago";
const tok=n=>n>=1e6?(n/1e6).toFixed(2)+"M":n>=1e4?(n/1e3).toFixed(1)+"k":String(n||0);
function callLine(c){
 if(c.phase==="queued")return '<span class="k q">queued #'+c.position+'</span> '+esc(c.lane)+' call waiting for the model · '+dur(secs(c.queued));
 const run=dur(secs(c.started)),beat=secs(c.updated);
 const stale=beat>10?' <span class="q">(no update for '+dur(beat)+')</span>':'';
 if(c.phase==="generating"){const el=Math.max(.1,(new Date(c.last_token)-new Date(c.first_token))/1000);
  return '<span class="k gen">generating</span> '+esc(c.lane)+' · <b>'+c.generated+'</b> tokens · '+(c.generated>1?(c.generated/el).toFixed(1)+' tok/s · ':'')+'last token '+dur(secs(c.last_token))+' ago · call '+run+stale}
 let p='';if(c.prompt_total){const new_=Math.max(1,c.prompt_total-(c.prompt_cached||0)),done=Math.max(0,(c.prompt_done||0)-(c.prompt_cached||0)),pc=Math.min(100,100*done/new_);
  p=' · <b>'+tok(done)+'</b> / '+tok(new_)+' new tokens ('+pc.toFixed(0)+'%)'+(c.prompt_cached?' · '+tok(c.prompt_cached)+' cached':'')+'<div class="pbar"><i style="width:'+pc+'%"></i></div>'}
 else p=' · reading the prompt';
 return '<span class="k pre">prefill</span> '+esc(c.lane)+p+' · '+run+stale}
function engineCard(e){
 const m=e.meta;const sl=(e.slots||[]).map(s=>'slot '+s.id+': '+(s.processing?'<span class="gen">busy · '+s.decoded+' tokens decoded</span>':'<span class="idle">idle</span>')).join(' · ');
 const rows=e.running.concat(e.waiting).map(c=>'<div><b>'+esc(c.owner)+'</b> · '+callLine(c)+'</div>').join('');
 return '<section class="card"><h2>Engine</h2><div class="top"><span class="name">'+esc(m.model)+'</span><span class="badge">'+esc(m.base_url)+'</span><span class="badge">'+m.slots+' slot'+(m.slots>1?'s':'')+'</span><span class="badge">'+e.running.length+' running · '+e.waiting.length+' queued</span></div>'+
 '<div class="live">'+(sl?'<div>'+sl+'</div>':'')+(e.error?'<div class="q">'+esc(e.error)+'</div>':'')+(rows||'<div class="idle">no OpenCola call in progress</div>')+'</div></section>'}
function questCard(q){const s=q.state,c=s.cycles||0,p=c?Math.round(100*(s.progress||0)/c):0;
 const st=q.running?(s.paused?"pause":"run"):"";const label=q.running?(s.paused?"paused":"running"):"stopped";
 let live='';
 if(q.running){
  const calls=(q.calls||[]).map(callLine).map(x=>'<div>'+x+'</div>').join('');
  const act='<div><span class="k tool">doing</span> '+esc(s.activity||'—')+(zero(s.activity_at)?'':' · for '+dur(secs(s.activity_at)))+'</div>';
  const cyc=zero(s.cycle_started)?'':'<div><span class="k idle">cycle '+(c+1)+'</span> running for '+dur(secs(s.cycle_started))+'</div>';
  live='<div class="live">'+(calls||'<div><span class="k idle">model</span> <span class="idle">no call right now (tools or bookkeeping)</span></div>')+act+cyc+'</div>'}
 const recent=(q.recent||[]).slice().reverse().map(r=>"<pre>"+esc(r)+"</pre>").join("");
 return '<section class="card"><div class="top"><span class="dot '+st+'"></span><span class="name">'+esc(q.name)+'</span>'+
 '<span class="badge">'+label+'</span>'+(s.clients?'<span class="badge">'+s.clients+' attached</span>':'')+'<span class="badge">'+esc(q.workspace)+'</span></div>'+
 '<div class="obj">'+esc(q.objective)+'</div>'+live+
 (q.direction?'<div class="dir"><b>direction:</b> '+esc(q.direction)+'</div>':'')+
 '<div class="stats"><span><b>'+c+'</b> cycles</span><span><b>'+p+'%</b> progress ('+(s.progress||0)+')</span><span><b>'+(s.failures||0)+'</b> failed</span><span><b>'+(s.model_calls||0)+'</b> model calls</span>'+
 '<span><b>'+tok(s.generated_tokens)+'</b> generated</span><span><b>'+tok(s.prompt_tokens)+'</b> prompt ('+tok(s.cached_tokens)+' cached)</span><span>model time <b>'+dur(s.seconds||0)+'</b></span><span>last cycle <b>'+ago(s.last_cycle)+'</b></span></div>'+
 (s.branch?'<div class="stats"><span>branch <b>'+esc(s.branch)+'</b></span><span><b>'+(s.commits||0)+'</b> commits</span>'+(s.remote?'<span>pushed <b>'+ago(s.last_push)+'</b> → '+esc(s.remote)+'</span>':'<span>local only</span>')+(s.push_error?'<span style="color:var(--warn)">push failed: '+esc(s.push_error)+'</span>':'')+'</div>':'')+
 '<div class="bar"><i style="width:'+p+'%"></i></div>'+(s.last_done?'<div><b>last:</b> '+esc(s.last_done)+'</div>':'')+
 '<details'+(q.running?' open':'')+'><summary>latest cycles</summary>'+(recent||'<p class="empty">none yet</p>')+'</details>'+
 '<details><summary>notes</summary><pre>'+esc(q.notes||"—")+'</pre></details>'+
 '<div style="margin-top:8px;font-size:12px"><a href="journal?ws='+encodeURIComponent(q.workspace)+'&name='+encodeURIComponent(q.name)+'" target="_blank">full journal</a></div></section>'}
function sessionCard(x){const i=x.info,s=x.state||{},jobs=s.jobs||[];
 const st=i.alive?"run":"";const label=i.alive?"running":"stopped";
 let live='';
 if(i.alive){
  const calls=(x.calls||[]).map(callLine).map(v=>'<div>'+v+'</div>').join('');
  const js=jobs.map(j=>'<div><span class="k tool">'+esc(j.lane)+' '+esc(j.id)+'</span> '+(j.preview?'“'+esc(j.preview)+'” · ':'')+(j.step?'step <b>'+j.step+'</b> · ':'')+esc(j.doing||'starting')+' · for '+dur(secs(j.started))+'</div>').join('');
  const stale=!zero(s.updated)&&secs(s.updated)>20?'<div class="q">no state update for '+dur(secs(s.updated))+'</div>':'';
  live='<div class="live">'+(js||'<div><span class="k idle">idle</span> <span class="idle">waiting for work</span></div>')+calls+
   (s.activity?'<div><span class="k idle">last</span> '+esc(s.activity)+' · '+ago(s.activity_at)+'</div>':'')+stale+'</div>'}
 const lj=s.last_job;
 const last=lj?'<div><b>last job:</b> '+esc(lj.lane)+' '+esc(lj.id)+' · '+(lj.ok?'<span class="gen">ok</span>':'<span class="q">'+esc(lj.error||'failed')+'</span>')+(lj.seconds?' · '+dur(lj.seconds):'')+' · '+ago(lj.ended)+(lj.result?'<pre>'+esc(lj.result)+'</pre>':'')+'</div>':'';
 return '<section class="card"><div class="top"><span class="dot '+st+'"></span><span class="name">'+esc(i.name)+'</span><span class="badge">session</span>'+
 '<span class="badge">'+label+'</span>'+(i.alive?'<span class="badge">pid '+i.pid+' · up '+dur(secs(i.started))+'</span>':'<span class="badge">stopped '+ago(i.stopped)+'</span>')+
 (s.clients?'<span class="badge">'+s.clients+' attached</span>':'')+'<span class="badge">'+esc(i.workspace)+'</span></div>'+live+
 '<div class="stats"><span><b>'+(s.done||0)+'</b> jobs done</span><span><b>'+(s.failed||0)+'</b> failed</span><span><b>'+(s.seq||0)+'</b> messages</span><span>started <b>'+ago(i.started)+'</b></span></div>'+last+
 (i.alive?'<div style="margin-top:6px;font-size:12px;color:var(--mute)">attach: <code>opencola ocp attach '+esc(i.name)+' --from '+(s.seq||0)+'</code></div>':'')+'</section>'}
let data=null,okAt=0;
function render(){if(!data)return;
 document.getElementById("engines").innerHTML=(data.engines||[]).map(engineCard).join("");
 const ss=data.sessions||[],live=ss.filter(x=>x.info.alive),old=ss.filter(x=>!x.info.alive).slice(0,5);
 const sel=document.getElementById("sessions"),wasOpen=!!sel.querySelector("details.old[open]");
 sel.innerHTML=ss.length?'<h2>Sessions</h2>'+live.map(sessionCard).join("")+(old.length?'<details class="old"'+(wasOpen?' open':'')+'><summary>'+old.length+' stopped session'+(old.length>1?'s':'')+'</summary><div style="display:grid;gap:14px;margin-top:8px">'+old.map(sessionCard).join("")+'</div></details>':''):'';
 const qs=data.quests||[];const el=document.getElementById("list");
 if(!qs.length){el.innerHTML='<h2>Quests</h2><p class="empty">No quests yet. Start one with <code>opencola quest &lt;name&gt; "&lt;objective&gt;"</code>.</p>';}
 else{qs.sort((a,b)=>(b.running-a.running)||a.name.localeCompare(b.name));
  const open=[...el.querySelectorAll("details")].map(d=>d.open);el.innerHTML='<h2>Quests</h2>'+qs.map(questCard).join("");
  if(open.length)el.querySelectorAll("details").forEach((d,i)=>{if(i<open.length)d.open=open[i]})}
 document.getElementById("upd").textContent=new Date(now()).toLocaleTimeString()+" · data "+((Date.now()-okAt)/1000).toFixed(0)+"s old"}
async function load(){try{const r=await fetch("api/quests",{cache:"no-store"});data=await r.json();skew=new Date(data.now)-Date.now();okAt=Date.now()}
 catch(e){document.getElementById("upd").textContent="panel offline: "+e}render()}
load();setInterval(load,2000);setInterval(render,1000);
</script></body></html>`
