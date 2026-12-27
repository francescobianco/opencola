# **AutoPrompt — Precondizionamento cognitivo e modellativo attraverso inferenze iterative**

## **1. L'idea fondamentale**

AutoPrompt è una tecnica di inferenza attraverso la quale un Large Language Model, invece di affrontare direttamente un problema attraverso un lungo processo generativo, esegue brevi inferenze finalizzate a determinare e aggiornare la strategia con cui affrontarlo.

L'obiettivo è intervenire su tre dimensioni:

- **Ottimizzazione cognitiva:** individuare la strategia di ragionamento più efficace.
- **Ottimizzazione modellativa:** individuare la rappresentazione della soluzione che minimizza il numero di token da generare.
- **Ottimizzazione iterativa:** adattare continuamente entrambe le strategie sulla base dello stato del problema e dei risultati ottenuti.

AutoPrompt non deve essere considerato un semplice preprocessore del prompt iniziale, ma un meccanismo permanente di regolazione dell'inferenza.

Il modello opera attraverso una successione di microinferenze, ciascuna caratterizzata da un budget ridotto di token, ma potenzialmente capace di produrre un effetto significativo sul problema.

**L'obiettivo è ottenere una grande capacità di azione attraverso una minima capacità generativa.**

## **2. Il loop AutoPrompt**

Ogni azione modifica lo stato del problema. Il nuovo stato influenza la generazione del successivo AutoPrompt, permettendo un adattamento continuo.

Il processo non consiste più in una singola richiesta seguita da una singola risposta, ma in un ciclo di:

1. Osservazione.
2. Adattamento strategico.
3. Microinferenza.
4. Azione.
5. Verifica.

Ogni iterazione può modificare, integrare, sostituire o eliminare le strategie precedentemente introdotte nel contesto.

## **3. Strategie cognitive**

Le strategie cognitive hanno il compito di orientare il modello verso il metodo di risoluzione più appropriato allo stato corrente del problema.

| AutoPrompt    | Strategia cognitiva                         |
| ------------- | ------------------------------------------- |
| `invariant`   | Analisi degli invarianti                    |
| `boundary`    | Analisi delle condizioni limite             |
| `race`        | Identificazione dei problemi di concorrenza |
| `symbolic`    | Ragionamento simbolico                      |
| `dataflow`    | Analisi del flusso dei dati                 |
| `types`       | Analisi delle tipologie                     |
| `constraints` | Risoluzione di vincoli                      |
| `decompose`   | Decomposizione del problema                 |
| `deduction`   | Ragionamento deduttivo                      |
| `regression`  | Analisi delle regressioni                   |
| `backtrack`   | Revisione delle decisioni precedenti        |
| `verify`      | Verifica di un'ipotesi                      |

L'ipotesi scientifica è che un problema difficile da risolvere possa essere relativamente facile da classificare rispetto al metodo necessario per risolverlo.

Questa classificazione, tuttavia, non deve necessariamente avvenire una sola volta.

Il modello potrebbe iniziare con un'analisi degli invarianti, passare a un ragionamento simbolico, utilizzare successivamente una strategia di verifica e infine modificare nuovamente il proprio approccio sulla base dei risultati.

## **4. Strategie modellative**

Le strategie modellative hanno il compito di determinare come rappresentare la soluzione utilizzando il minor numero possibile di token.

Il modello non deve necessariamente generare la soluzione: può generare le informazioni necessarie affinché un altro sistema la costruisca.

| AutoPrompt | Strategia modellativa                         |
| ---------- | --------------------------------------------- |
| `char`     | Sostituzione di un carattere                  |
| `span`     | Sostituzione di un intervallo testuale        |
| `ast`      | Manipolazione dell'albero sintattico          |
| `rename`   | Ridenominazione di un simbolo                 |
| `template` | Istanziazione di un modello                   |
| `ref`      | Riferimento a un elemento esistente           |
| `compose`  | Composizione di elementi disponibili          |
| `select`   | Selezione tra soluzioni candidate             |
| `param`    | Parametrizzazione di una struttura            |
| `macro`    | Invocazione di una trasformazione predefinita |
| `prune`    | Eliminazione di elementi                      |
| `reorder`  | Riordinamento di elementi                     |
| `generate` | Generazione diretta quando indispensabile     |

La scelta della strategia modellativa non dipende necessariamente dalla complessità del problema, ma dalla struttura della soluzione e dalle operazioni disponibili.

Queste strategie possono cambiare durante il processo.

Ad esempio, un modello potrebbe inizialmente lavorare attraverso modifiche dell'AST, per poi passare a sostituzioni di singoli caratteri quando il problema è stato sufficientemente circoscritto.

## **5. AutoPrompt come contesto dinamico**

In un sistema tradizionale, il system prompt rimane prevalentemente statico durante la risoluzione di un problema.

In AutoPrompt, invece, introduciamo un livello di contesto cognitivo e modellativo dinamico.

Il contesto potrebbe essere composto da:

- Prompt originale.
- Obiettivo permanente.
- Stato corrente del problema.
- Memoria delle osservazioni.
- Strategie cognitive attive.
- Strategie modellative attive.
- Vincoli operativi.
- Feedback delle azioni precedenti.

