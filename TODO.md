# OpenCola — handoff: da "pilota visibile" a **agente interno nascosto**

Stato al 2026-09-03. Punto di ripresa per la prossima sessione.

## Obiettivo

Oggi (v2.0.0) opencola è un *pilota visibile*: apre `freebuff` in un pty e ne
rilancia lo schermo byte-per-byte, aggiungendo solo una striscia di input in
basso. L'utente vede la TUI di freebuff — banner, chrome **e pubblicità**.

L'obiettivo nuovo: **freebuff non si vede più**. Gira sotto il cofano come
motore dell'agente (coding agent interno), e l'utente vede solo il terminale di
opencola — prompt, output dell'agente, status bar. Niente pubblicità, modelli
gratuiti di freebuff.

```
oggi                                  obiettivo
┌────────────────────┐                ┌────────────────────┐
│ schermo di freebuff│                │ UI di opencola     │
│  banner, Ad, box   │  ── diventa →  │  > prompt          │
├────────────────────┤                │  ⚒ Read main.go    │
│ > input opencola   │                │  risposta…         │
└────────────────────┘                └────────────────────┘
   pty relay 1:1                        freebuff invisibile
                                        (pty + emulatore VT)
```

## Decisione di architettura (verificata sul campo)

**Ci si aggancia all'I/O del processo** (pty), non ai file su disco.

Verifiche fatte:

| ipotesi | esito |
| --- | --- |
| leggere `~/.config/manicode/projects/<p>/chats/<ts>/chat-messages.json` | **scartata**: in un run di 55s il file non viene mai scritto (nasce solo `log.jsonl`). Niente streaming. |
| leggere `log.jsonl` in tail | **scartata**: 3 righe di logging infrastrutturale, nessun contenuto del turno |
| emulare lo schermo dal flusso pty | **scelta**: è l'unica sorgente live |

Il flusso di freebuff è una TUI full-screen: apre l'**alt-screen**
(`CSI ?1049h`), posiziona in assoluto (`CSI r;cH`), non usa mai `2J`, e — regalo
inatteso — **delimita ogni frame** con l'output sincronizzato `CSI ?2026h` /
`?2026l` (291 frame nel primo capture). Quindi non serve euristica a timeout per
sapere quando un frame è completo.

## Fatto in questa sessione

* **`cmd/vt.go`** — emulatore VT minimale in Go puro (~470 righe): parser
  ground/ESC/CSI/OSC, griglia di celle, scroll region, insert/delete
  righe-caratteri, wcwidth compatto per box-drawing ed emoji. Espone
  `Lines()` (schermo come testo), `onFrame` (fine frame sincronizzato) e
  `reply` per rispondere alle query del terminale.
  - risponde a `CSI 6n` (cursor position report): freebuff/opentui la manda 3
    volte in avvio per misurare le celle — rispondere evita l'attesa a timeout
  - implementa `OSC 66` (text sizing di opentui): il payload è testo da
    disegnare, non un comando
* **`cmd/vt_test.go`** — regressioni sulla cattura reale: ricostruzione dello
  schermo, allineamento dei box (verifica indiretta di wcwidth), cursor report,
  OSC 66, scroll.
* **`tests/captures/freebuff-session-200x100.raw`** — sessione reale registrata
  (prompt + reasoning + tool `Read` + risposta + entrambe le pubblicità).
  `freebuff-startup-80x24.raw` copre l'avvio e il dialogo di take-over.
* **`tests/tools/capture_freebuff.py`** — per rigenerare le fixture.

Tutto compila, `go test ./cmd` passa. **Nessun file esistente è stato
modificato**: il pilota attuale (`cmd/pilot.go`) è intatto e funzionante.

## Anatomia dello schermo di freebuff (da `freebuff-session-200x100.raw`)

Contenuto **ancorato in basso**; il transcript cresce verso l'alto e scrolla via
quando riempie lo schermo.

