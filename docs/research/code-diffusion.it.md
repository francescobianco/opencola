# Progressive Code Diffusion

Sì. E credo che questo apra una seconda linea di ricerca per OpenCola, complementare ad AutoPrompt.

Potremmo chiamarla **Progressive Code Diffusion**.

L'idea sarebbe abbandonare il concetto di generare codice corretto sequenzialmente, token dopo token, e cominciare invece dalla costruzione rapida di una rappresentazione approssimata dell'intera applicazione, facendola convergere progressivamente verso uno stato funzionante.

Come avviene nella diffusione delle immagini, inizialmente sarebbe presente la struttura generale del risultato, ma non necessariamente tutti i dettagli.

La differenza fondamentale, nel coding, è che possiamo utilizzare compilatori, test e analizzatori statici per guidare questo processo di convergenza.

## **1. Esistono già modelli a diffusione per il codice**

Alcuni progetti di ricerca si muovono proprio in questa direzione.

| Progetto                                                                       | Approccio                                                                                       |
| ------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------- |
| [CodeFusion](https://arxiv.org/abs/2310.17680?utm_source=chatgpt.com)          | Raffinamento iterativo di un intero programma mediante diffusione.                              |
| [DiffuCoder](https://arxiv.org/abs/2506.20639?utm_source=chatgpt.com)          | Modello da 7 miliardi di parametri addestrato per la generazione di codice mediante diffusione. |
| [Skeleton-of-Thought](https://arxiv.org/abs/2307.15337?utm_source=chatgpt.com) | Generazione di una struttura iniziale e completamento parallelo delle sue parti.                |

Queste ricerche affrontano, in modi differenti, i limiti della generazione sequenziale autoregressiva.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://aclanthology.org\&sz=32)

aclanthology.org+2



Ma io proverei qualcosa di diverso: **simulare la diffusione a livello dell'harness, senza richiedere un modello neurale appositamente addestrato.**

## **2. Diffusione a livello del software**

Immaginiamo di chiedere a OpenCola di creare una webapp per gestire un torneo di scacchi.

Fase 1 — Struttura iniziale

Database

API

Frontend

Giocatori

Tornei

Partite

Classifica

Test

Deploy

Fase 2 — Materializzazione e collegamento

Database

API

Frontend

Giocatori

Tornei

Partite

Classifica

Test

Deploy

Fase 3 — Correzione progressiva

Database

API

Frontend

Giocatori

Tornei

Partite

Classifica

Test

Deploy

Fase 4 — Convergenza funzionale

Database

API

Frontend

Giocatori

Tornei

Partite

Classifica

Test

Deploy

Il modello non genera necessariamente migliaia di righe di codice. Potrebbe generare inizialmente una rappresentazione del genere:

```plaintext
app chess-tournament
db sqlite
entity Player(name,rating)
entity Tournament(name,date)
entity Match(white,black,result)
crud all
ui dashboard
logic swiss
```

Un motore deterministico materializza l'applicazione, anche se incompleta.

Successivamente l'LLM interviene soltanto sulle parti che non soddisfano i requisiti.

## **3. La funzione di errore**

Qui emerge una somiglianza interessante con i modelli a diffusione.

Potremmo definire una funzione di errore dell'intera applicazione:

\\[ E(S)=w_c E_c+w_t E_t+w_f E_f+w_r E_r \\]

Dove:

- \\(E_c\\): errori di compilazione.
- \\(E_t\\): test falliti.
- \\(E_f\\): funzionalità mancanti.
- \\(E_r\\): requisiti non soddisfatti.

Il modello effettuerebbe piccole trasformazioni sullo stato del software cercando di ridurre progressivamente questo errore.

0255075100012345678

Andamento ipotetico del processo di convergenza, non un risultato sperimentale.

Non sarebbe necessario che ogni stato intermedio fosse funzionante.

## **4. Il punto fondamentale per gli LLM lenti**

La prima materializzazione deve avvenire senza pagare interamente il costo della generazione autoregressiva. Altrimenti avremmo semplicemente generato codice sbagliato per poi spendere altri token nel correggerlo.

Potremmo utilizzare:

- Generatori deterministici.
- Template componibili.
- Librerie di frammenti di codice.
- AST parzialmente definiti.
- Motori di sintesi del codice.
- Modelli più piccoli e veloci per la prima approssimazione.
- AutoPrompt per le successive correzioni mirate.

Anche i veri modelli a diffusione non garantiscono automaticamente una maggiore velocità su hardware modesto, perché possono richiedere numerosi passaggi sulla sequenza.

## **5. L'unione con AutoPrompt**

Vedo due tecniche complementari:

| Tecnica                        | Responsabilità                                                         |
| ------------------------------ | ---------------------------------------------------------------------- |
| **Progressive Code Diffusion** | Costruire rapidamente uno stato iniziale approssimato.                 |
| **AutoPrompt**                 | Guidare la convergenza attraverso microinferenze e azioni modellative. |

La prima produce la materia grezza. La seconda la organizza e la corregge.

Trovo particolarmente promettente l'idea di rappresentare un programma non come una sequenza di token da generare, ma come **un grafo di elementi software progressivamente risolti**. Ogni nodo può essere completato, sostituito, verificato o espanso indipendentemente dagli altri.

Questa potrebbe diventare una nuova architettura generativa di OpenCola: non necessariamente più veloce nel produrre token, ma strutturalmente meno dipendente dalla loro produzione.