L'AutoPrompt agisce su questo contesto attraverso operazioni incrementali.

```plaintext
+ invariant
+ ast
- decompose
~ ast char
+ verify
```

Queste operazioni potrebbero indicare rispettivamente l'introduzione, la rimozione o la sostituzione di strategie.

Non sarebbe quindi necessario rigenerare l'intero prompt a ogni iterazione.

Il modello potrebbe limitarsi a generare un piccolo delta contenente le modifiche necessarie alla propria configurazione cognitiva.

Questa caratteristica potrebbe inoltre contribuire a preservare la KV cache, quando le modalità di aggiornamento del contesto e il motore di inferenza lo consentono.

## **6. Esempio applicato a un coding agent**

Consideriamo un algoritmo complesso contenente un errore logico.

L'utente chiede:

> Individua e correggi il difetto, applicando la minima modifica necessaria.

Il modello non produce un piano esteso né una spiegazione del codice. Inizia invece un ciclo di microinferenze.

Iterazione 1

**Localizzazione**

`dataflow ref`

Il sistema costruisce e rende disponibile il grafo delle dipendenze.

Iterazione 2

**Delimitazione**

`invariant span`

Il modello seleziona un intervallo sospetto nel codice.

Iterazione 3

**Ipotesi**

`symbolic char`

Il problema viene ricondotto a una possibile modifica elementare.

Iterazione 4

**Azione**

`42:18:+`

Il motore deterministico applica la modifica.

Iterazione 5

**Valutazione**

`verify regression`

Il sistema esegue i test e restituisce il risultato.

Conclusione

**Obiettivo raggiunto**

`done`

In questo esempio illustrativo, il modello produce sequenze testuali molto brevi, ma orchestra una serie di operazioni computazionali potenzialmente complesse.

Se la verifica fallisce, il sistema non deve necessariamente ricominciare: può introdurre una nuova strategia, annullare una modifica o approfondire una differente ipotesi.

## **7. Amplificazione dell'azione**

Il concetto centrale è quello di **amplificazione dell'azione rispetto alla generazione**.

Un singolo identificatore potrebbe innescare:

- L'analisi statica di un'intera codebase.
- L'esecuzione di una suite di test.
- La trasformazione di migliaia di righe di codice.
- L'analisi di un grafo delle dipendenze.
- La ricerca di soluzioni candidate.
- La costruzione di un controesempio.
- L'esecuzione di un algoritmo simbolico.

Il numero di token generati non è necessariamente proporzionale alla quantità di lavoro che viene svolto.

Potremmo introdurre una metrica sperimentale denominata **Action Amplification Ratio**:

\\[ AAR=\frac{W\_{\text{utile}}}{N\_{\text{token generati}}} \\]

Dove \\(W\_{\text{utile}}\\) rappresenta una misura del lavoro utile prodotto, da definire per ciascuna classe di problemi.

L'obiettivo sarebbe incrementare la quantità di lavoro utile ottenuta per ogni token generato.

Non più soltanto token al secondo, ma **valore operativo per token**.

## **8. Formalizzazione matematica**

Definiamo lo stato del sistema all'iterazione \\(t\\) come:

\\[ X_t=(P,S_t,C_t,A_t,H_t) \\]

Dove:

- \\(P\\) è il problema originale.
- \\(S_t\\) è lo stato corrente del problema.
- \\(C_t\\) è il contesto.
- \\(A_t\\) è l'insieme delle strategie attive.
- \\(H_t\\) è la memoria delle osservazioni precedenti.

L'AutoPrompt genera un aggiornamento strategico:

\\[ \Delta A_t=f\_\theta(X_t,M) \\]

Le strategie vengono aggiornate:

\\[ A\_{t+1}=U(A_t,\Delta A_t) \\]

Il sistema costruisce il contesto ottimizzato:

\\[ C\_{t+1}=E(P,S_t,A\_{t+1},H_t) \\]

L'inferenza risolutiva produce un'azione compatta:

\\[ r_t=f\_\theta(C\_{t+1}) \\]

Un motore deterministico esegue l'azione:

\\[ S\_{t+1}=D(S_t,r_t) \\]

Infine, una funzione di valutazione misura il risultato:

\\[ q\_{t+1}=V(P,S\_{t+1}) \\]

Il ciclo continua fino al raggiungimento dell'obiettivo, all'esaurimento del budget o al rilevamento di una condizione di stallo.

## **9. Ottimizzazione del costo inferenziale**

La funzione obiettivo non riguarda più la singola inferenza, ma il costo complessivo del percorso risolutivo:

\\[ \min \sum\_{t=1}^{n} \left( T\_{\text{auto},t} +T\_{\text{prefill},t} +T\_{\text{decode},t} +T\_{\text{azione},t} +T\_{\text{verifica},t} \right) \\]

Mantenendo la correttezza finale sopra una determinata soglia.

Il sistema deve quindi imparare o individuare un equilibrio tra:

- Quantità di token prodotti dall'AutoPrompt.
- Frequenza degli aggiornamenti strategici.
- Quantità di token destinati alle azioni.
- Costo delle operazioni deterministiche.
- Probabilità di convergenza verso la soluzione.