```
155-160   banner ASCII art  FREEBUFF
162       "Freebuff will run commands on your behalf to help you build."
164-165   "Directory <cwd>"
167       "  [02:15 AM]"                     ← testata del turno
168       "  <prompt utente> ⎘"
170-175   "• Thinking" + testo indentato     ← anteprima che MUTA mentre streamma
177-180   ╭ … "Ad" … "coderabbit.ai ↗" … ╯   ← PUBBLICITÀ inline nel transcript
182       "• Read main.go"                   ← blocco tool (riga stabile)
184-185   "• Thinking"
187       "main.go contiene solo …"          ← risposta finale
188       "                    ⎘ • 5s • △▽"  ← meta del turno (durata)
189       "DeepSeek V4 Flash … 14.8K (1%)    ✕ End session"   ← status
190-194   ╭ … "Clerk" … "Ad" … ╯             ← PUBBLICITÀ fissa sopra l'input
195-199   ╭ box di input ╯  "Enter a coding task or / for commands"
```

Marcatori utili:
* pubblicità = box `╭…╯` con `Ad` a fine riga (spesso + `dominio ↗`)
* idle/pronto = presenza di `Enter a coding task or / for commands`
* modello e crediti = riga `… · unlimited · 14.8K (1%)`
* durata turno = riga meta `• 5s •`

## Cose scoperte che costano tempo se riscoperte

1. **Lock a istanza singola.** Se un'altra istanza è viva
   (`~/.config/manicode/freebuff-instance-owner.json` → `pid`), parte il dialogo
   *"Freebuff is already running / Only one freebuff instance is allowed at a
   time"* con i bottoni `Take over` / `Exit`. Un `\r` secco prende il controllo
   (`Take over` è già a fuoco). **Da gestire in avvio**, altrimenti il primo
   prompt finisce dentro il dialogo.
2. **L'Enter va inviato separato.** Scrivendo `prompt + "\r"` in un'unica write
   il testo resta nel box senza essere inviato. Servono due write distanziate
   (~1-2s nel capture; da tarare, probabilmente basta molto meno).
3. `adsEnabled: true` sta in `~/.config/manicode/settings.json`. **Non lo
   tocchiamo**: le pubblicità spariscono perché non disegniamo mai lo schermo di
   freebuff, non perché disattiviamo un loro flag.
4. Il modello attivo è `freebuffModel` nello stesso settings.json (già letto da
   `freebuffModel()` in `cmd/pilot.go`).
5. `tests/fixtures/demo-project/main.go` è **vuoto** e rompe `go build ./...`
   (usare `go build .`). Pre-esistente, da sistemare quando capita.

## Prossimi passi

1. **`cmd/headless.go`** — il pilota nascosto:
   - pty su schermo virtuale **alto** (es. 200 righe × larghezza reale): più
     transcript entra senza scrollare, meno casi di allineamento
   - i byte di freebuff **non arrivano mai** su stdout: entrano solo nel `vtScreen`
   - avvio: gestire il take-over (punto 1), attendere `Enter a coding task…`,
     poi **snapshot di base** — tutto ciò che è già a schermo (banner incluso)
     è marcato come "già visto", così non lo si stampa mai
   - invio prompt: testo, pausa, `\r` (punto 2)
2. **Parser a blocchi** sul transcript (regione sopra la riga di status), che
   classifica: `user` / `thinking` / `tool` / `text` / `ad` / `meta` e scarta
   `ad`, `user`, banner.
3. **Streamer**: allinea i blocchi del frame corrente con quelli già renderizzati
   (match sulla coda, non per indice: il transcript scrolla), quindi emette solo
   il delta. Attenzione: l'anteprima `• Thinking` **si riscrive** mentre streamma
   → non committarla riga per riga; mostrarla come stato ("sto ragionando…") e
   stampare per intero solo con `/verbose`. I blocchi tool e il testo finale
   crescono in append: per il testo si stampa il suffisso nuovo (prefisso comune).
4. **UI opencola**: riusare status bar + `InputReader` di `cmd/cli.go`; output
   dell'agente stampato sopra il prompt, spinner mentre il turno è in corso.
5. **Wiring in `cmd/cli.go`**: modalità nascosta come default; il relay attuale
   resta dietro un flag (es. `--freebuff-ui`), `--api` invariato.
6. Da valutare: `/model <slug>` che riscrive `freebuffModel` in settings.json e
   riavvia l'istanza nascosta con `--continue`.

## Come riprendere

```bash
go test ./cmd -run TestVT -v          # emulatore verde sulla cattura reale
python3 tests/tools/capture_freebuff.py /tmp/p "prompt" 95 /tmp/x.raw   # nuova fixture
```
