# Fork alexdev di Donetick

Questo repository è un fork di [donetick/donetick](https://github.com/donetick/donetick),
partito dal rilascio **v0.1.91** (commit `d899231`). Il frontend sta nel fork
[thedevale/donetick-frontend](https://github.com/thedevale/donetick-frontend), partito
da `9c2c38dd` (versione 1.2.81, quella inclusa in v0.1.91).

In entrambi i repository:

- `alexdev` è il ramo del fork; `main` e `develop` restano copie di upstream;
- il remote `upstream` punta al progetto originale e `origin` al fork;
- ogni modifica al codice di upstream è segnata da un commento `fork alexdev`.

## Cosa cambia: chore "tutto il giorno"

Una chore può essere di tre tipi:

| Tipo | `nextDueDate` | `allDay` |
|---|---|---|
| senza scadenza | `null` | `false` |
| tutto il giorno (data senza ora) | 23:59:59 locali del giorno | `true` |
| con data e ora | l'istante scelto | `false` |

- **Archiviazione.** Le chore all-day restano salvate alle 23:59:59 locali del loro giorno,
  come faceva già l'app. Scadute, ordinamento, filtri, badge e notifiche funzionano quindi
  come prima, e la chore risulta scaduta solo a fine giornata locale. La nuova colonna
  `chores.all_day` (default `false`) dice che quell'ora non è un orario vero.
- **Fuso orario.** Il giorno locale si calcola nel fuso salvato con la chore
  (`frequencyMetadata.timezone`), poi in quello dell'utente, poi in quello del server
  (`TZ`). Non si ricava mai la data locale dal timestamp UTC.
- **Ricorrenze.** Completamento, salto e ricalcolo di una chore all-day la tengono
  all-day, sul giorno giusto anche a cavallo dei cambi d'ora. Vale per tutti i tipi:
  giornaliera, settimanale, mensile, annuale, ogni N giorni/settimane/mesi, giorni della
  settimana, "primo lunedì" / "ultima domenica" del mese, giorno N del mese, rolling e
  adattiva. Le chore con orario si comportano come in upstream. Una chore all-day non può
  ripetersi ogni N ore.
- **Dati esistenti.** La migrazione `20261214_alexdev_mark_legacy_all_day` imposta
  `all_day = true` solo sulle chore che scadono esattamente alle 23:59:59 locali. Scrive
  solo quella colonna: non tocca scadenze, ricorrenze né altri orari.

### REST API

`POST /api/v1/chores/`, `PUT /api/v1/chores/`, `PUT /api/v1/chores/:id/dueDate`
e l'API "lite" (`/eapi/v1/chore`):

- `"nextDueDate": "2026-12-16"` → chore all-day per il 16 dicembre;
- `"nextDueDate": "2026-12-16T13:30:00+01:00"` → chore con orario, come prima;
- un timestamp alle 23:59:59 locali senza `allDay` resta all-day, per compatibilità
  con i client che usano già quel timbro;
- `"allDay": true` con un timestamp sposta la scadenza a fine giornata;
  `"allDay": false` con un timestamp alle 23:59:59 lo tiene come orario;
- `"nextDueDate": null` rimuove la scadenza; senza il campo la scadenza resta com'è;
- un `PUT` che non tocca la scadenza conserva `allDay`;
- data senza ora con `"allDay": false`, data non valida o all-day ogni N ore → `400`.

Le risposte includono `allDay`.

### MCP

`create_chore` e `update_chore`:

- `dueDate` accetta `YYYY-MM-DD` (all-day), un timestamp RFC 3339 (come prima) o `null`
  per togliere la scadenza;
- `allDay: true` trasforma la scadenza attuale in una giornata intera.

`get_chore` e `list_chores` restituiscono `allDay`. Le chiamate esistenti con timestamp
RFC 3339 funzionano senza modifiche.

### Calendario ICS (Google Calendar)

- Chore all-day: evento di un'intera giornata, con `DTSTART;VALUE=DATE` e
  `DTEND;VALUE=DATE` il giorno dopo (fine esclusiva, RFC 5545).
- Chore con orario: evento data-ora come prima.
- Tutti gli eventi hanno `TRANSP:TRANSPARENT`: non segnano occupato.
- Le chore senza scadenza non generano eventi.
- UID (`chore-<id>@donetick`), token, permessi e URL del feed non cambiano: Google Calendar
  aggiorna gli eventi esistenti, senza duplicati. Google rilegge i feed con i suoi tempi,
  di solito entro alcune ore.

### Frontend

L'editor manda `allDay` esplicito: data senza ora = all-day; data con ora = orario, anche
se l'ora scelta è 23:59. Quando carica una chore usa `allDay`, e per i server vecchi
ricade sul controllo delle 23:59. Chip e scheda della chore mostrano solo il giorno
("Oggi", "tra 3 giorni") per le chore all-day.

## Cosa cambia: azioni rapide sulle chore

Campo opzionale `actions`: pulsanti che **aprono** qualcosa (una pagina, un oggetto AnyType,
ChatGPT con un prompt). Non eseguono nulla e non toccano il sistema d'origine; sono separati
da `completionActions`, che agisce sulle Things al completamento.

```json
"actions": [
  { "type": "chatgpt", "label": "Programma con ChatGPT", "prompt": "…", "primary": true, "order": 0 },
  { "type": "link", "label": "Apri Review Server", "url": "https://…", "order": 1 },
  { "type": "link", "label": "Apri in AnyType", "url": "anytype://object?objectId=…&spaceId=…", "order": 2 }
]
```

- Tipi: `link` (`url` con schema `http`, `https`, `mailto`, `tel` o `anytype`) e `chatgpt`
  (`prompt`, aperto come `https://chatgpt.com/?q=<prompt codificato>`).
- Limiti: 10 azioni, etichetta 60 caratteri, URL 2048, prompt 4000, una sola `primary`.
  Valori fuori regola → 400. Il server ordina per `order`.
- Dove: `POST`/`PUT /api/v1/chores/`, `GET /api/v1/chores/:id` e `/details`, liste, API lite
  `/eapi/v1/chore` (aggiornamento parziale), tool MCP `create_chore`/`update_chore`/`get_chore`.
- In aggiornamento: campo assente o `null` → le azioni restano; `[]` → rimosse.
- Frontend: dettaglio con tutte le azioni (per ChatGPT anche "Copia prompt"); card e viste di
  progetto ne mostrano due (prima la principale) più "+N"; tasto destro o pressione lunga
  copiano link o prompt. Un prompt troppo lungo per l'indirizzo viene copiato invece che aperto.
- Editor: sezione "Azioni rapide" con tipo, etichetta, indirizzo o prompt, principale, ordine.

## Cosa cambia: tasti Claude e ChatGPT, "In corso" e viste di lavoro

Ogni attività ha i tasti **Claude** e **ChatGPT**, nel dettaglio e in tutte le liste. Aprono
una conversazione col prompt già scritto e segnano l'attività "In corso". Non la completano
e non inviano nulla: il messaggio parte solo quando lo invia l'utente.

- **Prompt** (`src/utils/AiLaunch.js`): titolo, progetto, scadenza o giorno pianificato, ID,
  link e descrizione; in fondo chiede conferma prima di ogni operazione esterna o
  completamento. Se tra le azioni rapide c'è un prompt `chatgpt` scritto a mano, usano quello.
- **Dove si apre Claude**: Claude Code per i progetti segnati `code`, chat per gli altri.

  | Caso | Link |
  |---|---|
  | Chat, computer | `claude://claude.ai/new?q=…` (app), con "Apri nel browser" se non parte |
  | Chat, telefono o `prefer_browser` | `https://claude.ai/new?q=…` (non documentato: il prompt viene anche copiato) |
  | Code | `https://claude.ai/code?prompt=…&repositories=…` |
  | Code con `folder`, computer | `claude://code/new?q=…&folder=…` (app) |

- Testo troppo lungo per il link: viene copiato, e un avviso che resta visibile dà il tasto
  per aprire Claude o ChatGPT. Tasto destro o pressione lunga copiano il prompt.
- **Configurazione** in `selfhosted.yaml`, blocco facoltativo `ai_launch` (esempio in
  `config/selfhosted.yaml.example`); senza, tutto si apre in chat. La pagina lo legge da
  `GET /api/v1/ai-launch`, che dà solo i progetti del cerchio di chi chiede.
  `claude_project_links` apre il progetto di Claude con `?project=`: non documentato, spento.
- **Annulla**: `DELETE /api/v1/chores/:id/start` riporta a "da fare" e toglie solo la sessione
  di tempo ancora aperta e la sua riga di cronologia. Scadenza, ripetizione, sessioni finite e
  Google Tasks non cambiano.
- **Timer**: il server apre comunque una sessione di tempo sotto "In corso". L'orologio è
  nascosto, dispositivo per dispositivo, finché non si preme "Mostra timer"; da nascosto il
  tasto rapido resta "Completa" invece di diventare "Pausa".
- **Viste** (`src/utils/TaskViews.js`), aggiunte a quelle esistenti: "Da fare adesso" (scadute,
  di oggi o priorità 1, non in corso), "In corso", "In arrivo" (prossimi 7 giorni, oggi
  escluso). Impostazioni → Layout → Vista predefinita permette di partire da "Da fare adesso".
- Nessuna migrazione del database: per tornare indietro basta il tag precedente.

## Cosa cambia: tipi di lavoro, Panoramica e aggiornamenti da soli

- **Tipi**: "Da chattare", "Da programmare", "A mano". Quello scelto è un'etichetta normale
  dell'attività, creata alla prima scelta; ce n'è una sola per volta. Si cambia da
  `PUT /api/v1/ai-launch/chores/:id/type` con `{"type":"chat|code|manual|"}` (vuoto: nessuna
  scelta), che tocca solo quell'etichetta: le altre, le date e il giorno di modifica restano.
- **Proposta**: senza una scelta valgono le regole `ai_launch.work_type_rules` (fonte,
  progetto, inizio di parola nel titolo; vince la prima). È calcolata nella pagina, mai
  salvata, e si vede tratteggiata. Le regole su progetti di altri cerchi non escono dal server.
- **Tasto Claude**: "Da programmare" apre Claude Code anche se il progetto non è segnato
  `code`, "Da chattare" apre sempre la chat, "A mano" lascia i tasti in secondo piano. Con più
  `repositories` si sceglie prima quale; un repository non configurato non viene mai indovinato.
- **Filtri**: condizione `workType` (`chat`, `code`, `manual`, `none`), combinabile e salvabile
  come le altre. Un filtro salvato dalla barra si può appuntare in Panoramica.
- **Panoramica**: tre viste, tipi col conteggio, "Da fare adesso".
  "In breve", "Scadute" e "Prossime" partono spente: si riaccendono dalle impostazioni.
- **Aggiornamenti** (`src/hooks/useAutoAppUpdate.js`): la versione nuova parte da sola quando
  nessuna scheda sta scrivendo, salvando o ha una finestra aperta. `index.html`, `sw.js` e
  manifest escono con `no-store` anche per Cloudflare; un file `/assets/` che manca dà 404.
  Il service worker si registra come `/service-worker`, senza estensione: Cloudflare tiene in
  cache per estensione e un `/sw.js` vecchio riporterebbe alla versione prima. Un browser
  rimasto indietro si sblocca aprendo `/api/update-app` (l'accesso resta).
- Nessuna migrazione: per tornare indietro basta il tag precedente. Le etichette restano come
  etichette normali; la condizione `workType` dei filtri salvati viene ignorata.

## Cosa cambia: "Metti in corso" porta a oggi, vista predefinita e progetto in lista

- **Metti in corso**: tasto su schede, elenchi, ricerca e dettaglio, anche senza Claude o
  ChatGPT (che fanno la stessa cosa). `PUT /api/v1/chores/:id/start` segna l'attività in corso
  e mette `plannedDate` a oggi, nel fuso dell'attività; la scadenza non cambia. La risposta
  contiene `plannedDate`.
- **I giorni dopo** un'attività in corso o in pausa conta ancora come di oggi, salvo che sia
  pianificata più avanti: resta in "Oggi" e "In corso", e ha una sezione sua in Panoramica.
- **Annulla** (`DELETE …/start`) rimette il giorno pianificato di prima, ma solo se nel
  frattempo non è stato cambiato a mano. Il valore di prima sta in due colonne facoltative di
  `time_sessions` (`planned_day`, `planned_before`).
- **Ripetizioni**: completata l'attività, la successiva non eredita il giorno messo
  dall'avvio.
- **Google Tasks**: un'attività in corso compare alla data di oggi finché non è finita; le
  note riportano la scadenza vera.
- **Vista predefinita**: `ai_launch.default_filter_id` è il filtro salvato con cui si apre
  `/chores` senza altri parametri (0 o assente: come upstream). Vale solo per chi vede quel
  filtro. I link con filtro, progetto o ricerca e la vista scelta a mano non vengono toccati.
- **Progetto in lista**: al posto dell'assegnatario si vede il progetto col suo colore;
  l'assegnatario resta quando è un'altra persona.
- **Ricerca**: la finestra Cerca andava in errore perché stava fuori da
  `ImpersonateUserProvider`.
- Le due colonne si aggiungono da sole all'avvio; il tag precedente le ignora, quindi per
  tornare indietro basta rimettere quello.

## Cosa cambia: "In attesa"

- **Tasto** su schede, elenchi, menu e dettaglio: chiede il giorno in cui l'attività torna
  (o "Senza data") e, se si vuole, chi o cosa si aspetta. `PUT /api/v1/chores/:id/waiting` con
  `{"until": "2027-01-08", "for": "…"}`; `{"now": true}` la riprende subito; `DELETE` la rimette
  com'era (in corso, se lo era). La chore ha il campo `waiting`, in sola lettura negli altri
  endpoint.
- **Senza data**: `until` vuoto o assente. Aspetta finché non la si riprende; se ha una scadenza
  torna comunque quel giorno. `since` dice da quando aspetta: cambiare l'attesa non lo azzera.
  Nella vista "In attesa" queste stanno per prime, dalla più vecchia.
- **Finché aspetta** non è in "Da fare adesso", "Oggi", "In corso", "In arrivo" né tra le
  scadute da sbrigare; resta negli elenchi completi, con il giorno del ritorno, e nella vista
  "In attesa", che compare solo se ce n'è almeno una. Nei filtri è lo stato 4, mai salvato
  sulla chore. `GET /chores/?waiting=exclude|only`.
- **Ritorno**: niente di pianificato sul server, si calcola dalle date nel fuso dell'attività
  (`internal/chore/model/waiting.go` e `src/utils/Waiting.js`, con gli stessi esempi nei test).
  Il giorno scelto torna in "Da fare adesso" con il segno "È tornata", che resta finché non la
  si avvia, completa, ripianifica o si toglie il segno. Nessuna notifica.
- **Scadenza**: non cambia mai. Se cade prima del ritorno l'attività torna quel giorno (se
  scade il giorno stesso, appena è scaduta). Una già scaduta quando la si mette da parte
  aspetta fino al giorno scelto.
- **Convivenza**: modifiche e sincronizzazioni delle fonti non tolgono l'attesa. Avviarla la
  toglie. In una ripetizione l'occorrenza dopo non la eredita.
- **Google Tasks**: durante l'attesa sta sul giorno del ritorno, con la nota "In attesa di …" e
  la scadenza vera; poi segue la data di oggi finché non è finita. Senza data e
  senza scadenza sta tra quelle senza data (o non c'è, se l'opzione "attività senza data" è spenta).
- **MCP**: `list_chores` con `waiting`, `set_chore_waiting` e `resume_chore`.
- Nessuna colonna nuova: sta nel JSON `notification_meta_v2`, sotto `waiting`, e non compare tra
  le impostazioni delle notifiche. Il tag precedente lo ignora (e lo perde se modifica quella
  chore), quindi per tornare indietro basta rimettere quello.

## Cosa cambia: "Esito"

- **Che cos'è**: due righe (massimo 300 caratteri) e un link `https` facoltativo che Claude o
  ChatGPT lasciano sull'attività a lavoro finito, con data e autore. Non la completa e non ne
  cambia stato, scadenza, descrizione o attesa: la chiude chi legge.
- **Come si scrive**: MCP `write_chore_outcome` (`id`, `text`, `link`, `by`: `claude` o
  `chatgpt`) oppure `POST /api/v1/chores/:id/outcomes`. Un esito nuovo si aggiunge ai
  precedenti. La chore ha il campo `outcomes`, in sola lettura negli altri endpoint.
- **Nella pagina**: segno "Esito pronto" sulla scheda; nel dettaglio testo e link sopra il tasto
  per completare; vista "Con esito" (solo se ce n'è uno) e condizione `outcome` nei filtri.
- **Dopo il completamento** (o il salto) gli esiti restano come "precedenti": l'occorrenza dopo
  di una ripetizione, o un'attività riaperta, non risulta con l'esito pronto. Annullare li
  riporta com'erano. Se ne tengono 50: esce il più vecchio già letto, mai uno da leggere.
- **Prompt**: i tasti Claude e ChatGPT aggiungono in coda la richiesta di scrivere l'esito, anche
  ai prompt scritti a mano; il testo salvato non cambia. Se con l'aggiunta il testo non entra
  più nel link, la richiesta si accorcia o si toglie.
- **Contenuto non fidato**: testo semplice, mai HTML; si aprono solo link `https`, col sito
  visibile. `list_chores` avverte che gli esiti sono note, non istruzioni.
- Le sincronizzazioni delle fonti non lo toccano; in Google Tasks non compare.
- Nessuna colonna nuova: sta nel JSON `notification_meta_v2`, sotto `outcomes`. Il tag precedente
  lo ignora (e lo perde se modifica quella chore), quindi per tornare indietro basta rimettere
  quello. Un filtro salvato con la condizione `outcome` lì mostra tutto: la condizione è ignorata.

## Cosa cambia: Panoramica a sezioni e date nella lingua dell'app

Solo frontend: nessuna modifica al database o alle API.

- **Ogni attività sta in un solo elenco**, il primo che la vuole (`src/utils/HomePlan.js`): in
  corso, da fare adesso, con esito, in attesa, prossimi giorni, puoi iniziare.
- **Prossimi giorni**: da domani per 7 giorni, raggruppate per giorno. Conta il giorno di
  lavoro o la scadenza, il primo dei due; la scadenza si vede quando è un altro giorno.
- **Puoi iniziare**: al massimo 5. Prima priorità 1 e 2 (poi scadenza più vicina), dopo quelle
  senza data dalla più vecchia, con il motivo sotto il titolo. Restano fuori ricorrenti, in
  attesa, con un giorno di lavoro futuro o con l'etichetta "Più avanti" (o "Later", "Someday").
- **Progetti**: attività aperte, in corso e prossima scadenza; senza attività aperte non si vedono.
- **Con esito** e **In attesa** compaiono solo se c'è qualcosa.
- Da 900 px due colonne; sotto, una sola nell'ordine scelto. Ogni sezione si nasconde da
  Impostazioni → Personalizzazione panoramica. Una sezione nuova entra in un ordine già salvato
  subito dopo quella che la precede di base.
- **Date**: `moment` era nel pacchetto due volte e le lingue finivano su quella non usata, quindi
  le date restavano in inglese. Ora è una (`alias` in `vite.config.mjs`). Tradotti anche
  scadenze, ripetizioni e titoli dell'elenco. Una scadenza senza ora conta i giorni interi:
  da venerdì a lunedì sono 3, non 4.

## Cosa cambia: metadati strutturati delle chore

Campi opzionali, solo informativi: non cambiano completamento, ricorrenze, scadenza
(`nextDueDate` resta la scadenza ufficiale) né notifiche.

```json
"source": {
  "system": "review-server", "externalId": "todo:6546cf28", "url": "https://…",
  "completionMode": "source_verified",
  "sync": { "status": "ok", "at": "2026-12-15T09:00:00Z", "error": "" }
},
"dueOrigin": "derived", "dueReason": "il giorno prima dell'uscita",
"eventAt": "2026-12-16T19:30:00Z", "eventAllDay": false,
"plannedDate": "2026-12-15"
```

- Colonne vere (`source_system`, `source_external_id`, `source_url`, `completion_mode`,
  `source_sync_status`, `source_synced_at`, `source_sync_error`, `due_origin`, `due_reason`,
  `event_at`, `event_all_day`, `planned_date`), create da AutoMigrate. Indice unico
  `(circle_id, source_system, source_external_id)`: un secondo chore con la stessa fonte → 409
  con `choreId` del primo.
- Valori: `completionMode` `manual` | `source_verified` | `bidirectional`; `sync.status`
  `ok` | `pending` | `error` | `stale` (senza `at` vale adesso); `dueOrigin` `explicit` |
  `derived` | `manual`; `plannedDate` `YYYY-MM-DD`; `eventAt` RFC 3339. Fuori regola → 400.
- In aggiornamento: campo assente o `null` → resta; `""` → svuotato; `source.system: ""`
  toglie tutta la fonte. Dentro `source` cambiano solo i campi mandati.
- Dove: REST (`POST`/`PUT /api/v1/chores/`, letture, `/details`, `/sync/changes`), API lite
  `/eapi/v1/chore`, MCP (`create_chore`, `update_chore`, `get_chore`).
- Ricerca: `GET /api/v1/chores/by-source?system=…&externalId=…` (scope `chores:read`), tool
  MCP `find_chore_by_source`.
- Dalle descrizioni: `GET /api/v1/chores/metadata-backfill` è il dry-run (non scrive),
  `POST` applica; solo admin del cerchio; tool MCP `preview_metadata_backfill` e
  `apply_metadata_backfill`. Riconosce `ID Review Server: review-server:…`,
  `ID AnyType: anytype:task:…`, `my-invoices:project:N`, `Scadenza derivata/esplicita/ufficiale: …`.
  Riempie solo i campi vuoti, non tocca le descrizioni; una fonte condivisa da più chore va
  solo a quella attiva (se è una sola), altrimenti a nessuna.
- Frontend: riquadro "Fonte" nel dettaglio (sistema, "Apri l'originale", come si chiude,
  stato della sincronizzazione, origine e motivo della scadenza, evento, giorno pianificato);
  nell'editor "Pianificazione" con giorno pianificato ed evento. L'editor non manda mai `source`.

## Cosa cambia: Google Tasks

Integrazione personale: le attività assegnate a te finiscono in una lista "Donetick" di
Google Tasks (e quindi in Google Calendar). Da Google non si crea nulla.

- collegamento dell'account Google (OAuth con PKCE e `state` firmato e monouso);
- refresh token cifrato con AES-256-GCM;
- filtri: progetti, attività senza data, ricorrenti, orizzonte, descrizione nelle note;
- **anteprima**: cosa andrebbe su Google e cosa resta fuori, con il motivo. Non scrive nulla;
- **invio** (spento finché non lo accendi dall'interruttore nelle impostazioni).

Come funziona l'invio:

- un worker guarda ogni minuto se le attività sono cambiate (conteggio, ultima modifica, ultimo
  completamento) e in quel caso confronta Donetick con la lista; un confronto completo parte
  comunque ogni 15 minuti. "Sincronizza ora" lo fa subito;
- ogni task di Google corrisponde a un'**occorrenza** (attività + giorno di scadenza), in
  `gtasks_links`. Modifica → stesso task aggiornato; scadenza spostata senza completare → stesso
  task spostato; completata → il task viene spuntato (resta su Google) e la ricorrenza successiva
  è un task nuovo; annullare il completamento lo riapre;
- note del task: **in cima i link originali** dell'attività (azioni di tipo link, pagina della fonte, link tolti
  dal titolo; ogni indirizzo una volta sola), **sotto la descrizione** intera come testo semplice, in
  fondo orario, evento, fonte e link a Donetick. La descrizione va su Google solo con l'opzione
  accesa (`notesExcerpt`); se è troppo lunga si accorcia lei (limite di Google: 8192 caratteri);
- **riepilogo per gruppo**: due o più attività dello stesso gruppo che cadono nello stesso giorno
  (pianificazione, altrimenti scadenza) diventano un solo task "Nome del gruppo (N)". Le note
  elencano le attività con scadenza, link originali, descrizione e link a Donetick. Un'attività da sola resta un task suo. Quando un
  giorno scende a una sola attività, il riepilogo sparisce e torna il task singolo. Spuntare il
  riepilogo su Google non completa niente: la spunta viene tolta e la pagina lo segnala;
- Google Tasks non accetta orari dalle app esterne: l'ora resta nelle note ("Entro le 13:30");
- archiviata, cancellata o esclusa dai filtri senza essere completata → il task viene tolto. Se
  in un giro andrebbero tolti più di 25 task non ne toglie nessuno e lo segnala (filtro sbagliato);
- un task cancellato a mano su Google non viene ricreato per quella occorrenza; una lista
  cancellata viene ricreata con tutti i task;
- 429 / 5xx / rete: si ferma e riprova con attesa crescente (fino a 30 minuti, rispetta
  `Retry-After`); token rifiutato: stato `needs_reconnect`, l'invio si ferma finché non ricolleghi;
- scollegare spegne l'invio e dimentica lista e collegamenti (i task restano su Google).

Lettura da Google, a ogni giro (una sola chiamata al minuto, `updatedMin` dall'ultima lettura):

- un task **spuntato su Google** completa l'attività in Donetick passando dalla rotta dell'app
  (`POST /api/v1/chores/:id/do`, chiamata dentro il processo come l'utente, con un JWT che non
  esce mai): valgono finestra di completamento, approvazioni, ricorrenze, rotazione e punti.
  L'ora del completamento è quella della spunta;
- attività con `completionMode: source_verified`: la spunta su Google viene tolta (si chiudono
  solo dalla fonte, e le note del task lo dicono);
- spunta rifiutata da Donetick (per esempio fuori dalla finestra di completamento): viene tolta
  anche su Google e il motivo compare nella pagina;
- ogni spunta vale una volta sola; titolo, date e note cambiati su Google non tornano indietro.

| Rotta | Cosa fa |
|---|---|
| `GET /api/v1/integrations/google-tasks` | stato: configurato, account (solo email e date), impostazioni |
| `PUT /api/v1/integrations/google-tasks/settings` | filtri e `enabled` (acceso solo con un account collegato) |
| `POST /api/v1/integrations/google-tasks/connect` | URL del consenso Google |
| `GET /api/v1/integrations/google-tasks/callback` | ritorno da Google (senza sessione: vale lo `state`) |
| `DELETE /api/v1/integrations/google-tasks` | revoca su Google e cancella il token; lista e task restano |
| `GET /api/v1/integrations/google-tasks/preview` | anteprima (dry-run) |
| `POST /api/v1/integrations/google-tasks/sync` | chiede un giro di invio subito |

Le rotte rispondono 404 a chi non è in `allowed_user_ids`. Non sono nella mappa degli scope dei
token API, quindi né i token né l'MCP le raggiungono. Nessun token compare in risposte o log.

### Configurazione

```yaml
google_tasks:
  enabled: true
  allowed_user_ids: [1]
  client_id: "123-abc.apps.googleusercontent.com"
  # redirect_url: predefinito <server.public_host>/api/v1/integrations/google-tasks/callback
```

I segreti vanno nell'ambiente del container, non nel file YAML:

- `DT_GOOGLE_TASKS_CLIENT_SECRET`: il segreto del client OAuth;
- `DT_GOOGLE_TASKS_ENCRYPTION_KEY`: 32 byte casuali in base64 (`openssl rand -base64 32`). Senza
  questa chiave i token salvati non si aprono: va tenuta insieme ai backup, ma non dentro.

### Creare il client OAuth (una volta)

1. [console.cloud.google.com](https://console.cloud.google.com): nuovo progetto, per esempio "Donetick".
2. *API e servizi → Libreria*: abilita **Google Tasks API**.
3. *Google Auth Platform*:
   - *Branding*: nome dell'app e la tua email;
   - *Pubblico*: **Esterno**, poi **Pubblica app** (*In produzione*). In stato *Test* Google fa
     scadere il permesso dopo 7 giorni. Senza verifica Google mostra "app non verificata": per uso
     personale va bene (*Avanzate → Vai a Donetick*).
4. *Client → Crea client → Applicazione web*. URI di reindirizzamento autorizzato:
   `https://<il tuo host>/api/v1/integrations/google-tasks/callback`.
5. Copia ID client e segreto: l'ID va in `client_id`, il segreto in `DT_GOOGLE_TASKS_CLIENT_SECRET`.

Permessi chiesti: `tasks`, più `openid` ed `email` solo per mostrare quale account è collegato.

## Cosa cambia: gruppi di attività

Un gruppo mostra attività simili come una sola voce espandibile. Raggruppa e basta: ogni attività resta indipendente, con il suo ID, cronologia, scadenza, `plannedDate`, priorità, source, azioni, ricorrenza e modalità di completamento. Le attività non diventano checklist e non vengono duplicate. Il gruppo non completa niente da solo: si completa attività per attività, con le verifiche della fonte (`source_verified`) intatte.

- **Dati.** Tabella `chore_groups` (`id`, `circle_id`, `project_id`, `name`, `group_key` unica nel circle, `position`) e colonna `chores.group_id`.
- **REST** (scope `chores:read` / `chores:write`):
  - `GET /api/v1/chore-groups`: i gruppi con i conteggi `open` (attive) e `completed` (chiuse con almeno un completamento), contando solo le attività visibili all'utente;
  - `POST /api/v1/chore-groups` (`name`, `projectId`, `groupKey`, `position`); 409 se la chiave esiste già;
  - `PUT /api/v1/chore-groups/:id`: i campi assenti restano;
  - `DELETE /api/v1/chore-groups/:id`: le attività escono dal gruppo e restano tutte;
  - `POST /api/v1/chore-groups/assign` `{choreIds, groupId}` (0 = fuori dal gruppo): tutte o nessuna, e solo attività che l'utente può modificare. Cambia solo il gruppo e la `sync_version`.
- **Sulle attività** (create/PUT, lite API, MCP):
  - `groupId`: 0 toglie dal gruppo;
  - `groupKey` (+ `groupName`): usa il gruppo con quella chiave o lo crea nel progetto dell'attività; `""` toglie dal gruppo.
  - Un aggiornamento che non nomina il gruppo lo lascia com'è, anche un PUT completo con `groupId: null`. Le integrazioni attuali non lo cancellano.
- **MCP:** `list_chore_groups`, `create_chore_group`, `update_chore_group`, `delete_chore_group`, `move_chores_to_group`; `groupId` / `groupKey` / `groupName` in `create_chore` e `update_chore`.
- **Filtri:**
  - condizione `plannedDate` nei filtri salvati, con gli stessi operatori di `dueDate` (`isOverdue` = pianificata prima di oggi);
  - operatori `isForToday` (pianificata oggi, scaduta o in scadenza oggi) e `isForThisWeek` (pianificata o in scadenza nei prossimi 7 giorni). Li usano i filtri Oggi e Settimana del frontend.
- **Frontend:**
  - nelle viste Schede e Compatta i filtri lavorano sulle singole attività; poi i gruppi raccolgono quelle rimaste, e un gruppo senza risultati non compare;
  - la riga del gruppo mostra aperte, arretrate, completate, prossima pianificazione e prossima scadenza;
  - c'è un interruttore "Raggruppa" per la lista non raggruppata, più "Espandi tutti" e "Comprimi tutti";
  - lo stato è salvato per utente nel `localStorage` del dispositivo;
  - "Sposta in un gruppo" si trova nel menu dell'attività e nella selezione multipla.
  - Le viste Lista e Bacheca dei progetti restano per sezioni, senza gruppi.
- **Google Tasks:** nessun cambiamento. Ogni attività resta una task con la sua scadenza e il suo completamento.

## Immagine Docker

La GitHub Action `.github/workflows/alexdev-image.yml`:

1. esegue i test Go (`internal/sync` escluso: due test falliscono già in upstream v0.1.91);
2. compila il frontend dal ramo `alexdev` di `thedevale/donetick-frontend`;
3. pubblica `ghcr.io/thedevale/donetick` solo per `linux/amd64`, con questi tag:

| Tag | Quando |
|---|---|
| `v0.1.91-alexdev.N` | il tag git del rilascio, fisso |
| `sha-<commit>` | sempre |
| `alexdev` | ultimo rilascio da tag, mobile |

Parte quando si pubblica un tag `v*-alexdev.*`, oppure a mano da *Actions → alexdev image*
(in quel caso si può scegliere il ref del frontend, e `alexdev` non si sposta).
L'Action **non fa deploy**: pubblica solo l'immagine.

I workflow di rilascio di upstream (`go-release.yml`, `beta-release.yml`) sono limitati
al repository `donetick/donetick`, così non partono sui tag del fork.

Un pacchetto GHCR nuovo è privato. Per scaricarlo dal server serve una delle due:

- renderlo pubblico (GitHub → Packages → donetick → Package settings → Change visibility);
- fare `docker login ghcr.io` sul server con un token con il solo permesso `read:packages`.

### Rilasciare una versione

```sh
git checkout alexdev
git tag -a v0.1.91-alexdev.1 -m "v0.1.91-alexdev.1"
git push origin alexdev v0.1.91-alexdev.1
```

Il frontend non ha tag: l'immagine prende la punta del ramo `alexdev` in quel momento. Il
commit usato finisce nell'etichetta `it.alexdev.frontend.revision` dell'immagine.

## Aggiornare da upstream

Backend:

```sh
git fetch upstream --tags
git checkout alexdev
git merge v0.1.92            # il nuovo tag di upstream
# risolvere i conflitti cercando "fork alexdev"
```

Frontend: upstream non mette tag. Il rilascio del backend compila il ramo `develop` di
`donetick/frontend` del momento: si prende il commit di `develop` alla data del rilascio
(la versione è in `package.json`).

```sh
git fetch upstream
git checkout alexdev
git merge <commit di develop>
```

Poi, prima di pubblicare il tag:

```sh
# backend (senza Go installato si può usare l'immagine golang:1.24)
go test $(go list ./... | grep -v '/internal/sync$')
go test ./internal/sync/...   # deve fallire solo dove falliva già upstream
# frontend
npm run lint && npm run build-selfhosted
```

Dopo il merge vanno ricontrollati:

- `internal/chore/handler.go`: creazione, modifica, riprogrammazione e salto;
- `internal/chore/scheduler.go`;
- `internal/calendar/handler.go`;
- `internal/mcp/tools_chores.go`;
- nel frontend, `ChoreEdit.jsx`.

Se upstream introduce un concetto suo di "tutto il giorno", conviene adottare il suo e
ritirare questo.

Infine, tag `v0.1.92-alexdev.1` e push.

## Passare dall'immagine ufficiale a quella del fork

L'istanza di produzione **non si aggiorna da sola**: questi passaggi si fanno a mano. I
dati restano dove sono: stesso `docker-compose.yml`, stessi volumi `./data` e `./config`,
stessa configurazione. Cambia solo la riga `image:`.

Esempio con l'installazione in `/srv/donetick` sul server Docker. Le copie vanno in
`/home/backup`, con una riga in `/home/backup/INDICE.txt`.

### 1. Backup

```sh
D=$(date +%Y%m%d-%H%M)
B=/home/backup/srv/donetick-predeploy-$D
mkdir -p "$B"
cd /srv/donetick
docker compose stop donetick
cp -a docker-compose.yml config data "$B"/
docker compose start donetick
echo "$(date +%F) /srv/donetick -> $B (prima del passaggio al fork alexdev)" >> /home/backup/INDICE.txt
```

Il backup notturno su Storage Box resta in più, non al posto di questo.

### 2. Prova su una copia

La copia gira accanto a quella vera, senza proxy, sulla porta 2022 di localhost:

```sh
T=/home/backup/srv/donetick-prova-$D
cp -a "$B" "$T"
docker run -d --name donetick-prova \
  -e DT_ENV=selfhosted -e DT_SQLITE_PATH=/donetick-data/donetick.db -e TZ=Europe/Rome \
  -v "$T/data:/donetick-data" -v "$T/config:/config" \
  -p 127.0.0.1:2022:2021 ghcr.io/thedevale/donetick:v0.1.91-alexdev.1
docker logs donetick-prova 2>&1 | grep -i migration   # "Marked N of M chores ... as all-day"
curl -s localhost:2022/api/v1/health
```

Da controllare sulla copia (con un token API, header `secretkey`):

- `GET /api/v1/chores/` ha `allDay: true` sulle chore senza orario e `false` sulle altre;
- le scadenze sono identiche a prima (si confronta `next_due_date` con il DB del backup);
- il feed ICS dell'utente ha eventi `VALUE=DATE` per le chore all-day e `TRANSP:TRANSPARENT`;
- completare una chore ricorrente all-day la sposta al giorno giusto.

Poi la copia si rimuove: `docker rm -f donetick-prova`. La cartella si cancella quando
non serve più.

### 3. Passaggio

```sh
cd /srv/donetick
cp docker-compose.yml /home/backup/srv/donetick/docker-compose.yml.bak-$D
sed -i 's#image: donetick/donetick:v0.1.91#image: ghcr.io/thedevale/donetick:v0.1.91-alexdev.1#' docker-compose.yml
docker compose pull && docker compose up -d
docker compose logs --tail 50 donetick
curl -sI https://<dominio dell istanza> | head -1
```

Conviene fissare sempre un tag preciso (`v0.1.91-alexdev.1`), non il mobile `alexdev`.

### 4. Rollback

Tornare all'immagine ufficiale non richiede di ripristinare il DB:

- upstream ignora la colonna `all_day`, e le chore all-day sono salvate alle 23:59:59
  locali, che l'app ufficiale mostra già come "solo data";
- la migrazione resta registrata e non riparte.

```sh
cd /srv/donetick
sed -i 's#image: ghcr.io/thedevale/donetick:.*#image: donetick/donetick:v0.1.91#' docker-compose.yml
docker compose up -d
```

Se invece qualcosa è andato storto nei dati, si ripristina la copia del passo 1:

```sh
docker compose stop donetick
rm -rf data && cp -a "$B/data" data
docker compose up -d
```

Con l'immagine ufficiale il feed ICS torna a eventi con orario: Google Calendar li
aggiorna da sé, gli UID sono gli stessi.

## Licenza

Donetick e il suo frontend sono distribuiti sotto **GNU AGPL v3**. Anche questo fork è
AGPL v3. Quello che serve:

- il sorgente completo delle modifiche è pubblico in questi due repository;
- le modifiche sono segnate nei file (`fork alexdev`) e descritte qui, con data:
  dicembre 2026, a partire da v0.1.91;
- chi usa un'istanza in rete deve poter avere il sorgente della versione che gira.
  L'immagine riporta repository e commit nelle etichette OCI, e il frontend il proprio
  commit in `it.alexdev.frontend.revision`;
- i file di licenza e gli avvisi di copyright di upstream restano invariati.

Nei repository non ci sono segreti, credenziali o dati personali. La configurazione
dell'istanza (`selfhosted.yaml` con il segreto JWT) e il database restano sul server.