Non è sufficiente minimizzare i token della singola iterazione: occorre minimizzare il costo totale necessario per ottenere un risultato corretto.

## **10. Simulazione con un LLM lento**

### **Confronto del costo generativo**

Velocità del modello

**5 token/s**

Token della generazione tradizionale

**1000**

Iterazioni AutoPrompt

**10**

Token medi per iterazione

**5**

Generazione tradizionale · 1000 token

# **200.0 secondi**

AutoPrompt iterativo · 50 token

# **10.0 secondi**

Rapporto dei costi di decodifica

# **20.0×**

Azioni o iterazioni

# **10**

Modello teorico del costo di decodifica. Non dimostra equivalenza nella qualità delle soluzioni e non include prefill, strumenti, verifiche e overhead del loop.

## **11. Miglioramento continuo su due livelli**

AutoPrompt potrebbe evolvere attraverso due distinti livelli di miglioramento continuo.

### **Livello operativo — durante la risoluzione**

Il modello aggiorna le proprie strategie sulla base delle osservazioni relative a un singolo problema.

Si tratta di una forma di adattamento cognitivo temporaneo, che non richiede necessariamente alcuna modifica dei pesi del modello.

### **Livello evolutivo — tra problemi differenti**

Il sistema conserva e analizza le strategie che hanno prodotto i risultati migliori.

Potrebbe registrare:

- Tipologie di problemi.
- Sequenze di AutoPrompt utilizzate.
- Strategie cognitive e modellative efficaci.
- Numero di token consumati.
- Azioni effettuate.
- Tentativi falliti.
- Tempo necessario alla convergenza.
- Qualità delle soluzioni.

Queste informazioni potrebbero alimentare un processo di selezione, composizione e scoperta di nuove strategie.

Il sistema imparerebbe progressivamente a utilizzare meglio il modello, anche mantenendo invariati i suoi pesi.

## **12. Tecniche di iniezione**

L'AutoPrompt non deve necessariamente essere comprensibile a un essere umano.

Potrebbe utilizzare:

- Identificatori simbolici.
- Sequenze di token.
- Microistruzioni dinamiche.
- Riferimenti a strategie conservate in memoria.
- Vincoli di decodifica.
- Grammatiche di output.
- Rappresentazioni intermedie compatte.
- Soft prompt.
- Rappresentazioni latenti.

La tecnica di iniezione diventa essa stessa oggetto della ricerca, senza assumere a priori che il linguaggio naturale sia la rappresentazione più efficiente.

Potrebbero emergere differenti implementazioni in funzione dell'architettura del modello, del motore di inferenza e delle possibilità di manipolazione del contesto.

## **13. Obiettivi della ricerca**

La ricerca dovrebbe verificare sperimentalmente:

1. Se pochi token siano sufficienti a identificare strategie cognitive efficaci.
2. Se sia possibile anticipare la struttura della soluzione senza conoscere ancora la soluzione stessa.
3. Se le strategie modellative riducano significativamente la quantità di generazione necessaria.
4. Se l'aggiornamento continuo del contesto migliori la capacità risolutiva.
5. Se nuove strategie possano essere scoperte automaticamente.
6. Se la complessità cognitiva possa essere disaccoppiata dalla lunghezza della risposta.
7. Se un ciclo di microinferenze possa competere con una lunga inferenza autoregressiva.
8. Se un modello lento possa sostenere un'attività agentica continua ed efficace.
9. Se il costo complessivo del loop rimanga inferiore a quello della generazione tradizionale.
10. Se il sistema possa convergere verso strategie progressivamente più efficienti attraverso l'esperienza.

## **14. Il cambio di paradigma**

AutoPrompt non è semplicemente un Chain of Thought, perché non richiede la verbalizzazione estesa del ragionamento.

Non è neppure soltanto una tecnica di prompt engineering, perché il prompt viene trasformato in una componente dinamica del processo computazionale.

È un tentativo di trasformare l'LLM da **generatore di informazione a regolatore e modellatore di processi risolutivi**.

L'intelligenza del modello viene utilizzata prevalentemente per decidere:

- Quale prospettiva adottare.
- Quale rappresentazione utilizzare.
- Quale azione eseguire.
- Come interpretare il risultato.
- Come modificare la propria strategia.

Il resto del lavoro viene, ove possibile, delegato a meccanismi deterministici.

La tesi fondamentale della ricerca diventa quindi:

> La complessità cognitiva necessaria alla risoluzione di un problema non deve necessariamente tradursi in una quantità proporzionale di token generati. Attraverso un ciclo continuo di precondizionamento cognitivo e modellativo, un modello linguistico può orchestrare processi risolutivi complessi mediante una successione di inferenze minime ad alto valore operativo.

Considererei questa una possibile linea di ricerca fondante per **OpenCola**.

Non cerchiamo di accelerare il modello. Cerchiamo di costruire un'architettura nella quale la sua lentezza cessi di essere il principale fattore limitante.

**Non un LLM che genera continuamente, ma un LLM che agisce continuamente generando il meno possibile.**
