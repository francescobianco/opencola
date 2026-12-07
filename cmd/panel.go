package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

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
		_ = json.NewEncoder(w).Encode(panelQuests())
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
	Workspace string      `json:"workspace"`
	Name      string      `json:"name"`
	Objective string      `json:"objective"`
	Running   bool        `json:"running"`
	State     quest.State `json:"state"`
	Direction string      `json:"direction"`
	Notes     string      `json:"notes"`
	Recent    []string    `json:"recent"`
}

func panelQuests() []panelQuest {
	out := []panelQuest{}
	for _, ws := range quest.Workspaces() {
		for _, q := range quest.List(ws) {
			st := q.State()
			out = append(out, panelQuest{
				Workspace: ws, Name: q.Name, Objective: q.Objective, Running: st.Running(),
				State: st, Direction: q.Direction(), Notes: q.Notes(), Recent: q.RecentCycles(3),
			})
		}
	}
	return out
}

const panelHTML = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>OpenCola quests</title>
<style>
:root{color-scheme:light dark;--bg:#0f1115;--card:#171a21;--fg:#e6e8ec;--mute:#8b93a1;--line:#262b35;--ok:#3fb950;--warn:#d29922;--acc:#58a6ff}
@media (prefers-color-scheme:light){:root{--bg:#f6f7f9;--card:#fff;--fg:#1c2128;--mute:#5f6b7a;--line:#e1e4e8}}
*{box-sizing:border-box}body{margin:0;font:14px/1.5 ui-sans-serif,system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg)}
header{padding:18px 24px;border-bottom:1px solid var(--line);display:flex;align-items:baseline;gap:12px}
h1{font-size:17px;margin:0}header span{color:var(--mute);font-size:12px}
main{padding:20px 24px;display:grid;gap:16px;max-width:1100px}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:16px 18px}
.top{display:flex;gap:10px;align-items:center;flex-wrap:wrap}.name{font-weight:600;font-size:15px}
.dot{width:9px;height:9px;border-radius:50%;background:var(--mute)}.dot.run{background:var(--ok);box-shadow:0 0 0 3px #3fb95033}.dot.pause{background:var(--warn)}
.badge{font-size:11px;color:var(--mute);border:1px solid var(--line);border-radius:99px;padding:1px 8px}
.obj{margin:6px 0 10px;color:var(--fg)}.now{color:var(--acc);font-size:13px}
.stats{display:flex;gap:18px;flex-wrap:wrap;color:var(--mute);font-size:12px;margin:8px 0}
.stats b{color:var(--fg);font-weight:600}
.bar{height:6px;background:var(--line);border-radius:3px;overflow:hidden;margin:6px 0 10px}.bar i{display:block;height:100%;background:var(--ok)}
details{margin-top:6px}summary{cursor:pointer;color:var(--mute);font-size:12px}
pre{white-space:pre-wrap;font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--bg);border:1px solid var(--line);border-radius:6px;padding:10px;margin:6px 0;max-height:320px;overflow:auto}
.dir{font-size:13px;margin:4px 0}.dir b{color:var(--warn)}a{color:var(--acc)}.empty{color:var(--mute)}
</style></head><body>
<header><h1>OpenCola quests</h1><span id="upd"></span></header>
<main id="list"><p class="empty">loading…</p></main>
<script>
const esc=s=>String(s??"").replace(/[&<>"]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]));
const ago=t=>{if(!t||t.startsWith("0001"))return"—";const s=(Date.now()-new Date(t))/1000;return s<60?Math.round(s)+"s ago":s<3600?Math.round(s/60)+"m ago":s<86400?Math.round(s/3600)+"h ago":Math.round(s/86400)+"d ago"};
const tok=n=>n>=1e6?(n/1e6).toFixed(1)+"M":n>=1e3?(n/1e3).toFixed(1)+"k":n;
async function load(){
 try{const qs=await (await fetch("api/quests")).json();
 document.getElementById("upd").textContent="updated "+new Date().toLocaleTimeString();
 const el=document.getElementById("list");
 if(!qs.length){el.innerHTML='<p class="empty">No quests yet. Start one with <code>opencola quest &lt;name&gt; "&lt;objective&gt;"</code>.</p>';return}
 qs.sort((a,b)=>(b.running-a.running)||a.name.localeCompare(b.name));
 el.innerHTML=qs.map(q=>{const s=q.state,c=s.cycles||0,p=c?Math.round(100*(s.progress||0)/c):0;
  const st=q.running?(s.paused?"pause":"run"):"";const label=q.running?(s.paused?"paused":"running"):"stopped";
  const recent=(q.recent||[]).slice().reverse().map(r=>"<pre>"+esc(r)+"</pre>").join("");
  return '<section class="card"><div class="top"><span class="dot '+st+'"></span><span class="name">'+esc(q.name)+'</span>'+
  '<span class="badge">'+label+'</span>'+(s.clients?'<span class="badge">'+s.clients+' attached</span>':'')+
  '<span class="badge">'+esc(q.workspace)+'</span></div>'+
  '<div class="obj">'+esc(q.objective)+'</div>'+
  (q.running&&s.activity?'<div class="now">● '+esc(s.activity)+(s.cycle_started&&!s.paused?' · cycle started '+ago(s.cycle_started):'')+'</div>':'')+
  (q.direction?'<div class="dir"><b>direction:</b> '+esc(q.direction)+'</div>':'')+
  '<div class="stats"><span><b>'+c+'</b> cycles</span><span><b>'+p+'%</b> progress ('+(s.progress||0)+')</span><span><b>'+(s.failures||0)+'</b> failed</span>'+
  '<span><b>'+tok(s.generated_tokens||0)+'</b> generated</span><span><b>'+tok(s.prompt_tokens||0)+'</b> prompt ('+tok(s.cached_tokens||0)+' cached)</span>'+
  '<span>model time <b>'+Math.round((s.seconds||0)/60)+'m</b></span><span>last cycle <b>'+ago(s.last_cycle)+'</b></span></div>'+
  (s.branch?'<div class="stats"><span>branch <b>'+esc(s.branch)+'</b></span><span><b>'+(s.commits||0)+'</b> commits</span>'+(s.remote?'<span>pushed <b>'+ago(s.last_push)+'</b> → '+esc(s.remote)+'</span>':'<span>local only</span>')+(s.push_error?'<span style="color:var(--warn)">push failed: '+esc(s.push_error)+'</span>':'')+'</div>':'')+
  '<div class="bar"><i style="width:'+p+'%"></i></div>'+
  (s.last_done?'<div><b>last:</b> '+esc(s.last_done)+'</div>':'')+
  '<details'+(q.running?' open':'')+'><summary>latest cycles</summary>'+(recent||'<p class="empty">none yet</p>')+'</details>'+
  '<details><summary>notes</summary><pre>'+esc(q.notes||"—")+'</pre></details>'+
  '<div style="margin-top:8px;font-size:12px"><a href="journal?ws='+encodeURIComponent(q.workspace)+'&name='+encodeURIComponent(q.name)+'" target="_blank">full journal</a></div></section>'}).join("");
 }catch(e){document.getElementById("upd").textContent="panel offline: "+e}
}
load();setInterval(load,5000);
</script></body></html>`
